package integration

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func requireCheckError(t *testing.T, res *http.Response, status int, code string) {
	t.Helper()
	require.Equal(t, status, res.StatusCode)
	var body struct{ Code, Message string }
	require.NoError(t, json.NewDecoder(res.Body).Decode(&body))
	require.Equal(t, code, body.Code)
	require.NotEmpty(t, body.Message)
}

func TestCheckValidationRejectsInvalidInput(t *testing.T) {
	db, handler := checkFixture(t)
	for _, tc := range []struct{ name, body, code string }{
		{"empty phones", `{"phones":[],"offers":[101]}`, "empty_check"},
		{"missing offers", `{"phones":["70000000007"]}`, "empty_check"},
		{"wrong phone type", `{"phones":[70000000007],"offers":[101]}`, "invalid_json"},
		{"null phone", `{"phones":[null],"offers":[101]}`, "invalid_json"},
		{"null offer", `{"phones":["70000000007"],"offers":[null]}`, "invalid_json"},
		{"duplicate array key", `{"phones":[null],"phones":["70000000007"],"offers":[101]}`, "invalid_json"},
		{"fractional offer", `{"phones":["70000000007"],"offers":[101.5]}`, "invalid_json"},
		{"trailing object", checkRequest + ` {}`, "invalid_json"},
		{"trailing garbage", checkRequest + ` !`, "invalid_json"},
		{"invalid number", `{"phones":["80000000007"],"offers":[101]}`, "invalid_phone"},
		{"unknown offer", `{"phones":["70000000007"],"offers":[101,999]}`, "unknown_offer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := checkHTTP(t, handler, http.MethodPost, "/checks", strings.NewReader(tc.body)).Result()
			defer res.Body.Close()
			requireCheckError(t, res, http.StatusBadRequest, tc.code)
		})
	}
	var count int
	require.NoError(t, db.QueryRow(t.Context(), `SELECT count(*) FROM checks`).Scan(&count))
	require.Zero(t, count)
}

func TestCheckValidationPairLimit(t *testing.T) {
	db, handler := checkFixture(t)
	_, err := db.Exec(t.Context(), `INSERT INTO offers (id, advertiser_id) SELECT id, 10 FROM generate_series(1001, 1050) AS id`)
	require.NoError(t, err)
	body := struct {
		Phones []string `json:"phones"`
		Offers []int64  `json:"offers"`
	}{}
	for i := range 200 {
		body.Phones = append(body.Phones, fmt.Sprintf("7%010d", i))
	}
	for id := int64(1001); id <= 1050; id++ {
		body.Offers = append(body.Offers, id)
	}
	body.Phones = append(body.Phones, body.Phones[0])
	body.Offers = append(body.Offers, body.Offers[0])
	inLimit, err := json.Marshal(body)
	require.NoError(t, err)
	submitCheck(t, handler, string(inLimit))
	body.Phones = append(body.Phones, "70000000200")
	overLimit, err := json.Marshal(body)
	require.NoError(t, err)
	res := checkHTTP(t, handler, http.MethodPost, "/checks", bytes.NewReader(overLimit)).Result()
	defer res.Body.Close()
	requireCheckError(t, res, http.StatusBadRequest, "check_too_large")
}

func TestCheckValidationAcceptsBodyAtByteLimit(t *testing.T) {
	_, handler := checkFixture(t)
	body := checkRequest + strings.Repeat(" ", 256*1024-len(checkRequest))
	submitCheck(t, handler, body)
}

func TestCheckValidationBodyLimitPrecedesJSONDecode(t *testing.T) {
	_, handler := checkFixture(t)
	for _, body := range []string{
		checkRequest + strings.Repeat(" ", 256*1024+1-len(checkRequest)),
		"!" + strings.Repeat(" ", 256*1024),
	} {
		// Use a reader whose length is not known to the HTTP adapter.
		res := checkHTTP(t, handler, http.MethodPost, "/checks", struct{ io.Reader }{strings.NewReader(body)}).Result()
		defer res.Body.Close()
		requireCheckError(t, res, http.StatusRequestEntityTooLarge, "request_too_large")
	}
}

func TestCheckValidationRejectsInvalidAndUnknownID(t *testing.T) {
	_, handler := checkFixture(t)
	for _, tc := range []struct {
		id     string
		status int
		code   string
	}{
		{"1", http.StatusBadRequest, "invalid_check_id"},
		{uuid.NewString(), http.StatusNotFound, "check_not_found"},
	} {
		res := checkHTTP(t, handler, http.MethodGet, "/checks/"+tc.id, nil).Result()
		defer res.Body.Close()
		require.Equal(t, "no-store", res.Header.Get("Cache-Control"))
		requireCheckError(t, res, tc.status, tc.code)
	}
}

func TestCheckValidationMapsDatabaseUnavailable(t *testing.T) {
	db, _ := checkFixture(t)
	var log bytes.Buffer
	handler := checkAPI(db, slog.New(slog.NewJSONHandler(&log, nil)))
	db.Close()
	id := uuid.NewString()
	get := checkHTTP(t, handler, http.MethodGet, "/checks/"+id, nil).Result()
	defer get.Body.Close()
	requireCheckError(t, get, http.StatusServiceUnavailable, "service_unavailable")
	require.Equal(t, "no-store", get.Header.Get("Cache-Control"))
	post := checkHTTP(t, handler, http.MethodPost, "/checks", strings.NewReader(checkRequest)).Result()
	defer post.Body.Close()
	requireCheckError(t, post, http.StatusServiceUnavailable, "service_unavailable")
	require.Contains(t, log.String(), `/checks/{id}`)
	require.Contains(t, log.String(), `request_id`)
	require.NotContains(t, log.String(), id)
	require.NotContains(t, log.String(), "70000000007")
}
