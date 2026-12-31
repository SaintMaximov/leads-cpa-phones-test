package domain

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestTask_Reserve(t *testing.T) {
	deadline := time.Unix(100, 0)
	for _, tc := range []struct {
		name      string
		expiresAt time.Time
		want      time.Time
	}{
		{"unlimited quota", time.Time{}, deadline},
		{"earlier quota expiry", deadline.Add(-time.Second), deadline.Add(-time.Second)},
		{"later quota expiry", deadline.Add(time.Second), deadline},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := Task{Status: TaskPending, LaunchDeadlineAt: deadline}
			task.Reserve(tc.expiresAt)
			require.Equal(t, TaskReserved, task.Status)
			require.Equal(t, tc.want, task.LaunchDeadlineAt)
		})
	}
}

func TestTask_CanLaunch(t *testing.T) {
	deadline := time.Unix(100, 0)
	task := Task{Status: TaskReserved, LaunchDeadlineAt: deadline}
	require.True(t, task.CanLaunch(deadline.Add(-time.Nanosecond)))
	require.False(t, task.CanLaunch(deadline))
}
