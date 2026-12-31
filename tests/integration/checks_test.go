package integration

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/api"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/checks"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/postgres"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

const checkRequest = `{"phones":["70000000007","70000000002"],"offers":[202,101]}`

type checkResponse struct {
	ID      string      `json:"id"`
	Status  string      `json:"status"`
	Results []checkPair `json:"results"`
}

type checkPair struct {
	Phone  string `json:"phone"`
	Offer  int64  `json:"offer"`
	Status string `json:"status"`
}

func checkAPI(db *pgxpool.Pool, logger *slog.Logger) http.Handler {
	store := postgres.New(db, 3*time.Second)
	return api.New(checks.New(store, store, 2*time.Minute), logger)
}

func checkFixture(t *testing.T) (*pgxpool.Pool, http.Handler) {
	t.Helper()
	db := testPool(t)
	_, err := db.Exec(t.Context(), `INSERT INTO advertisers (id, max_batch_size) VALUES (10, 2), (20, 2);
		INSERT INTO offers (id, advertiser_id) VALUES (101, 10), (202, 10), (303, 20)`)
	require.NoError(t, err)
	return db, checkAPI(db, slog.New(slog.DiscardHandler))
}

func checkHTTP(
	t *testing.T,
	handler http.Handler,
	method, path string,
	body io.Reader,
) *httptest.ResponseRecorder {
	t.Helper()
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, httptest.NewRequestWithContext(t.Context(), method, path, body))
	return res
}

func submitCheck(t *testing.T, handler http.Handler, body string) string {
	t.Helper()
	res := checkHTTP(t, handler, http.MethodPost, "/checks", strings.NewReader(body))
	require.Equal(t, http.StatusAccepted, res.Code, res.Body.String())
	var result checkResponse
	require.NoError(t, json.Unmarshal(res.Body.Bytes(), &result))
	require.NoError(t, uuid.Validate(result.ID))
	return result.ID
}

func readCheck(t *testing.T, handler http.Handler, id string) checkResponse {
	t.Helper()
	res := checkHTTP(t, handler, http.MethodGet, "/checks/"+id, nil)
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	require.Equal(t, "no-store", res.Header().Get("Cache-Control"))
	var result checkResponse
	require.NoError(t, json.Unmarshal(res.Body.Bytes(), &result))
	require.Equal(t, id, result.ID)
	return result
}

func TestChecksPreserveUniquePairOrder(t *testing.T) {
	_, handler := checkFixture(t)
	id := submitCheck(t, handler, `{"phones":["70000000007","70000000007","70000000002"],"offers":[202,202,101]}`)
	result := readCheck(t, handler, id)
	require.Equal(t, []checkPair{
		{"70000000007", 202, "pending"}, {"70000000007", 101, "pending"},
		{"70000000002", 202, "pending"}, {"70000000002", 101, "pending"},
	}, result.Results)
}

func TestChecksShareOneTaskPerPhoneAndAdvertiser(t *testing.T) {
	db, handler := checkFixture(t)
	submitCheck(t, handler, `{"phones":["70000000007","70000000007","70000000002"],"offers":[202,202,101]}`)
	var tasks int
	require.NoError(t, db.QueryRow(t.Context(), `SELECT count(*) FROM check_tasks`).Scan(&tasks))
	require.Equal(t, 2, tasks)
}

func TestChecksReadStatusFromTasks(t *testing.T) {
	db, handler := checkFixture(t)
	id := submitCheck(t, handler, `{"phones":["70000000007"],"offers":[101,303]}`)
	_, err := db.Exec(t.Context(), `UPDATE check_tasks SET status = CASE advertiser_id WHEN 10 THEN 'duplicate' ELSE 'reserved' END`)
	require.NoError(t, err)
	result := readCheck(t, handler, id)
	require.Equal(t, "processing", result.Status)
	require.Equal(t, []checkPair{{"70000000007", 101, "duplicate"}, {"70000000007", 303, "pending"}}, result.Results)
	_, err = db.Exec(t.Context(), `UPDATE check_tasks SET status = 'error' WHERE advertiser_id = 20`)
	require.NoError(t, err)
	result = readCheck(t, handler, id)
	require.Equal(t, "done", result.Status)
	require.Equal(t, []checkPair{{"70000000007", 101, "duplicate"}, {"70000000007", 303, "error"}}, result.Results)
}

func TestChecksSnapshotSurvivesOfferTransfer(t *testing.T) {
	db, handler := checkFixture(t)
	oldID := submitCheck(t, handler, checkRequest)
	_, err := db.Exec(t.Context(), `UPDATE offers SET advertiser_id = 20 WHERE id = 202`)
	require.NoError(t, err)
	newID := submitCheck(t, handler, checkRequest)
	_, err = db.Exec(t.Context(), `UPDATE check_tasks SET status = CASE advertiser_id WHEN 10 THEN 'duplicate' ELSE 'new' END`)
	require.NoError(t, err)

	reader := checkAPI(db, slog.New(slog.DiscardHandler))
	require.Equal(t, []checkPair{
		{"70000000007", 202, "duplicate"}, {"70000000007", 101, "duplicate"},
		{"70000000002", 202, "duplicate"}, {"70000000002", 101, "duplicate"},
	}, readCheck(t, reader, oldID).Results)
	require.Equal(t, []checkPair{
		{"70000000007", 202, "new"}, {"70000000007", 101, "duplicate"},
		{"70000000002", 202, "new"}, {"70000000002", 101, "duplicate"},
	}, readCheck(t, reader, newID).Results)
}

func TestChecksRetryAfterLostResponseCreatesIndependentCheck(t *testing.T) {
	db, handler := checkFixture(t)
	// The client discards the first response, then repeats the same request.
	_ = checkHTTP(t, handler, http.MethodPost, "/checks", strings.NewReader(checkRequest))
	var original string
	require.NoError(t, db.QueryRow(t.Context(), `SELECT public_id::text FROM checks`).Scan(&original))
	repeated := submitCheck(t, handler, checkRequest)
	require.NotEqual(t, original, repeated)
	_, err := db.Exec(t.Context(), `UPDATE check_tasks SET status = 'new' WHERE check_id = (SELECT id FROM checks WHERE public_id = $1)`, original)
	require.NoError(t, err)
	require.Equal(t, "done", readCheck(t, handler, original).Status)
	require.Equal(t, "processing", readCheck(t, handler, repeated).Status)
}

func TestChecksFailedCommitDoesNotAcceptCheck(t *testing.T) {
	db, handler := checkFixture(t)
	_, err := db.Exec(t.Context(), `
		CREATE FUNCTION reject_test_check_commit() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'private database diagnostic' USING ERRCODE = 'check_violation';
		END;
		$$;
		CREATE CONSTRAINT TRIGGER reject_test_check_commit
		AFTER INSERT ON checks DEFERRABLE INITIALLY DEFERRED
		FOR EACH ROW EXECUTE FUNCTION reject_test_check_commit()`)
	require.NoError(t, err)
	defer func() {
		_, err := db.Exec(t.Context(), `DROP FUNCTION reject_test_check_commit() CASCADE`)
		require.NoError(t, err)
	}()

	res := checkHTTP(t, handler, http.MethodPost, "/checks", strings.NewReader(checkRequest))
	var problem struct {
		Code string `json:"code"`
	}
	require.Equal(t, http.StatusInternalServerError, res.Code, res.Body.String())
	require.NoError(t, json.Unmarshal(res.Body.Bytes(), &problem))
	require.Equal(t, "internal_error", problem.Code)
	require.NotContains(t, res.Body.String(), "private database diagnostic")
	var count int
	require.NoError(t, db.QueryRow(t.Context(), `SELECT count(*) FROM checks`).Scan(&count))
	require.Zero(t, count)
}

func TestChecksReadWholeResultDuringDeletion(t *testing.T) {
	db, handler := checkFixture(t)
	id := submitCheck(t, handler, checkRequest)
	tx, err := db.Begin(t.Context())
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(t.Context()) }()
	_, err = tx.Exec(t.Context(), `DELETE FROM checks WHERE public_id = $1`, id)
	require.NoError(t, err)
	require.Len(t, readCheck(t, handler, id).Results, 4)
	require.NoError(t, tx.Commit(t.Context()))
	res := checkHTTP(t, handler, http.MethodGet, "/checks/"+id, nil)
	require.Equal(t, http.StatusNotFound, res.Code)
	require.Equal(t, "no-store", res.Header().Get("Cache-Control"))
}
