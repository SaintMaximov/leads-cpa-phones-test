package processing

import (
	"context"
	"log/slog"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"
	"github.com/stretchr/testify/require"
)

func TestWorkerFiltersTasksExpiringBeforeLaunch(t *testing.T) {
	const (
		expired domain.Phone = "70000000001"
		shared  domain.Phone = "70000000002"
		other   domain.Phone = "70000000003"
		timeout              = 2 * time.Second
	)
	cases := []struct {
		name     string
		pause    time.Duration
		phones   []domain.Phone
		expiring []int
		calls    [][]domain.Phone
		statuses []domain.TaskStatus
	}{
		{
			name:     "some tasks expire during a pause longer than the call timeout",
			pause:    3 * time.Second,
			phones:   []domain.Phone{expired, shared, other, shared, shared},
			expiring: []int{0, 1},
			calls:    [][]domain.Phone{{other, shared}},
			statuses: []domain.TaskStatus{domain.TaskError, domain.TaskError, domain.TaskLimit, domain.TaskLimit, domain.TaskLimit},
		},
		{
			name:     "only a duplicate expires",
			pause:    time.Millisecond,
			phones:   []domain.Phone{shared, shared},
			expiring: []int{1},
			calls:    [][]domain.Phone{{shared}},
			statuses: []domain.TaskStatus{domain.TaskLimit, domain.TaskError},
		},
		{
			name:     "all tasks expire",
			pause:    time.Millisecond,
			phones:   []domain.Phone{expired},
			expiring: []int{0},
			statuses: []domain.TaskStatus{domain.TaskError},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				store := &launchTestStore{}
				now := time.Now().UTC()
				batch := domain.Batch{AdvertiserID: 10, Tasks: make([]domain.Task, len(tc.phones))}
				for i, phone := range tc.phones {
					remaining := tc.pause + time.Millisecond
					if slices.Contains(tc.expiring, i) {
						remaining = tc.pause
					}
					batch.Tasks[i] = domain.Task{
						CheckID: int64(i + 1), Phone: phone, LaunchDeadlineAt: now.Add(remaining), Status: domain.TaskReserved,
					}
				}

				ctx := &launchTestContext{Context: t.Context(), store: store, pause: tc.pause}
				var calls [][]domain.Phone
				client := launchTestClient(func(ctx context.Context, _ int64, phones []domain.Phone) (map[domain.Phone]domain.Membership, error) {
					calls = append(calls, slices.Clone(phones))
					deadline, ok := ctx.Deadline()
					require.True(t, ok)
					require.Equal(t, timeout, time.Until(deadline))
					return nil, domain.ErrRateLimited
				})
				worker := NewWorker(store, client, timeout, time.Second, 1, slog.New(slog.DiscardHandler))
				require.NoError(t, worker.Process(ctx, batch))
				require.Equal(t, tc.calls, calls)
				for i, status := range tc.statuses {
					require.Equal(t, status, store.saved.Tasks[i].Status, "task %d", i)
				}
			})
		})
	}
}

type launchTestStore struct {
	verified bool
	saved    domain.Batch
}

func (s *launchTestStore) VerifyReserved(_ context.Context, batch domain.Batch) ([]bool, error) {
	s.verified = true
	confirmed := make([]bool, len(batch.Tasks))
	for i := range confirmed {
		confirmed[i] = true
	}
	return confirmed, nil
}

func (s *launchTestStore) SaveResults(_ context.Context, batch domain.Batch) error {
	s.saved = batch
	return nil
}

type launchTestContext struct {
	context.Context
	store *launchTestStore
	pause time.Duration
}

func (c *launchTestContext) Deadline() (time.Time, bool) {
	if c.store.verified && c.pause > 0 {
		pause := c.pause
		c.pause = 0
		// Simulate a pause while constructing the call context after phones are prepared.
		time.Sleep(pause)
	}
	return c.Context.Deadline()
}

type launchTestClient func(context.Context, int64, []domain.Phone) (map[domain.Phone]domain.Membership, error)

func (f launchTestClient) Check(
	ctx context.Context,
	id int64,
	phones []domain.Phone,
) (map[domain.Phone]domain.Membership, error) {
	return f(ctx, id, phones)
}
