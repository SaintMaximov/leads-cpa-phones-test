package integration

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/postgres"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/processing"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

const resultsDBTimeout = time.Second

type resultsClient func(context.Context, int64, []domain.Phone) (map[domain.Phone]domain.Membership, error)

func (f resultsClient) Check(
	ctx context.Context,
	id int64,
	phones []domain.Phone,
) (map[domain.Phone]domain.Membership, error) {
	return f(ctx, id, phones)
}

func resultsFixture(t *testing.T) (*pgxpool.Pool, *postgres.Store, time.Time) {
	t.Helper()
	testPool(t)
	cfg, err := pgxpool.ParseConfig(testDSN)
	require.NoError(t, err)
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	_, err = pool.Exec(t.Context(), `INSERT INTO advertisers (id) VALUES (10), (20)`)
	require.NoError(t, err)
	return pool, postgres.New(pool, resultsDBTimeout), time.Now().UTC()
}

func resultsCheck(
	t *testing.T,
	pool *pgxpool.Pool,
	deadline time.Time,
	phones ...domain.Phone,
) []domain.Task {
	t.Helper()
	ctx := t.Context()
	var id int64
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO checks (public_id, created_at, deadline_at)
 VALUES (gen_random_uuid(), $1::timestamptz - interval '1 minute', $1) RETURNING id`, deadline).Scan(&id))
	tasks := make([]domain.Task, len(phones))
	for i, phone := range phones {
		_, err := pool.Exec(ctx, `INSERT INTO check_phones (check_id, position, phone) VALUES ($1, $2, $3)`, id, i, phone)
		require.NoError(t, err)
		_, err = pool.Exec(ctx, `INSERT INTO check_tasks (check_id, phone_position, advertiser_id, status)
 VALUES ($1, $2, 10, 'reserved'), ($1, $2, 20, 'reserved')`, id, i)
		require.NoError(t, err)
		tasks[i] = domain.Task{CheckID: id, PhonePosition: i, Phone: phone, LaunchDeadlineAt: deadline, Status: domain.TaskReserved}
	}
	return tasks
}

func resultsStatus(
	t *testing.T,
	pool *pgxpool.Pool,
	advertiserID int64,
	task domain.Task,
) domain.TaskStatus {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), resultsDBTimeout)
	defer cancel()
	var status domain.TaskStatus
	require.NoError(t, pool.QueryRow(ctx, `SELECT status FROM check_tasks
 WHERE check_id = $1 AND phone_position = $2 AND advertiser_id = $3`, task.CheckID, task.PhonePosition, advertiserID).Scan(&status))
	return status
}

func TestResultsWorkerSendsOnlyConfirmedUnexpiredPhones(t *testing.T) {
	pool, store, now := resultsFixture(t)
	live := resultsCheck(t, pool, now.Add(time.Hour), "70000000001", "70000000002", "70000000003")
	expired := resultsCheck(t, pool, now.Add(-time.Hour), live[0].Phone)
	duplicate := resultsCheck(t, pool, now.Add(time.Hour), live[0].Phone)
	_, err := pool.Exec(t.Context(), `UPDATE check_tasks SET status = 'duplicate'
 WHERE check_id = $1 AND phone_position = $2 AND advertiser_id = 10`, live[1].CheckID, live[1].PhonePosition)
	require.NoError(t, err)
	// Use a different order than the index order; the other advertiser still has all keys reserved.
	batch := domain.Batch{AdvertiserID: 10, Tasks: []domain.Task{expired[0], live[2], live[1], duplicate[0], live[0]}}
	calls := 0
	client := resultsClient(func(_ context.Context, id int64, phones []domain.Phone) (map[domain.Phone]domain.Membership, error) {
		calls++
		require.EqualValues(t, 10, id)
		require.ElementsMatch(t, []domain.Phone{live[0].Phone, live[2].Phone}, phones)
		return nil, domain.ErrRateLimited
	})
	worker := processing.NewWorker(store, client, time.Second, resultsDBTimeout, 1, slog.New(slog.DiscardHandler))
	require.NoError(t, worker.Process(t.Context(), batch))
	require.Equal(t, 1, calls)
	for i, want := range []domain.TaskStatus{domain.TaskError, domain.TaskLimit, domain.TaskDuplicate, domain.TaskLimit, domain.TaskLimit} {
		require.Equal(t, want, resultsStatus(t, pool, 10, batch.Tasks[i]))
		require.Equal(t, domain.TaskReserved, resultsStatus(t, pool, 20, batch.Tasks[i]))
	}
}

func TestResultsWorkerSkipsEntirelyStaleBatch(t *testing.T) {
	pool, store, now := resultsFixture(t)
	tasks := resultsCheck(t, pool, now.Add(-time.Hour), "70000000001")
	client := resultsClient(func(context.Context, int64, []domain.Phone) (map[domain.Phone]domain.Membership, error) {
		t.Error("expired batch was sent")
		return nil, nil
	})
	worker := processing.NewWorker(store, client, time.Second, resultsDBTimeout, 1, slog.New(slog.DiscardHandler))
	require.NoError(t, worker.Process(t.Context(), domain.Batch{AdvertiserID: 10, Tasks: tasks}))
	require.Equal(t, domain.TaskError, resultsStatus(t, pool, 10, tasks[0]))
}

func TestResultsWorkerPublishesPartialResponseWhileAnotherCallWaits(t *testing.T) {
	pool, store, now := resultsFixture(t)
	tasks := resultsCheck(t, pool, now.Add(time.Hour), "70000000001", "70000000002", "70000000003")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	started := make(chan struct{})
	finished := make(chan error, 1)
	client := resultsClient(func(ctx context.Context, id int64, _ []domain.Phone) (map[domain.Phone]domain.Membership, error) {
		if id == 10 {
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return map[domain.Phone]domain.Membership{
			tasks[0].Phone: domain.MembershipPresent,
			tasks[2].Phone: domain.MembershipAbsent,
			"70000000009":  domain.MembershipAbsent,
		}, nil
	})
	worker := processing.NewWorker(store, client, 3*time.Second, resultsDBTimeout, 1, slog.New(slog.DiscardHandler))
	slow := append([]domain.Task(nil), tasks...)
	go func() { finished <- worker.Process(ctx, domain.Batch{AdvertiserID: 10, Tasks: slow}) }()
	defer func() {
		cancel()
		require.ErrorIs(t, <-finished, context.Canceled)
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("advertiser call did not start")
	}
	require.NoError(t, worker.Process(ctx, domain.Batch{AdvertiserID: 20, Tasks: tasks}))
	for i, want := range []domain.TaskStatus{domain.TaskDuplicate, domain.TaskError, domain.TaskNew} {
		require.Equal(t, want, resultsStatus(t, pool, 20, tasks[i]))
		require.Equal(t, domain.TaskReserved, resultsStatus(t, pool, 10, tasks[i]))
	}
}

func TestResultsWorkerSavesTimeoutUsingSeparateDBContext(t *testing.T) {
	pool, store, now := resultsFixture(t)
	tasks := resultsCheck(t, pool, now.Add(time.Hour), "70000000001")
	calls := 0
	client := resultsClient(func(ctx context.Context, _ int64, _ []domain.Phone) (map[domain.Phone]domain.Membership, error) {
		calls++
		<-ctx.Done()
		// A success returned after the call expires is still a timeout.
		return map[domain.Phone]domain.Membership{tasks[0].Phone: domain.MembershipAbsent}, nil
	})
	worker := processing.NewWorker(store, client, 10*time.Millisecond, resultsDBTimeout, 1, slog.New(slog.DiscardHandler))
	require.NoError(t, worker.Process(t.Context(), domain.Batch{AdvertiserID: 10, Tasks: tasks}))
	require.Equal(t, 1, calls)
	require.Equal(t, domain.TaskError, resultsStatus(t, pool, 10, tasks[0]))
}

var errResultsVerification = errors.New("could not confirm reservation")

type resultsFailVerify struct{ *postgres.Store }

func (resultsFailVerify) VerifyReserved(context.Context, domain.Batch) ([]bool, error) {
	return nil, errResultsVerification
}

func TestResultsWorkerDoesNotSendOnVerificationFailure(t *testing.T) {
	pool, store, now := resultsFixture(t)
	tasks := resultsCheck(t, pool, now.Add(time.Hour), "70000000001")
	client := resultsClient(func(context.Context, int64, []domain.Phone) (map[domain.Phone]domain.Membership, error) {
		t.Error("unconfirmed batch was sent")
		return nil, nil
	})
	worker := processing.NewWorker(resultsFailVerify{store}, client, time.Second, resultsDBTimeout, 1, slog.New(slog.DiscardHandler))
	require.ErrorIs(t, worker.Process(t.Context(), domain.Batch{AdvertiserID: 10, Tasks: tasks}), errResultsVerification)
	require.Equal(t, domain.TaskError, resultsStatus(t, pool, 10, tasks[0]))
}

func TestResultsWorkerDoesNotResendAfterDatabaseWriteFails(t *testing.T) {
	ctx := t.Context()
	pool, store, _ := resultsFixture(t)
	reservationExec(t, ctx, pool, `INSERT INTO advertiser_quotas
 (advertiser_id, period_seconds, request_limit, remaining) VALUES (10, 3600, 2, 2)`)
	reservationCheck(t, ctx, pool, 101, 10, 1)
	batch, _, err := processing.ReserveBatch(ctx, store, store, 0, nil)
	require.NoError(t, err)
	require.NotNil(t, batch)
	require.Len(t, batch.Tasks, 1)
	task := batch.Tasks[0]

	// The worker's single connection can verify the reservation but cannot save results.
	reservationExec(t, ctx, pool, `SET default_transaction_read_only = on`)
	otherPool, err := pgxpool.New(ctx, testDSN)
	require.NoError(t, err)
	t.Cleanup(otherPool.Close)
	other := postgres.New(otherPool, resultsDBTimeout)

	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	calls := 0
	client := resultsClient(func(_ context.Context, id int64, phones []domain.Phone) (map[domain.Phone]domain.Membership, error) {
		calls++
		require.Equal(t, int64(10), id)
		require.Equal(t, []domain.Phone{task.Phone}, phones)
		return nil, errors.New("external failure for phone " + string(task.Phone))
	})
	worker := processing.NewWorker(store, client, time.Second, resultsDBTimeout, 1, logger)
	var writeErr *pgconn.PgError
	require.ErrorAs(t, worker.Process(ctx, *batch), &writeErr)
	require.Equal(t, "25006", writeErr.Code)
	require.Equal(t, 1, calls)
	require.Equal(t, domain.TaskReserved, resultsStatus(t, otherPool, 10, task))

	// The reservation is still fresh and a second request is affordable, but another instance cannot pick up this task.
	require.True(t, task.CanLaunch(time.Now().UTC()))
	retry, _, err := processing.ReserveBatch(ctx, other, other, 0, nil)
	require.NoError(t, err)
	require.Nil(t, retry)

	reservationExec(t, ctx, otherPool, `UPDATE checks
 SET created_at = created_at - interval '2 minutes', deadline_at = deadline_at - interval '2 minutes'
 WHERE id = $1`, task.CheckID)
	finalizer := processing.NewFinalizer(other, other, time.Second, logger)
	_, err = finalizer.RunOnce(ctx, ctx)
	require.NoError(t, err)
	require.Equal(t, domain.TaskError, resultsStatus(t, otherPool, 10, task))
	quotas, err := other.LoadQuotas(ctx, 10)
	require.NoError(t, err)
	require.Len(t, quotas, 1)
	require.Equal(t, 1, quotas[0].Remaining)

	require.Contains(t, logs.String(), "level=WARN")
	require.NotContains(t, logs.String(), string(task.Phone))
	require.NotContains(t, logs.String(), "level=ERROR")
}

func TestResultsStoreDoesNotOverwriteFinalizedTasks(t *testing.T) {
	pool, store, now := resultsFixture(t)
	first := resultsCheck(t, pool, now.Add(-time.Hour), "70000000001", "70000000002")
	second := resultsCheck(t, pool, now.Add(-time.Hour), "70000000001")
	_, err := pool.Exec(t.Context(), `UPDATE check_tasks SET status = 'error'
 WHERE check_id = $1 AND phone_position = $2 AND advertiser_id = 10`, first[0].CheckID, first[0].PhonePosition)
	require.NoError(t, err)
	first[0].Status, first[1].Status, second[0].Status = domain.TaskNew, domain.TaskDuplicate, domain.TaskNew
	batch := domain.Batch{AdvertiserID: 10, Tasks: append(first, second...)}
	require.NoError(t, store.SaveResults(t.Context(), batch))
	for i, want := range []domain.TaskStatus{domain.TaskError, domain.TaskDuplicate, domain.TaskNew} {
		require.Equal(t, want, resultsStatus(t, pool, 10, batch.Tasks[i]))
		require.Equal(t, domain.TaskReserved, resultsStatus(t, pool, 20, batch.Tasks[i]))
	}
}
