package domain

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPendingFinalizationDecision(t *testing.T) {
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
