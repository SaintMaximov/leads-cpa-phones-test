package domain

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestAdvertiser_TryReserve_Unlimited(t *testing.T) {
	a := Advertiser{}
	expiry, ok := a.TryReserve(time.Unix(100, 0))
	require.True(t, ok)
	require.True(t, expiry.IsZero())
}

func TestAdvertiser_TryReserve_EarliestWindow(t *testing.T) {
	now := time.Unix(100, 0)
	a := Advertiser{Quotas: []Quota{
		{Limit: 1, Remaining: 1, Period: time.Minute},
		{Limit: 1, Remaining: 1, Period: 5 * time.Second},
	}}
	expiry, ok := a.TryReserve(now)
	require.True(t, ok)
	require.Equal(t, now.Add(5*time.Second), expiry)
	require.True(t, a.Blocks(now.Add(10*time.Second)))
}

func TestAdvertiser_TryReserve_Window(t *testing.T) {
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

func TestAdvertiser_TryReserve_AllOrNothing(t *testing.T) {
	now := time.Unix(100, 0)
	first := Quota{Limit: 2, Remaining: 2, Period: time.Second}
	a := Advertiser{Quotas: []Quota{first, {Limit: 1, Period: time.Hour, ResetsAt: now.Add(time.Hour), ExhaustedAt: now}}}
	_, ok := a.TryReserve(now)
	require.False(t, ok)
	require.Equal(t, first, a.Quotas[0])
}

func TestAdvertiser_BatchSize(t *testing.T) {
	for limit, want := range map[int]int{0: 10000, 1: 1, 1000: 1000, 20000: 10000} {
		require.Equal(t, want, Advertiser{MaxBatchSize: limit}.BatchSize())
	}
}

func TestAdvertiser_PendingFinalizationStatus(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	end := now.Add(time.Minute)
	exhausted := Advertiser{Quotas: []Quota{{ExhaustedAt: now, ResetsAt: end}}}
	for _, tc := range []struct {
		name          string
		advertiser    Advertiser
		now, deadline time.Time
		want          TaskStatus
	}{
		{"free quota at deadline", Advertiser{}, now, now, TaskError},
		{"unchanged blocking window at its end", exhausted, now, end, TaskLimit},
		{"recorded window after its end", exhausted, end.Add(time.Second), end, TaskLimit},
		{"exhaustion exactly at deadline", exhausted, now, now, TaskError},
		{"replaced window has no history", Advertiser{Quotas: []Quota{{Remaining: 1, ResetsAt: end.Add(time.Minute)}}}, end, end, TaskError},
		{"future deadline beyond blocking window", exhausted, now, end.Add(time.Second), TaskPending},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, tc.advertiser.PendingFinalizationStatus(tc.deadline, tc.now))
		})
	}
}
