package integration

import (
	"testing"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/postgres"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/processing"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

func TestCleanupPreservesFreshAndActiveChecks(t *testing.T) {
	db := testPool(t)
	ctx := t.Context()
	var now time.Time
	require.NoError(t, db.QueryRow(ctx, `SELECT statement_timestamp()`).Scan(&now))
	seedCleanupCatalog(t, db)
	old := now.Add(-time.Hour)
	completed := insertCleanupCheck(t, db, old, "error")
	fresh := insertCleanupCheck(t, db, now, "new")
	pending := insertCleanupCheck(t, db, old, "pending")
	reserved := insertCleanupCheck(t, db, old, "reserved")
	store := postgres.New(db, 3*time.Second)
	cleanup := processing.NewCleanup(store, store, time.Hour)
	more, err := cleanup.RunOnce(ctx)
	require.NoError(t, err)
	require.False(t, more)
	assertCleanupChecks(t, db, []int64{fresh, pending, reserved})
	var phones, offers, tasks, catalogs int
	require.NoError(t, db.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM check_phones WHERE check_id=$1),
		(SELECT count(*) FROM check_offers WHERE check_id=$1),
		(SELECT count(*) FROM check_tasks WHERE check_id=$1),
		(SELECT count(*) FROM offers WHERE id=1)`, completed).Scan(&phones, &offers, &tasks, &catalogs))
	require.Zero(t, phones)
	require.Zero(t, offers)
	require.Zero(t, tasks)
	require.Equal(t, 1, catalogs)
}

func TestCleanupSkipsLockedOldestInTenCheckPortions(t *testing.T) {
	db := testPool(t)
	ctx := t.Context()
	var now time.Time
	require.NoError(t, db.QueryRow(ctx, `SELECT statement_timestamp()`).Scan(&now))
	seedCleanupCatalog(t, db)
	ids := make([]int64, 12)
	for i := range ids {
		ids[i] = insertCleanupCheck(t, db, now.Add(-time.Hour), "new")
	}
	tx, err := db.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, `SELECT id FROM checks WHERE id=$1 FOR UPDATE`, ids[0])
	require.NoError(t, err)
	store := postgres.New(db, 3*time.Second)
	cleanup := processing.NewCleanup(store, store, time.Hour)
	more, err := cleanup.RunOnce(ctx)
	require.NoError(t, err)
	require.True(t, more)
	assertCleanupChecks(t, db, []int64{ids[0], ids[11]})
	more, err = cleanup.RunOnce(ctx)
	require.NoError(t, err)
	require.False(t, more)
	assertCleanupChecks(t, db, ids[:1])
	require.NoError(t, tx.Commit(ctx))
	more, err = cleanup.RunOnce(ctx)
	require.NoError(t, err)
	require.False(t, more)
	assertCleanupChecks(t, db, nil)
}

func TestCleanupRollsBackWhenDeletionFails(t *testing.T) {
	db := testPool(t)
	ctx := t.Context()
	var now time.Time
	require.NoError(t, db.QueryRow(ctx, `SELECT statement_timestamp()`).Scan(&now))
	seedCleanupCatalog(t, db)
	id := insertCleanupCheck(t, db, now.Add(-time.Hour), "new")
	_, err := db.Exec(ctx, `CREATE FUNCTION refuse_cleanup() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'deletion fails'; END $$;
		CREATE TRIGGER refuse_cleanup BEFORE DELETE ON checks FOR EACH ROW EXECUTE FUNCTION refuse_cleanup()`)
	require.NoError(t, err)
	defer func() {
		_, err := db.Exec(ctx, `DROP FUNCTION refuse_cleanup() CASCADE`)
		require.NoError(t, err)
	}()
	store := postgres.New(db, 3*time.Second)
	more, err := processing.NewCleanup(store, store, time.Hour).RunOnce(ctx)
	require.Error(t, err)
	require.False(t, more)
	assertCleanupChecks(t, db, []int64{id})
	var locked int64
	require.NoError(t, db.QueryRow(ctx, `SELECT id FROM checks WHERE id=$1 FOR UPDATE NOWAIT`, id).Scan(&locked))
	require.Equal(t, id, locked)
}

func seedCleanupCatalog(t *testing.T, db *pgxpool.Pool) {
	t.Helper()
	_, err := db.Exec(t.Context(), `INSERT INTO advertisers (id) VALUES (1); INSERT INTO offers VALUES (1, 1)`)
	require.NoError(t, err)
}

func insertCleanupCheck(t *testing.T, db *pgxpool.Pool, created time.Time, status string) int64 {
	t.Helper()
	ctx := t.Context()
	var id int64
	require.NoError(t, db.QueryRow(ctx, `INSERT INTO checks(public_id, created_at, deadline_at)
		VALUES (gen_random_uuid(), $1, $1::timestamptz + interval '10 seconds') RETURNING id`, created).Scan(&id))
	_, err := db.Exec(ctx, `INSERT INTO check_phones VALUES ($1, 0, '79000000000')`, id)
	require.NoError(t, err)
	_, err = db.Exec(ctx, `INSERT INTO check_offers VALUES ($1, 1, 1, 0)`, id)
	require.NoError(t, err)
	_, err = db.Exec(ctx, `INSERT INTO check_tasks VALUES ($1, 0, 1, $2)`, id, status)
	require.NoError(t, err)
	return id
}

func assertCleanupChecks(t *testing.T, db *pgxpool.Pool, want []int64) {
	t.Helper()
	var got []int64
	require.NoError(t, db.QueryRow(t.Context(), `SELECT array_agg(id ORDER BY id) FROM checks`).Scan(&got))
	require.Equal(t, want, got)
}
