package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPoolMustLeaveRoomForDispatchAndMaintenance(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/example")
	t.Setenv("API_CONCURRENCY", "3")
	t.Setenv("WORKER_DB_CONCURRENCY", "2")
	t.Setenv("DB_MAX_CONNS", "6")
	_, err := Load()
	require.Error(t, err)
	t.Setenv("DB_MAX_CONNS", "7")
	_, err = Load()
	require.NoError(t, err)
}

func TestOneAdvertiserCannotReserveEveryWorker(t *testing.T) {
	t.Setenv("MAX_WORKERS", "2")
	t.Setenv("MAX_PER_ADVERTISER", "2")
	_, err := Load()
	require.Error(t, err)
	t.Setenv("MAX_PER_ADVERTISER", "1")
	_, err = Load()
	require.NoError(t, err)
}
