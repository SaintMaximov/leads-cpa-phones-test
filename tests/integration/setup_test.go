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
	dir := "../../migrations"
	for _, step := range []func() error{
		func() error { return goose.UpContext(ctx, db, dir) },
		func() error { return goose.DownContext(ctx, db, dir) },
		func() error { return goose.UpContext(ctx, db, dir) },
	} {
		if err := step(); err != nil {
			panic(err)
		}
	}
	return m.Run()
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
