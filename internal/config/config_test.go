package config

import (
	"github.com/stretchr/testify/require"
	"testing"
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
