package domain

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCheck_LaunchDeadline(t *testing.T) {
	now := time.Unix(100, 0)
	check := Check{DeadlineAt: now.Add(10 * time.Second)}
	a := Advertiser{}
	expiry, ok := a.TryReserve(now)
	require.True(t, ok)
	require.Equal(t, check.DeadlineAt, check.LaunchDeadline(expiry))
	a.Quotas = []Quota{{Limit: 1, Remaining: 1, Period: time.Minute}, {Limit: 1, Remaining: 1, Period: 5 * time.Second}}
	expiry, ok = a.TryReserve(now)
	require.True(t, ok)
	require.Equal(t, now.Add(5*time.Second), check.LaunchDeadline(expiry))
	require.False(t, check.CanLaunch(check.DeadlineAt))
	require.True(t, a.Blocks(check.DeadlineAt))
}
