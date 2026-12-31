package integration

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/postgres"
	"github.com/stretchr/testify/require"
)

func TestRollback(t *testing.T) {
	db := testPool(t)
	store := postgres.New(db, 3*time.Second)
	conflict := errors.New("abort")
	err := store.WithinTransaction(t.Context(), func(ctx context.Context) error {
		_, err := store.DB(ctx).Exec(ctx, "INSERT INTO advertisers (id) VALUES (10)")
		if err != nil {
			return err
		}
		return conflict
	})
	require.ErrorIs(t, err, conflict)
	var count int
	require.NoError(t, db.QueryRow(t.Context(), "SELECT count(*) FROM advertisers").Scan(&count))
	require.Zero(t, count)
}
