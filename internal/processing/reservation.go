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
	LockDispatchCandidate(ctx context.Context, after int64, excluded []int64) (domain.Advertiser, bool, error)
	LoadQuotas(ctx context.Context, id int64) ([]domain.Quota, time.Time, error)
	// PendingTasks supplies each task's check deadline in LaunchDeadlineAt.
	PendingTasks(ctx context.Context, advertiserID int64, limit int) ([]domain.Task, error)
	SaveQuotas(ctx context.Context, advertiser domain.Advertiser) error
	SaveReservations(ctx context.Context, batch domain.Batch) error
}

var errReservationExpired = errors.New("reservation expired before commit")

// ReserveBatch returns work only after the tasks and quota spend have committed.
func ReserveBatch(ctx context.Context, tx transaction.Manager, store DispatchStore, after int64, excluded []int64) (*domain.Batch, error) {
	var batch *domain.Batch
	err := tx.WithinTransaction(ctx, func(ctx context.Context) error {
		advertiser, found, err := store.LockDispatchCandidate(ctx, after, excluded)
		if err != nil {
			return fmt.Errorf("select dispatch candidate: %w", err)
		}
		if !found {
			return nil
		}

		// The server samples time at statement start. Measuring from before the
		// query gives a conservative elapsed time without relying on local wall time.
		started := time.Now()
		quotas, now, err := store.LoadQuotas(ctx, advertiser.ID)
		if err != nil {
			return fmt.Errorf("load dispatch quotas: %w", err)
		}
		advertiser.Quotas = quotas

		tasks, err := store.PendingTasks(ctx, advertiser.ID, advertiser.BatchSize())
		if err != nil {
			return fmt.Errorf("load dispatch tasks: %w", err)
		}
		latest := now.Add(time.Since(started))
		live := tasks[:0]
		for _, task := range tasks {
			if task.CanLaunch(latest) {
				live = append(live, task)
			}
		}
		if len(live) == 0 {
			return nil
		}
		expiresAt, ok := advertiser.TryReserve(now)
		if !ok || (!expiresAt.IsZero() && !latest.Before(expiresAt)) {
			return nil
		}

		var deadline time.Time
		for i := range live {
			task := &live[i]
			check := domain.Check{DeadlineAt: task.LaunchDeadlineAt}
			task.LaunchDeadlineAt = check.LaunchDeadline(expiresAt)
			task.Status = domain.TaskReserved
			if deadline.IsZero() || task.LaunchDeadlineAt.Before(deadline) {
				deadline = task.LaunchDeadlineAt
			}
		}
		reserved := domain.Batch{AdvertiserID: advertiser.ID, Tasks: live}
		if err := store.SaveQuotas(ctx, advertiser); err != nil {
			return fmt.Errorf("save dispatch quotas: %w", err)
		}
		if err := store.SaveReservations(ctx, reserved); err != nil {
			return fmt.Errorf("save reservations: %w", err)
		}
		if time.Since(started) >= deadline.Sub(now) {
			return errReservationExpired
		}
		batch = &reserved
		return nil
	})
	if errors.Is(err, errReservationExpired) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return batch, nil
}
