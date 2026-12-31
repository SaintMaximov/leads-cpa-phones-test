package domain

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestParsePhone(t *testing.T) {
	p, err := ParsePhone("70000000001")
	require.NoError(t, err)
	require.Equal(t, Phone("70000000001"), p)
	for _, raw := range []string{"", "7000000000", "700000000001", "80000000001", "7000000000 ", "7７0000000"} {
		_, err := ParsePhone(raw)
		require.ErrorIs(t, err, ErrInvalidPhone, "input %q", raw)
	}
}

func TestQuotaWindow(t *testing.T) {
	start := time.Unix(100, 900000000)
	a := Advertiser{Quotas: []Quota{{Limit: 2, Remaining: 2, Period: time.Second}}}
	end, ok := a.TryReserve(start)
	require.True(t, ok)
	require.Equal(t, start.Add(time.Second), end)
	last := start.Add(time.Millisecond)
	_, ok = a.TryReserve(last)
	require.True(t, ok)
	require.False(t, a.Blocks(last))
	require.True(t, a.Blocks(end))
	require.False(t, a.Blocks(end.Add(time.Nanosecond)))
	_, ok = a.TryReserve(end.Add(-time.Nanosecond))
	require.False(t, ok)
	_, ok = a.TryReserve(end)
	require.True(t, ok)
	require.False(t, a.Blocks(end))
	require.Equal(t, 1, a.Quotas[0].Remaining)
}

func TestReserveAllOrNothing(t *testing.T) {
	now := time.Unix(100, 0)
	first := Quota{Limit: 2, Remaining: 2, Period: time.Second}
	a := Advertiser{Quotas: []Quota{first, {Limit: 1, Period: time.Hour, ResetsAt: now.Add(time.Hour), ExhaustedAt: now}}}
	_, ok := a.TryReserve(now)
	require.False(t, ok)
	require.Equal(t, first, a.Quotas[0])
}

func TestLaunchDeadline(t *testing.T) {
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

func TestBatchSize(t *testing.T) {
	for limit, want := range map[int]int{0: 10000, 1: 1, 1000: 1000, 20000: 10000} {
		require.Equal(t, want, Advertiser{MaxBatchSize: limit}.BatchSize())
	}
}
