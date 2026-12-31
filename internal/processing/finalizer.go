package processing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/transaction"
)

const finalizationPortion = 1000

type FinalizationStore interface {
	FindQuotaFinalizationAdvertisers(ctx context.Context) ([]int64, error)
	FindDeadlineFinalizationAdvertisers(ctx context.Context) ([]int64, error)
	LockFinalizationAdvertiser(ctx context.Context, id int64) (bool, error)
	LoadQuotas(ctx context.Context, id int64) ([]domain.Quota, time.Time, error)
	LockPendingFinalizationTasks(ctx context.Context, id int64, now, through time.Time, limit int) ([]domain.Task, error)
	UpdatePendingFinalizationTasks(ctx context.Context, id int64, tasks []domain.Task) (int64, error)
	FinalizeExpiredReservations(ctx context.Context, delay time.Duration, limit int) (int64, error)
}

type Finalizer struct {
	store         FinalizationStore
	tx            transaction.Manager
	recoveryDelay time.Duration
	log           *slog.Logger
}

func NewFinalizer(store FinalizationStore, tx transaction.Manager, recoveryDelay time.Duration, logger *slog.Logger) *Finalizer {
	return &Finalizer{store: store, tx: tx, recoveryDelay: recoveryDelay, log: logger}
}

// RunOnce gives each candidate and expired reservations a separate bounded transaction.
// A full, productive portion signals possible remaining work; callers pause on errors.
func (f *Finalizer) RunOnce(ctx context.Context) (more bool, err error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	quota, quotaErr := f.store.FindQuotaFinalizationAdvertisers(ctx)
	var failures error
	if quotaErr != nil {
		failures = f.reportFailure(ctx, quotaErr, "find quota finalization candidates")
		quota = nil
	}
	if err := ctx.Err(); err != nil {
		return false, errors.Join(failures, err)
	}
	due, dueErr := f.store.FindDeadlineFinalizationAdvertisers(ctx)
	if dueErr != nil {
		failures = errors.Join(failures, f.reportFailure(ctx, dueErr, "find deadline finalization candidates"))
		due = nil
	}

	seen := make(map[int64]struct{}, len(quota)+len(due))
	for _, candidates := range [][]int64{quota, due} {
		for _, id := range candidates {
			if err := ctx.Err(); err != nil {
				return more, errors.Join(failures, err)
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			full, err := f.finalizePending(ctx, id)
			if err != nil {
				failures = errors.Join(failures, f.reportFailure(ctx, err, "finalize pending tasks", "advertiser_id", id))
			}
			more = more || full
		}
	}

	if err := ctx.Err(); err != nil {
		return more, errors.Join(failures, err)
	}
	var recovered int64
	if err := f.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		var err error
		recovered, err = f.store.FinalizeExpiredReservations(ctx, f.recoveryDelay, finalizationPortion)
		return err
	}); err != nil {
		return more, errors.Join(failures, f.reportFailure(ctx, err, "finalize expired reservations"))
	}
	return more || recovered == finalizationPortion, failures
}

func (f *Finalizer) finalizePending(ctx context.Context, id int64) (bool, error) {
	var full bool
	err := f.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		locked, err := f.store.LockFinalizationAdvertiser(ctx, id)
		if err != nil || !locked {
			return err
		}
		quotas, now, err := f.store.LoadQuotas(ctx, id)
		if err != nil {
			return err
		}
		through := now
		for _, q := range quotas {
			if q.Remaining == 0 && q.ResetsAt.After(through) {
				through = q.ResetsAt
			}
		}
		tasks, err := f.store.LockPendingFinalizationTasks(ctx, id, now, through, finalizationPortion)
		if err != nil {
			return err
		}
		a := domain.Advertiser{ID: id, Quotas: quotas}
		finished := tasks[:0]
		for _, task := range tasks {
			task.Status = a.PendingFinalizationStatus(task.LaunchDeadlineAt, now)
			if task.Status.IsFinal() {
				finished = append(finished, task)
			}
		}
		if len(finished) == 0 {
			return nil
		}
		changed, err := f.store.UpdatePendingFinalizationTasks(ctx, id, finished)
		full = len(tasks) == finalizationPortion && changed > 0
		return err
	})
	return err == nil && full, err
}

func (f *Finalizer) reportFailure(ctx context.Context, err error, operation string, attrs ...any) error {
	if ctx.Err() == nil {
		f.log.ErrorContext(ctx, operation+" failed", attrs...)
	}
	return fmt.Errorf("%s: %w", operation, err)
}
