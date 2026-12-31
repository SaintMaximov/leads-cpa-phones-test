package integration

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestChecksE2E(t *testing.T) {
	db := testPool(t)
	seed, err := os.ReadFile("../../seeds/advertisers.sql")
	require.NoError(t, err)
	_, err = db.Exec(t.Context(), string(seed))
	require.NoError(t, err)

	url := startCheckServer(t)
	client := &http.Client{Timeout: 3 * time.Second}
	body := `{"phones":["70000000002","70000000007","70000000009"],"offers":[101,202]}`
	resp, err := client.Post(url, "application/json", strings.NewReader(body))
	require.NoError(t, err)
	created := decodeCheck(t, resp, http.StatusAccepted)
	require.NoError(t, uuid.Validate(created.ID))

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	get, err := http.NewRequestWithContext(ctx, http.MethodGet, url+"/"+created.ID, nil)
	require.NoError(t, err)
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		resp, err := client.Do(get)
		require.NoError(t, err)
		result := decodeCheck(t, resp, http.StatusOK)
		require.Equal(t, created.ID, result.ID)
		if result.Status == "done" {
			require.Equal(t, []checkPair{
				{"70000000002", 101, "duplicate"}, {"70000000002", 202, "new"},
				{"70000000007", 101, "new"}, {"70000000007", 202, "duplicate"},
				{"70000000009", 101, "error"}, {"70000000009", 202, "error"},
			}, result.Results)
			return
		}
		require.Equal(t, "processing", result.Status)
		<-tick.C
	}
}

func decodeCheck(t *testing.T, resp *http.Response, status int) checkResponse {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, status, resp.StatusCode)
	var result checkResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&result))
	return result
}

func startCheckServer(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "server")
	output, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "../../cmd/server").CombinedOutput()
	require.NoError(t, err, "%s", output)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, bin)
	cmd.Env = []string{
		"DATABASE_URL=" + testDSN,
		"HTTP_ADDR=127.0.0.1:0",
		"ADVERTISER_MOCK_CONFIG=../../config/advertiser_mock.yaml",
	}
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = cmd.Process.Signal(os.Interrupt)
		_, _ = io.Copy(io.Discard, stdout)
		require.NoError(t, cmd.Wait())
	})

	var startup struct {
		Address string `json:"address"`
	}
	require.NoError(t, json.NewDecoder(stdout).Decode(&startup))
	require.NotEmpty(t, startup.Address)
	return "http://" + startup.Address + "/checks"
}
