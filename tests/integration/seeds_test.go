package integration

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestAdvertiserSeedsPreserveExistingData(t *testing.T) {
	db := testPool(t)
	ctx := t.Context()
	seed, err := os.ReadFile("../../seeds/advertisers.sql")
	require.NoError(t, err)

	_, err = db.Exec(ctx, string(seed))
	require.NoError(t, err)

	resetsAt := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	exhaustedAt := resetsAt.Add(-time.Hour)
	updated, err := db.Exec(ctx, `
		UPDATE advertiser_quotas
		SET remaining = 0, resets_at = $1, exhausted_at = $2
		WHERE advertiser_id = 9 AND period_seconds = 86400`, resetsAt, exhaustedAt)
	require.NoError(t, err)
	require.EqualValues(t, 1, updated.RowsAffected())

	updated, err = db.Exec(ctx, `UPDATE advertisers SET max_batch_size = 25 WHERE id = 1`)
	require.NoError(t, err)
	require.EqualValues(t, 1, updated.RowsAffected())
	updated, err = db.Exec(ctx, `UPDATE offers SET advertiser_id = 2 WHERE id = 101`)
	require.NoError(t, err)
	require.EqualValues(t, 1, updated.RowsAffected())
	deleted, err := db.Exec(ctx, `DELETE FROM offers WHERE id = 102`)
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted.RowsAffected())

	_, err = db.Exec(ctx, string(seed))
	require.NoError(t, err)

	var remaining int
	var actualResetsAt, actualExhaustedAt time.Time
	err = db.QueryRow(ctx, `
		SELECT remaining, resets_at, exhausted_at
		FROM advertiser_quotas
		WHERE advertiser_id = 9 AND period_seconds = 86400`).Scan(&remaining, &actualResetsAt, &actualExhaustedAt)
	require.NoError(t, err)
	require.Zero(t, remaining)
	require.True(t, resetsAt.Equal(actualResetsAt), "reset time changed to %s", actualResetsAt)
	require.True(t, exhaustedAt.Equal(actualExhaustedAt), "exhaustion time changed to %s", actualExhaustedAt)

	var maxBatchSize int
	err = db.QueryRow(ctx, `SELECT max_batch_size FROM advertisers WHERE id = 1`).Scan(&maxBatchSize)
	require.NoError(t, err)
	require.Equal(t, 25, maxBatchSize)

	var advertiserID int64
	err = db.QueryRow(ctx, `SELECT advertiser_id FROM offers WHERE id = 101`).Scan(&advertiserID)
	require.NoError(t, err)
	require.EqualValues(t, 2, advertiserID)
	err = db.QueryRow(ctx, `SELECT advertiser_id FROM offers WHERE id = 102`).Scan(&advertiserID)
	require.NoError(t, err)
	require.EqualValues(t, 1, advertiserID)

	var advertisers, offers int
	err = db.QueryRow(ctx, `SELECT (SELECT count(*) FROM advertisers), (SELECT count(*) FROM offers)`).Scan(&advertisers, &offers)
	require.NoError(t, err)
	require.Equal(t, 30, advertisers)
	require.Equal(t, 60, offers)
}
