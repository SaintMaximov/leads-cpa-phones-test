package integration

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/postgres"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/processing"
	"github.com/stretchr/testify/require"
)

func TestStopAcceptingDuringCommitDrainsOnlyAdmittedBatch(t *testing.T) {
	pool, writer := checkFixture(t)
	ctx, abort := context.WithTimeout(t.Context(), 5*time.Second)
	defer abort()
	other, err := postgres.Open(ctx, testDSN, 4, 3*time.Second)
	require.NoError(t, err)
	defer other.Close()
	log := slog.New(slog.DiscardHandler)
	reader := checkAPI(other, log)
	id := submitCheck(t, writer, `{"phones":["70000000001","70000000002","70000000003"],"offers":[101]}`)
	store := postgres.New(pool, 3*time.Second)
	admission, stop := context.WithCancel(ctx)
	defer stop()
	// Signal shutdown after the DB confirms the reservation, before the goroutine is registered.
	reserve := func(ctx context.Context, after int64, excluded []int64) (*domain.Batch, processing.ReservationInfo, error) {
		b, info, err := processing.ReserveBatch(ctx, store, store, after, excluded)
		stop()
		return b, info, err
	}
	calls := 0
	client := resultsClient(func(ctx context.Context, id int64, phones []domain.Phone) (map[domain.Phone]domain.Membership, error) {
		calls++
		results := make(map[domain.Phone]domain.Membership)
		for _, p := range phones {
			results[p] = domain.MembershipPresent
		}
		return results, ctx.Err()
	})
	worker := processing.NewWorker(store, client, time.Second, 3*time.Second, 1, log)
	dispatcher := processing.NewDispatcher(reserve, worker.Process, 1, 1, log)
	dispatcher.Run(admission, ctx)
	require.NoError(t, ctx.Err())
	require.Equal(t, 1, calls)
	result := readCheck(t, reader, id)
	require.Equal(t, []checkPair{{"70000000001", 101, "duplicate"}, {"70000000002", 101, "duplicate"}, {"70000000003", 101, "pending"}}, result.Results)
}
