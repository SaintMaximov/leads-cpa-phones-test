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

// ReservationInfo identifies the failed operation without exposing the underlying error.
type ReservationInfo struct {
	Operation    string
	AdvertiserID int64
	Selected     bool
}

// ReserveBatch returns work only after the tasks and quota spend have committed.
func ReserveBatch(
	ctx context.Context,
	tx transaction.Manager,
	store DispatchStore,
	after int64,
	excluded []int64,
) (*domain.Batch, ReservationInfo, error) {
	var batch *domain.Batch
	info := ReservationInfo{Operation: "begin"}
	err := tx.WithinTransaction(ctx, func(ctx context.Context) error {
		info.Operation = "select_candidate"
		advertiser, found, err := store.LockDispatchCandidate(ctx, after, excluded)
		if err != nil {
			return err
		}
		if found {
			info.AdvertiserID, info.Selected = advertiser.ID, true
			batch, err = reserveForAdvertiser(ctx, store, advertiser, &info)
			if err != nil {
				return err
			}
		}
		info.Operation = "commit"
		return nil
	})
	if errors.Is(err, errReservationExpired) {
		return nil, ReservationInfo{}, nil
	}
	if err != nil {
		return nil, info, fmt.Errorf("%s: %w", info.Operation, err)
	}
	return batch, ReservationInfo{}, nil
}

func reserveForAdvertiser(
	ctx context.Context,
	store DispatchStore,
	advertiser domain.Advertiser,
	info *ReservationInfo,
) (*domain.Batch, error) {
	// Include time spent loading quotas in the reservation window.
	reservedAt := time.Now().UTC().Truncate(time.Microsecond)
	quotas, err := store.LoadQuotas(ctx, advertiser.ID)
	if err != nil {
		info.Operation = "load_quotas"
		return nil, err
	}
	advertiser.Quotas = quotas

	tasks, err := store.PendingTasks(ctx, advertiser.ID, advertiser.BatchSize())
	if err != nil {
		info.Operation = "load_tasks"
		return nil, err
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
		info.Operation = "save_quotas"
		return nil, err
	}
	if err := store.SaveReservations(ctx, reserved); err != nil {
		info.Operation = "save_reservations"
		return nil, err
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
		task.Reserve(expiresAt)
		if task.LaunchDeadlineAt.Before(earliestDeadline) {
			earliestDeadline = task.LaunchDeadlineAt
		}
	}
	return earliestDeadline
}
