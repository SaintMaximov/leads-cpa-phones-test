package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/postgres"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/processing"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/transaction"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

func reservationSetup(t *testing.T) (context.Context, *pgxpool.Pool, *postgres.Store) {
	t.Helper()
	pool := testPool(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx, pool, postgres.New(pool, 3*time.Second)
}

func reservationExec(
	t *testing.T,
	ctx context.Context,
	pool *pgxpool.Pool,
	sql string,
	args ...any,
) {
	t.Helper()
	_, err := pool.Exec(ctx, sql, args...)
	require.NoError(t, err)
}

func reservationCheck(
	t *testing.T,
	ctx context.Context,
	pool *pgxpool.Pool,
	checkID, advertiserID int64,
	size int,
) {
	t.Helper()
	now := time.Now().UTC()
	reservationExec(t, ctx, pool, `
		INSERT INTO checks (id, public_id, created_at, deadline_at) OVERRIDING SYSTEM VALUE
		VALUES ($1, gen_random_uuid(), $2, $3)`, checkID, now, now.Add(time.Minute))
	reservationExec(t, ctx, pool, `
		INSERT INTO check_phones (check_id, position, phone)
		SELECT $1, n, '7' || lpad(($1::bigint * 10000 + n)::text, 10, '0')
		FROM generate_series(1, $2::integer) AS n`, checkID, size)
	reservationExec(t, ctx, pool, `
		INSERT INTO check_tasks (check_id, phone_position, advertiser_id)
		SELECT check_id, position, $2 FROM check_phones WHERE check_id = $1`, checkID, advertiserID)
}

func reservationCount(
	t *testing.T,
	ctx context.Context,
	pool *pgxpool.Pool,
	advertiserID int64,
	status domain.TaskStatus,
	expected int,
) {
	t.Helper()
	var count int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM check_tasks WHERE advertiser_id=$1 AND status=$2`, advertiserID, status).Scan(&count))
	require.Equal(t, expected, count)
}

func TestDispatcherProcessesHealthyAdvertiserDespiteInvalidQuota(t *testing.T) {
	ctx, pool, store := reservationSetup(t)
	reservationExec(t, ctx, pool, `INSERT INTO advertisers VALUES (1), (2);
INSERT INTO advertiser_quotas (advertiser_id, period_seconds, request_limit, remaining)
VALUES (1, 60, 1, -1), (2, 60, 1, 1)`)
	reservationCheck(t, ctx, pool, 101, 1, 1)
	reservationCheck(t, ctx, pool, 102, 2, 1)

	admission, stop := context.WithCancel(ctx)
	defer stop()
	var logs bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logs, nil))
	reserve := func(ctx context.Context, after int64, excluded []int64) (*domain.Batch, processing.ReservationInfo, error) {
		return processing.ReserveBatch(ctx, store, store, after, excluded)
	}
	client := resultsClient(func(_ context.Context, id int64, phones []domain.Phone) (map[domain.Phone]domain.Membership, error) {
		if id == 2 {
			stop()
		}
		return map[domain.Phone]domain.Membership{phones[0]: domain.MembershipPresent}, nil
	})
	worker := processing.NewWorker(store, client, time.Second, 3*time.Second, 1, log)
	processing.NewDispatcher(reserve, worker.Process, 1, 1, log).Run(admission, ctx)

	require.NoError(t, ctx.Err())
	reservationCount(t, ctx, pool, 1, domain.TaskPending, 1)
	reservationCount(t, ctx, pool, 2, domain.TaskDuplicate, 1)

	var entry struct {
		AdvertiserID int64  `json:"advertiser_id"`
		Operation    string `json:"operation"`
		Reason       string `json:"reason"`
	}
	require.NoError(t, json.NewDecoder(bytes.NewReader(logs.Bytes())).Decode(&entry))
	require.EqualValues(t, 1, entry.AdvertiserID)
	require.Equal(t, "load_quotas", entry.Operation)
	require.Equal(t, "invalid_quota", entry.Reason)
	for _, id := range []int64{101, 102} {
		var publicID, phone string
		require.NoError(t, pool.QueryRow(ctx, `SELECT c.public_id::text, p.phone
FROM checks c JOIN check_phones p ON p.check_id = c.id WHERE c.id = $1`, id).Scan(&publicID, &phone))
		require.NotContains(t, logs.String(), publicID)
		require.NotContains(t, logs.String(), phone)
	}
}

func TestReservationOrder(t *testing.T) {
	ctx, pool, store := reservationSetup(t)
	reservationExec(t, ctx, pool, `INSERT INTO advertisers VALUES (1, 4)`)
	reservationCheck(t, ctx, pool, 102, 1, 3)
	reservationCheck(t, ctx, pool, 101, 1, 4)
	reservationCheck(t, ctx, pool, 103, 1, 2)

	for _, want := range [][][2]int64{
		{{101, 1}, {102, 1}, {103, 1}, {101, 2}},
		{{102, 2}, {103, 2}, {101, 3}, {102, 3}},
		{{101, 4}},
	} {
		batch, _, err := processing.ReserveBatch(ctx, store, store, 1, nil)
		require.NoError(t, err)
		require.NotNil(t, batch)
		got := make([][2]int64, len(batch.Tasks))
		for i, task := range batch.Tasks {
			got[i] = [2]int64{task.CheckID, int64(task.PhonePosition)}
		}
		require.Equal(t, want, got)
	}
}

func TestReservationSkipsAdvertiserLockWithoutBlockingForeignKey(t *testing.T) {
	ctx, pool, store := reservationSetup(t)
	reservationExec(t, ctx, pool, `INSERT INTO advertisers VALUES (1), (2)`)
	reservationCheck(t, ctx, pool, 101, 1, 1)
	reservationCheck(t, ctx, pool, 102, 2, 1)

	// Use the original context to force competing operations onto another session.
	outer := ctx
	hold := reservationManagerFunc(func(ctx context.Context, fn func(context.Context) error) error {
		return store.WithinTransaction(ctx, func(ctx context.Context) error {
			if err := fn(ctx); err != nil {
				return err
			}
			batch, _, err := processing.ReserveBatch(outer, store, store, 0, nil)
			require.NoError(t, err)
			require.NotNil(t, batch)
			require.EqualValues(t, 2, batch.AdvertiserID)
			batch, _, err = processing.ReserveBatch(outer, store, store, 0, nil)
			require.NoError(t, err)
			require.Nil(t, batch)
			reservationCheck(t, outer, pool, 103, 1, 1)
			return nil
		})
	})
	batch, _, err := processing.ReserveBatch(ctx, hold, store, 0, nil)
	require.NoError(t, err)
	require.NotNil(t, batch)
	require.EqualValues(t, 1, batch.AdvertiserID)
}

func TestReservationCompetesForLastQuota(t *testing.T) {
	ctx, pool, store := reservationSetup(t)
	reservationExec(t, ctx, pool, `INSERT INTO advertisers VALUES (1, 1);
INSERT INTO advertiser_quotas (advertiser_id, period_seconds, request_limit, remaining) VALUES (1, 60, 1, 1), (1, 3600, 3, 3)`)
	reservationCheck(t, ctx, pool, 101, 1, 2)

	type outcome struct {
		b   *domain.Batch
		err error
	}
	start := make(chan struct{})
	outcomes := make(chan outcome, 2)
	for range 2 {
		go func() {
			<-start
			b, _, err := processing.ReserveBatch(ctx, store, store, 0, nil)
			outcomes <- outcome{b, err}
		}()
	}
	close(start)
	issued := 0
	for range 2 {
		result := <-outcomes
		require.NoError(t, result.err)
		if result.b != nil {
			issued += len(result.b.Tasks)
		}
	}
	require.Equal(t, 1, issued)
	batch, _, err := processing.ReserveBatch(ctx, store, store, 0, nil)
	require.NoError(t, err)
	require.Nil(t, batch)
	reservationCount(t, ctx, pool, 1, domain.TaskReserved, 1)
	reservationCount(t, ctx, pool, 1, domain.TaskPending, 1)
	var remaining int
	require.NoError(t, pool.QueryRow(ctx, `SELECT remaining FROM advertiser_quotas WHERE advertiser_id=1 AND period_seconds=3600`).Scan(&remaining))
	require.Equal(t, 2, remaining)
}

func TestReservationDoesNotLoseWorkOnRowCountMismatch(t *testing.T) {
	ctx, pool, store := reservationSetup(t)
	reservationExec(t, ctx, pool, `INSERT INTO advertisers VALUES (1);
INSERT INTO advertiser_quotas (advertiser_id, period_seconds, request_limit, remaining) VALUES (1, 60, 1, 1)`)
	reservationCheck(t, ctx, pool, 101, 1, 2)
	reservationExec(t, ctx, pool, `CREATE FUNCTION suppress_reservation_task_update() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NULL; END $$;
CREATE TRIGGER suppress_reservation_task_update BEFORE UPDATE ON check_tasks FOR EACH ROW
WHEN (OLD.phone_position = 2 AND NEW.status = 'reserved') EXECUTE FUNCTION suppress_reservation_task_update()`)
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		reservationExec(t, cleanup, pool, `DROP TRIGGER suppress_reservation_task_update ON check_tasks; DROP FUNCTION suppress_reservation_task_update()`)
	})

	batch, _, err := processing.ReserveBatch(ctx, store, store, 0, nil)
	require.Error(t, err)
	require.Nil(t, batch)
	reservationCount(t, ctx, pool, 1, domain.TaskPending, 2)
	var remaining int
	var resetsAt *time.Time
	require.NoError(t, pool.QueryRow(ctx, `SELECT remaining, resets_at FROM advertiser_quotas WHERE advertiser_id=1`).Scan(&remaining, &resetsAt))
	require.Equal(t, 1, remaining)
	require.Nil(t, resetsAt)
}

type reservationManagerFunc func(context.Context, func(context.Context) error) error

func (m reservationManagerFunc) WithinTransaction(
	ctx context.Context,
	fn func(context.Context) error,
) error {
	return m(ctx, fn)
}

func TestReservationNeedsCommitAcknowledgment(t *testing.T) {
	ctx, pool, store := reservationSetup(t)
	reservationExec(t, ctx, pool, `INSERT INTO advertisers VALUES (1)`)
	reservationCheck(t, ctx, pool, 101, 1, 1)
	manager := reservationManagerFunc(func(ctx context.Context, fn func(context.Context) error) error {
		if err := store.WithinTransaction(ctx, fn); err != nil {
			return err
		}
		return transaction.ErrUnavailable
	})

	batch, _, err := processing.ReserveBatch(ctx, manager, store, 0, nil)
	require.ErrorIs(t, err, transaction.ErrUnavailable)
	require.Nil(t, batch)
	batch, _, err = processing.ReserveBatch(ctx, store, store, 0, nil)
	require.NoError(t, err)
	require.Nil(t, batch)
	reservationCount(t, ctx, pool, 1, domain.TaskReserved, 1)
}

func TestReservationBatchSizes(t *testing.T) {
	for _, tc := range []struct {
		name    string
		limit   *int
		size    int
		batches []int
	}{
		{name: "one", limit: new(1), size: 2, batches: []int{1, 1}},
		{name: "one thousand", limit: new(1000), size: 1200, batches: []int{1000, 200}},
		{name: "unlimited", size: 10000, batches: []int{10000, 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, pool, store := reservationSetup(t)
			reservationExec(t, ctx, pool, `INSERT INTO advertisers VALUES (1, $1)`, tc.limit)
			reservationCheck(t, ctx, pool, 101, 1, tc.size)
			if tc.limit == nil {
				reservationCheck(t, ctx, pool, 102, 1, 1)
			}
			for _, want := range tc.batches {
				batch, _, err := processing.ReserveBatch(ctx, store, store, 0, nil)
				require.NoError(t, err)
				require.NotNil(t, batch)
				require.Len(t, batch.Tasks, want)
			}
		})
	}
}

func TestReservationCountsTasksBeforeDeduplicatingPhones(t *testing.T) {
	ctx, pool, store := reservationSetup(t)
	reservationExec(t, ctx, pool, `INSERT INTO advertisers VALUES (1, 3)`)
	for id := int64(101); id <= 104; id++ {
		reservationCheck(t, ctx, pool, id, 1, 1)
	}
	reservationExec(t, ctx, pool, `UPDATE check_phones SET phone=(SELECT phone FROM check_phones WHERE check_id=101) WHERE check_id=102`)

	batch, _, err := processing.ReserveBatch(ctx, store, store, 0, nil)
	require.NoError(t, err)
	require.NotNil(t, batch)
	require.Len(t, batch.Tasks, 3)
	require.Len(t, batch.Prepare(time.Now().UTC()), 2)
	reservationCount(t, ctx, pool, 1, domain.TaskPending, 1)
}

func TestReservationCursorWrapsWithExclusions(t *testing.T) {
	ctx, pool, store := reservationSetup(t)
	now := time.Now().UTC()
	reservationExec(t, ctx, pool, `INSERT INTO advertisers VALUES (1, 1), (2, 1), (3, 1), (4, 1)`)
	reservationExec(t, ctx, pool, `INSERT INTO advertiser_quotas (advertiser_id, period_seconds, request_limit, remaining, resets_at, exhausted_at)
VALUES (2, 60, 1, 0, $1, $2)`, now.Add(time.Minute), now)
	for id := int64(1); id <= 4; id++ {
		reservationCheck(t, ctx, pool, 100+id, id, 3)
	}

	var cursor int64
	for _, want := range []int64{1, 3, 1} {
		batch, _, err := processing.ReserveBatch(ctx, store, store, cursor, []int64{4})
		require.NoError(t, err)
		require.NotNil(t, batch)
		require.Equal(t, want, batch.AdvertiserID)
		cursor = batch.AdvertiserID
	}
	reservationExec(t, ctx, pool, `UPDATE advertiser_quotas SET resets_at=$1 WHERE advertiser_id=2`, time.Now().UTC())
	batch, _, err := processing.ReserveBatch(ctx, store, store, cursor, []int64{4})
	require.NoError(t, err)
	require.NotNil(t, batch)
	require.EqualValues(t, 2, batch.AdvertiserID)
}

func TestReservationDoesNotSpendOnExpiredCheck(t *testing.T) {
	ctx, pool, store := reservationSetup(t)
	reservationExec(t, ctx, pool, `INSERT INTO advertisers VALUES (1);
INSERT INTO advertiser_quotas (advertiser_id, period_seconds, request_limit, remaining) VALUES (1, 60, 1, 1)`)
	reservationCheck(t, ctx, pool, 101, 1, 1)
	reservationExec(t, ctx, pool, `UPDATE checks SET deadline_at=$1`, time.Now().UTC())

	batch, _, err := processing.ReserveBatch(ctx, store, store, 0, nil)
	require.NoError(t, err)
	require.Nil(t, batch)
	var remaining int
	require.NoError(t, pool.QueryRow(ctx, `SELECT remaining FROM advertiser_quotas WHERE advertiser_id=1`).Scan(&remaining))
	require.Equal(t, 1, remaining)
}

func TestReservationRechecksQuotaAfterCandidateFilter(t *testing.T) {
	ctx, pool, store := reservationSetup(t)
	reservationExec(t, ctx, pool, `INSERT INTO advertisers VALUES (1);
INSERT INTO advertiser_quotas (advertiser_id, period_seconds, request_limit, remaining) VALUES (1, 60, 1, 1), (1, 3600, 1, 1)`)
	reservationCheck(t, ctx, pool, 101, 1, 1)
	wrapped := reservationQuotaRead{Store: store, load: func(ctx context.Context, id int64) ([]domain.Quota, error) {
		// Make the selected advertiser's quota unavailable before the authoritative read.
		now := time.Now().UTC()
		_, err := store.DB(ctx).Exec(ctx, `UPDATE advertiser_quotas SET remaining=0, resets_at=$2, exhausted_at=$3
WHERE advertiser_id=$1 AND period_seconds=60`, id, now.Add(time.Minute), now)
		if err != nil {
			return nil, err
		}
		return store.LoadQuotas(ctx, id)
	}}
	batch, _, err := processing.ReserveBatch(ctx, store, wrapped, 0, nil)
	require.NoError(t, err)
	require.Nil(t, batch)
	reservationCount(t, ctx, pool, 1, domain.TaskPending, 1)
	var remaining int
	require.NoError(t, pool.QueryRow(ctx, `SELECT remaining FROM advertiser_quotas WHERE advertiser_id=1 AND period_seconds=3600`).Scan(&remaining))
	require.Equal(t, 1, remaining)
}

type reservationQuotaRead struct {
	*postgres.Store
	load func(context.Context, int64) ([]domain.Quota, error)
}

func (s reservationQuotaRead) LoadQuotas(ctx context.Context, id int64) ([]domain.Quota, error) {
	return s.load(ctx, id)
}

func TestReservationRejectsElapsedQuotaWindowBeforeCommit(t *testing.T) {
	for _, phase := range []string{"reading quotas", "after writing quotas"} {
		t.Run(phase, func(t *testing.T) {
			ctx, pool, store := reservationSetup(t)
			reservationExec(t, ctx, pool, `INSERT INTO advertisers VALUES (1);
INSERT INTO advertiser_quotas (advertiser_id, period_seconds, request_limit, remaining) VALUES (1, 1, 1, 1)`)
			reservationCheck(t, ctx, pool, 101, 1, 1)
			var dispatch processing.DispatchStore = reservationDelayedWrite{Store: store}
			if phase == "reading quotas" {
				dispatch = reservationQuotaRead{Store: store, load: func(ctx context.Context, id int64) ([]domain.Quota, error) {
					quotas, err := store.LoadQuotas(ctx, id)
					if err != nil {
						return nil, err
					}
					return quotas, awaitReservationWindow(ctx, quotas[0].Period)
				}}
			}

			batch, _, err := processing.ReserveBatch(ctx, store, dispatch, 0, nil)
			require.NoError(t, err)
			require.Nil(t, batch)
			reservationCount(t, ctx, pool, 1, domain.TaskPending, 1)
			var remaining int
			require.NoError(t, pool.QueryRow(ctx, `SELECT remaining FROM advertiser_quotas WHERE advertiser_id=1`).Scan(&remaining))
			require.Equal(t, 1, remaining)
		})
	}
}

type reservationDelayedWrite struct{ *postgres.Store }

func (s reservationDelayedWrite) SaveQuotas(ctx context.Context, a domain.Advertiser) error {
	if err := s.Store.SaveQuotas(ctx, a); err != nil {
		return err
	}
	return awaitReservationWindow(ctx, a.Quotas[0].Period)
}

func awaitReservationWindow(ctx context.Context, period time.Duration) error {
	timer := time.NewTimer(period)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
