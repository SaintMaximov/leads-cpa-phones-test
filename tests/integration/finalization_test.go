package integration

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/postgres"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/processing"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

func TestFinalizerDecidesPendingFromStoredQuota(t *testing.T) {
	db := testPool(t)
	ctx := t.Context()
	now := time.Now().UTC()
	end := now.Add(time.Hour)
	_, err := db.Exec(ctx, `INSERT INTO advertisers(id) VALUES (1), (2);
		INSERT INTO advertiser_quotas(advertiser_id, period_seconds, request_limit, remaining)
		VALUES (1, 3600, 1, 1)`)
	require.NoError(t, err)
	_, err = db.Exec(ctx, `INSERT INTO advertiser_quotas VALUES (2, 3600, 1, 0, $1, $2)`, end, now)
	require.NoError(t, err)
	expired := insertFinalizationTask(t, db, 1, now.Add(-time.Hour), "pending")
	beyondWindow := insertFinalizationTask(t, db, 2, end.Add(time.Hour), "pending")
	blocked := insertFinalizationTask(t, db, 2, end, "pending")
	atExhaustion := insertFinalizationTask(t, db, 2, now, "pending")
	store := postgres.New(db, 3*time.Second)
	_, err = processing.NewFinalizer(store, store, 6*time.Second, slog.Default()).RunOnce(ctx, ctx)
	require.NoError(t, err)
	assertFinalizationStatus(t, db, expired, "error")
	assertFinalizationStatus(t, db, beyondWindow, "pending")
	assertFinalizationStatus(t, db, blocked, "limit")
	assertFinalizationStatus(t, db, atExhaustion, "error")
}

func TestFinalizerUsesOnePortionPerAdvertiser(t *testing.T) {
	db := testPool(t)
	ctx := t.Context()
	now := time.Now().UTC()
	_, err := db.Exec(ctx, `INSERT INTO advertisers(id) VALUES (1)`)
	require.NoError(t, err)
	_, err = db.Exec(ctx, `INSERT INTO advertiser_quotas VALUES (1, 3600, 1, 0, $1, $2)`,
		now.Add(30*time.Minute), now.Add(-30*time.Minute))
	require.NoError(t, err)
	var checkID int64
	require.NoError(t, db.QueryRow(ctx, `INSERT INTO checks(public_id, created_at, deadline_at)
		VALUES (gen_random_uuid(), $1, $2) RETURNING id`,
		now.Add(-10*time.Minute), now.Add(-9*time.Minute)).Scan(&checkID))
	_, err = db.Exec(ctx, `INSERT INTO check_phones
		SELECT $1, n, '79' || lpad(n::text, 9, '0') FROM generate_series(1, 1001) AS n`, checkID)
	require.NoError(t, err)
	_, err = db.Exec(ctx, `INSERT INTO check_tasks
		SELECT check_id, position, 1, 'pending' FROM check_phones WHERE check_id=$1`, checkID)
	require.NoError(t, err)

	store := postgres.New(db, 3*time.Second)
	finalizer := processing.NewFinalizer(store, store, time.Minute, slog.Default())
	more, err := finalizer.RunOnce(ctx, ctx)
	require.NoError(t, err)
	require.True(t, more)
	var remaining []int32
	require.NoError(t, db.QueryRow(ctx, `SELECT array_agg(phone_position ORDER BY phone_position)
		FROM check_tasks WHERE check_id=$1 AND status='pending'`, checkID).Scan(&remaining))
	require.Equal(t, []int32{1001}, remaining)

	more, err = finalizer.RunOnce(ctx, ctx)
	require.NoError(t, err)
	require.False(t, more)
	var limited int
	require.NoError(t, db.QueryRow(ctx, `SELECT count(*) FROM check_tasks WHERE check_id=$1 AND status='limit'`, checkID).Scan(&limited))
	require.Equal(t, 1001, limited)
}

func TestFinalizerSkipsAdvertiserBeingReserved(t *testing.T) {
	db := testPool(t)
	ctx := t.Context()
	now := time.Now().UTC()
	_, err := db.Exec(ctx, `INSERT INTO advertisers(id) VALUES (1), (2)`)
	require.NoError(t, err)
	held := insertFinalizationTask(t, db, 1, now.Add(-time.Minute), "pending")
	free := insertFinalizationTask(t, db, 2, now.Add(-time.Minute), "pending")
	tx, err := db.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, `SELECT id FROM advertisers WHERE id=1 FOR NO KEY UPDATE`)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `UPDATE check_tasks SET status='reserved' WHERE check_id=$1`, held)
	require.NoError(t, err)
	store := postgres.New(db, 3*time.Second)
	finalizer := processing.NewFinalizer(store, store, time.Hour, slog.Default())
	_, err = finalizer.RunOnce(ctx, ctx)
	require.NoError(t, err)
	assertFinalizationStatus(t, db, held, "pending")
	assertFinalizationStatus(t, db, free, "error")
	require.NoError(t, tx.Commit(ctx))
	_, err = finalizer.RunOnce(ctx, ctx)
	require.NoError(t, err)
	assertFinalizationStatus(t, db, held, "reserved")
}

func TestRecoveryLimitsExpiredReservationsToOnePortion(t *testing.T) {
	ctx, pool, store := reservationSetup(t)
	reservationExec(t, ctx, pool, `INSERT INTO advertisers (id) VALUES (1)`)
	reservationCheck(t, ctx, pool, 101, 1, 3000)
	reservationExec(t, ctx, pool, `UPDATE checks SET deadline_at = $1`, time.Now().UTC().Add(-time.Hour))
	reservationExec(t, ctx, pool, `ANALYZE check_tasks`)
	reservationExec(t, ctx, pool, `UPDATE check_tasks SET status = 'reserved'`)

	finalizer := processing.NewFinalizer(store, store, time.Minute, slog.Default())
	more, err := finalizer.RunOnce(ctx, ctx)
	require.NoError(t, err)
	require.True(t, more)
	reservationCount(t, ctx, pool, 1, "error", 1000)
	reservationCount(t, ctx, pool, 1, "reserved", 2000)
}

func TestFinalizerRecoversOnlyAvailableExpiredReserves(t *testing.T) {
	db := testPool(t)
	ctx := t.Context()
	now := time.Now().UTC()
	_, err := db.Exec(ctx, `INSERT INTO advertisers(id) VALUES (1)`)
	require.NoError(t, err)
	holding := insertFinalizationTask(t, db, 1, now.Add(-2*time.Hour), "reserved")
	overdue := insertFinalizationTask(t, db, 1, now.Add(-2*time.Hour), "reserved")
	protected := insertFinalizationTask(t, db, 1, now.Add(-time.Minute), "reserved")
	tx, err := db.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, `UPDATE check_tasks SET status='new' WHERE check_id=$1`, holding)
	require.NoError(t, err)
	store := postgres.New(db, 3*time.Second)
	finalizer := processing.NewFinalizer(store, store, time.Hour, slog.Default())
	more, err := finalizer.RunOnce(ctx, ctx)
	require.NoError(t, err)
	require.False(t, more)
	assertFinalizationStatus(t, db, overdue, "error")
	assertFinalizationStatus(t, db, protected, "reserved")
	require.NoError(t, tx.Commit(ctx))
	_, err = finalizer.RunOnce(ctx, ctx)
	require.NoError(t, err)
	assertFinalizationStatus(t, db, holding, "new")
}

func TestFinalizerContinuesAfterIndependentFailures(t *testing.T) {
	for _, tc := range []struct {
		name             string
		quota, deadlines bool
		wantQuotaStatus  string
		wantDueStatus    string
	}{
		{"quota search fails", true, false, "pending", "error"},
		{"deadline search fails", false, true, "limit", "pending"},
		{"both searches fail", true, true, "pending", "pending"},
		{"one advertiser fails", false, false, "limit", "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := testPool(t)
			ctx := t.Context()
			now := time.Now().UTC()
			_, err := db.Exec(ctx, `INSERT INTO advertisers(id) VALUES (1), (2), (3);
				INSERT INTO advertiser_quotas(advertiser_id, period_seconds, request_limit, remaining)
				VALUES (1, 3600, 1, -1)`)
			require.NoError(t, err)
			_, err = db.Exec(ctx, `INSERT INTO advertiser_quotas VALUES (2, 3600, 1, 0, $1, $2)`, now.Add(time.Hour), now)
			require.NoError(t, err)
			bad := insertFinalizationTask(t, db, 1, now.Add(-time.Hour), "pending")
			quota := insertFinalizationTask(t, db, 2, now.Add(time.Minute), "pending")
			due := insertFinalizationTask(t, db, 3, now.Add(-time.Hour), "pending")
			stranded := insertFinalizationTask(t, db, 3, now.Add(-time.Hour), "reserved")
			store := postgres.New(db, 3*time.Second)
			candidates := finalizationCandidateFailures{Store: store, quota: tc.quota, deadlines: tc.deadlines}
			_, err = processing.NewFinalizer(candidates, store, time.Minute, slog.Default()).RunOnce(ctx, ctx)
			require.Error(t, err)
			assertFinalizationStatus(t, db, bad, "pending")
			assertFinalizationStatus(t, db, quota, tc.wantQuotaStatus)
			assertFinalizationStatus(t, db, due, tc.wantDueStatus)
			assertFinalizationStatus(t, db, stranded, "error")
		})
	}
}

type finalizationCandidateFailures struct {
	*postgres.Store
	quota, deadlines bool
}

func (s finalizationCandidateFailures) FindQuotaFinalizationAdvertisers(
	ctx context.Context,
) ([]int64, error) {
	if s.quota {
		return nil, errors.New("quota search unavailable")
	}
	return s.Store.FindQuotaFinalizationAdvertisers(ctx)
}

func (s finalizationCandidateFailures) FindDeadlineFinalizationAdvertisers(
	ctx context.Context,
) ([]int64, error) {
	if s.deadlines {
		return nil, errors.New("deadline search unavailable")
	}
	return s.Store.FindDeadlineFinalizationAdvertisers(ctx)
}

func insertFinalizationTask(
	t *testing.T,
	db *pgxpool.Pool,
	advertiserID int64,
	deadline time.Time,
	status string,
) int64 {
	t.Helper()
	ctx := t.Context()
	var id int64
	require.NoError(t, db.QueryRow(ctx, `INSERT INTO checks(public_id, created_at, deadline_at)
		VALUES (gen_random_uuid(), $1::timestamptz - interval '10 seconds', $1) RETURNING id`, deadline).Scan(&id))
	_, err := db.Exec(ctx, `INSERT INTO check_phones VALUES ($1, 0, '79000000000')`, id)
	require.NoError(t, err)
	_, err = db.Exec(ctx, `INSERT INTO check_tasks VALUES ($1, 0, $2, $3)`, id, advertiserID, status)
	require.NoError(t, err)
	return id
}

func assertFinalizationStatus(t *testing.T, db *pgxpool.Pool, id int64, want string) {
	t.Helper()
	var got string
	require.NoError(t, db.QueryRow(t.Context(), `SELECT status FROM check_tasks WHERE check_id=$1`, id).Scan(&got))
	require.Equal(t, want, got)
}
