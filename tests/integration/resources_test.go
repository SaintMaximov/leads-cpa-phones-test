package integration

import (
	"context"
	"testing"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/postgres"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/processing"
	"github.com/stretchr/testify/require"
)

func TestLostSessionCannotHoldAdvertiserIndefinitely(t *testing.T) {
	_, handler := checkFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	submitCheck(t, handler, checkRequest)
	owner, err := postgres.Open(ctx, testDSN, 1, 500*time.Millisecond)
	require.NoError(t, err)
	defer owner.Close()
	tx, err := owner.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, "SELECT id FROM advertisers WHERE id=10 FOR NO KEY UPDATE")
	require.NoError(t, err)
	survivor, err := postgres.Open(ctx, testDSN, 2, 3*time.Second)
	require.NoError(t, err)
	defer survivor.Close()
	// Waiting on the same row proves the server released it without a client rollback.
	_, err = survivor.Exec(ctx, "SELECT id FROM advertisers WHERE id=10 FOR NO KEY UPDATE")
	require.NoError(t, err)
	store := postgres.New(survivor, 3*time.Second)
	batch, _, err := processing.ReserveBatch(ctx, store, store, 0, nil)
	require.NoError(t, err)
	require.NotNil(t, batch)
	require.Len(t, batch.Tasks, 2)
}

func TestWaitingForConnectionHonorsCallerDeadline(t *testing.T) {
	db, err := postgres.Open(t.Context(), testDSN, 1, time.Second)
	require.NoError(t, err)
	defer db.Close()
	held, err := db.Acquire(t.Context())
	require.NoError(t, err)
	defer held.Release()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	store := postgres.New(db, time.Second)
	err = store.WithinTransaction(ctx, func(context.Context) error { return nil })
	require.ErrorIs(t, err, context.DeadlineExceeded)
	held.Release()
	require.NoError(t, db.Ping(t.Context()))
}
