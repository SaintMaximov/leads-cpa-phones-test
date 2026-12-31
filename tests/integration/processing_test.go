package integration

import (
	"context"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/advertiser"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/postgres"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/processing"
	"github.com/stretchr/testify/require"
)

func TestCheckAcrossInstances(t *testing.T) {
	pool := testPool(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	seed, err := os.ReadFile("../../seeds/advertisers.sql")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(seed))
	require.NoError(t, err)
	// The first two phones fit in one call; only the last position misses the quota.
	_, err = pool.Exec(ctx, `UPDATE advertisers SET max_batch_size=2 WHERE id=1;
 UPDATE advertiser_quotas SET period_seconds=3600 WHERE advertiser_id=1`)
	require.NoError(t, err)
	reader, err := postgres.Open(ctx, testDSN, 5, time.Second*3)
	require.NoError(t, err)
	defer reader.Close()
	log := slog.New(slog.DiscardHandler)
	apiA, apiB := checkAPI(pool, log), checkAPI(reader, log)
	id := submitCheck(t, apiA, `{"phones":["70000000002","70000000007","70000000009"],"offers":[101,202]}`)
	store := postgres.New(reader, 3*time.Second)
	mock, err := advertiser.Load("../../config/advertiser_mock.yaml")
	require.NoError(t, err)
	worker := processing.NewWorker(store, mock, 2*time.Second, 3*time.Second, 2, log)
	var cursor int64
	for range 2 {
		batch, _, err := processing.ReserveBatch(ctx, store, store, cursor, nil)
		require.NoError(t, err)
		require.NotNil(t, batch)
		cursor = batch.AdvertiserID
		require.NoError(t, worker.Process(ctx, *batch))
	}
	require.Equal(t, "processing", readCheck(t, apiA, id).Status)
	f := processing.NewFinalizer(store, store, 6*time.Second, log)
	_, err = f.RunOnce(ctx, ctx)
	require.NoError(t, err)
	result := readCheck(t, apiB, id)
	require.Equal(t, "done", result.Status)
	require.Equal(t, []checkPair{
		{"70000000002", 101, "duplicate"}, {"70000000002", 202, "new"},
		{"70000000007", 101, "new"}, {"70000000007", 202, "duplicate"},
		{"70000000009", 101, "limit"}, {"70000000009", 202, "error"},
	}, result.Results)
}

func TestAllOffersShareAdvertiserCalls(t *testing.T) {
	db := testPool(t)
	seed, err := os.ReadFile("../../seeds/advertisers.sql")
	require.NoError(t, err)
	_, err = db.Exec(t.Context(), string(seed))
	require.NoError(t, err)
	var body string
	err = db.QueryRow(t.Context(), `SELECT json_build_object('phones',array['70000000002'],'offers',json_agg(id ORDER BY id))::text FROM offers`).Scan(&body)
	require.NoError(t, err)
	log := slog.New(slog.DiscardHandler)
	handler := checkAPI(db, log)
	id := submitCheck(t, handler, body)
	store := postgres.New(db, 3*time.Second)
	calls := map[int64]int{}
	client := resultsClient(func(_ context.Context, id int64, phones []domain.Phone) (map[domain.Phone]domain.Membership, error) {
		calls[id]++
		return map[domain.Phone]domain.Membership{phones[0]: domain.MembershipAbsent}, nil
	})
	w := processing.NewWorker(store, client, 2*time.Second, 3*time.Second, 2, log)
	var cursor int64
	for range 30 {
		b, _, err := processing.ReserveBatch(t.Context(), store, store, cursor, nil)
		require.NoError(t, err)
		require.NotNil(t, b)
		cursor = b.AdvertiserID
		require.NoError(t, w.Process(t.Context(), *b))
	}
	require.Len(t, calls, 30)
	result := readCheck(t, handler, id)
	require.Equal(t, "done", result.Status)
	require.Len(t, result.Results, 60)
	for _, r := range result.Results {
		require.Equal(t, "new", r.Status)
	}
}
