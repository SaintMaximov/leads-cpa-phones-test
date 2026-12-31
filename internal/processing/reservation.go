package processing

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/transaction"
)

// DispatchStore contains the operations performed in one reservation transaction.
type DispatchStore interface {
	LockDispatchCandidate(
		ctx context.Context,
		after int64,
		excluded []int64,
	) (domain.Advertiser, bool, error)
	LoadQuotas(ctx context.Context, id int64) ([]domain.Quota, error)
	// PendingTasks supplies each task's check deadline in LaunchDeadlineAt.
	PendingTasks(ctx context.Context, advertiserID int64, limit int) ([]domain.Task, error)
	SaveQuotas(ctx context.Context, advertiser domain.Advertiser) error
	SaveReservations(ctx context.Context, batch domain.Batch) error
}

var errReservationExpired = errors.New("reservation expired before commit")

// ReserveBatch returns work only after the tasks and quota spend have committed.
func ReserveBatch(
	ctx context.Context,
	tx transaction.Manager,
	store DispatchStore,
	after int64,
	excluded []int64,
) (*domain.Batch, error) {
	var batch *domain.Batch
	err := tx.WithinTransaction(ctx, func(ctx context.Context) error {
		var err error
		batch, err = reserveInTransaction(ctx, store, after, excluded)
		return err
	})
	if errors.Is(err, errReservationExpired) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return batch, nil
}

func reserveInTransaction(
	ctx context.Context,
	store DispatchStore,
	after int64,
	excluded []int64,
) (*domain.Batch, error) {
	advertiser, found, err := store.LockDispatchCandidate(ctx, after, excluded)
	if err != nil {
		return nil, fmt.Errorf("select dispatch candidate: %w", err)
	}
	if !found {
		return nil, nil
	}

	// Include time spent loading quotas in the reservation window.
	reservedAt := time.Now().UTC().Truncate(time.Microsecond)
	quotas, err := store.LoadQuotas(ctx, advertiser.ID)
	if err != nil {
		return nil, fmt.Errorf("load dispatch quotas: %w", err)
	}
	advertiser.Quotas = quotas

	tasks, err := store.PendingTasks(ctx, advertiser.ID, advertiser.BatchSize())
	if err != nil {
		return nil, fmt.Errorf("load dispatch tasks: %w", err)
	}
	now := time.Now().UTC()
	tasks = launchableTasks(tasks, now)
	if len(tasks) == 0 {
		return nil, nil
	}
	expiresAt, ok := advertiser.TryReserve(reservedAt)
	if !ok {
		return nil, nil
	}
	if !expiresAt.IsZero() && !now.Before(expiresAt) {
		return nil, nil
	}

	earliestDeadline := markTasksReserved(tasks, expiresAt)
	reserved := domain.Batch{AdvertiserID: advertiser.ID, Tasks: tasks}
	if err := store.SaveQuotas(ctx, advertiser); err != nil {
		return nil, fmt.Errorf("save dispatch quotas: %w", err)
	}
	if err := store.SaveReservations(ctx, reserved); err != nil {
		return nil, fmt.Errorf("save reservations: %w", err)
	}
	// If any task expired while saving, roll back the whole batch and quota spend.
	if !time.Now().UTC().Before(earliestDeadline) {
		return nil, errReservationExpired
	}
	return &reserved, nil
}

func launchableTasks(tasks []domain.Task, now time.Time) []domain.Task {
	live := tasks[:0]
	for _, task := range tasks {
		if task.CanLaunch(now) {
			live = append(live, task)
		}
	}
	return live
}

func markTasksReserved(tasks []domain.Task, expiresAt time.Time) time.Time {
	earliestDeadline := tasks[0].LaunchDeadlineAt
	for i := range tasks {
		task := &tasks[i]
		check := domain.Check{DeadlineAt: task.LaunchDeadlineAt}
		task.LaunchDeadlineAt = check.LaunchDeadline(expiresAt)
		task.Status = domain.TaskReserved
		if task.LaunchDeadlineAt.Before(earliestDeadline) {
			earliestDeadline = task.LaunchDeadlineAt
		}
	}
	return earliestDeadline
}
