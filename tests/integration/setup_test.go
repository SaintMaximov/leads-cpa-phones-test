package integration

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

const migrationsDir = "../../migrations"

var testDSN string

func TestMain(m *testing.M) { os.Exit(runSuite(m)) }

func runSuite(m *testing.M) int {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	c, err := postgres.Run(ctx, "postgres:19.0-alpine", postgres.WithDatabase("phones"), postgres.WithUsername("tester"), postgres.WithPassword("test"), postgres.BasicWaitStrategies())
	defer func() {
		if err := testcontainers.TerminateContainer(c); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}()
	if err != nil {
		panic(err)
	}
	testDSN, err = c.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		panic(err)
	}
	pool, err := pgxpool.New(ctx, testDSN)
	if err != nil {
		panic(err)
	}
	defer pool.Close()
	db := stdlib.OpenDBFromPool(pool)
	defer func() { _ = db.Close() }()
	if err := goose.UpContext(ctx, db, migrationsDir); err != nil {
		panic(err)
	}
	return m.Run()
}

func TestMigrationRollback(t *testing.T) {
	ctx := t.Context()
	admin, err := pgxpool.New(ctx, testDSN)
	require.NoError(t, err)
	t.Cleanup(admin.Close)
	_, err = admin.Exec(ctx, `CREATE DATABASE migration_rollback TEMPLATE template0`)
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := admin.Exec(ctx, `DROP DATABASE migration_rollback`)
		require.NoError(t, err)
	})

	cfg := admin.Config().ConnConfig
	cfg.Database = "migration_rollback"
	db := stdlib.OpenDB(*cfg)
	defer func() { _ = db.Close() }()
	require.NoError(t, goose.UpToContext(ctx, db, migrationsDir, 2))

	var exists bool
	require.NoError(t, db.QueryRowContext(ctx, `SELECT to_regclass('check_tasks_reserved_idx') IS NOT NULL`).Scan(&exists))
	require.True(t, exists)
	require.NoError(t, goose.DownToContext(ctx, db, migrationsDir, 1))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT to_regclass('check_tasks_reserved_idx') IS NOT NULL`).Scan(&exists))
	require.False(t, exists)

	require.NoError(t, goose.DownToContext(ctx, db, migrationsDir, 0))
	version, err := goose.GetDBVersionContext(ctx, db)
	require.NoError(t, err)
	require.Zero(t, version)
	var tables int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM pg_tables
 WHERE schemaname = 'public' AND tablename <> 'goose_db_version'`).Scan(&tables))
	require.Zero(t, tables)
}

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.New(t.Context(), testDSN)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	_, err = pool.Exec(t.Context(), "TRUNCATE advertisers, checks CASCADE")
	require.NoError(t, err)
	return pool
}
