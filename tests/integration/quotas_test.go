package integration

import (
	"testing"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/postgres"
	"github.com/stretchr/testify/require"
)

func TestStoredQuotaWindows(t *testing.T) {
	db := testPool(t)
	ctx := t.Context()
	_, err := db.Exec(ctx, `INSERT INTO advertisers(id) VALUES(1),(2);
 INSERT INTO advertiser_quotas(advertiser_id, period_seconds, request_limit, remaining)
 VALUES(1,1,1,1),(1,60,10,10)`)
	require.NoError(t, err)
	store := postgres.New(db, 3*time.Second)
	empty, err := store.LoadQuotas(ctx, 2)
	require.NoError(t, err)
	require.Empty(t, empty)
	quotas, err := store.LoadQuotas(ctx, 1)
	require.NoError(t, err)
	a := domain.Advertiser{ID: 1, Quotas: quotas}
	now := time.Now().UTC().Truncate(time.Microsecond)
	_, ok := a.TryReserve(now)
	require.True(t, ok)
	require.NoError(t, store.SaveQuotas(ctx, a))
	saved, err := store.LoadQuotas(ctx, 1)
	require.NoError(t, err)
	require.Len(t, saved, 2)
	require.Equal(t, 0, saved[0].Remaining)
	require.True(t, saved[0].ExhaustedAt.Equal(now))
	require.True(t, saved[0].ResetsAt.Equal(now.Add(time.Second)))
	require.Equal(t, 9, saved[1].Remaining)
	require.True(t, saved[1].ExhaustedAt.IsZero())
	_, err = db.Exec(ctx, `UPDATE advertiser_quotas SET remaining=-1 WHERE advertiser_id=1`)
	require.NoError(t, err)
	_, err = store.LoadQuotas(ctx, 1)
	require.Error(t, err)
}
