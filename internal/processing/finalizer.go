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
	LoadQuotas(ctx context.Context, id int64) ([]domain.Quota, error)
	LockPendingFinalizationTasks(
		ctx context.Context,
		id int64,
		through time.Time,
		limit int,
	) ([]domain.Task, error)
	UpdatePendingFinalizationTasks(ctx context.Context, id int64, tasks []domain.Task) (int64, error)
	FinalizeExpiredReservations(ctx context.Context, delay time.Duration, limit int) (int64, error)
}

type Finalizer struct {
	store         FinalizationStore
	tx            transaction.Manager
	recoveryDelay time.Duration
	log           *slog.Logger
}

func NewFinalizer(
	store FinalizationStore,
	tx transaction.Manager,
	recoveryDelay time.Duration,
	logger *slog.Logger,
) *Finalizer {
	return &Finalizer{store: store, tx: tx, recoveryDelay: recoveryDelay, log: logger}
}

// RunOnce stops between operations, never in the middle of an admitted transaction.
func (f *Finalizer) RunOnce(admission, execute context.Context) (bool, error) {
	if err := finalizationAdmissionErr(admission, execute); err != nil {
		return false, err
	}
	quota, quotaErr := f.store.FindQuotaFinalizationAdvertisers(execute)
	var failures error
	if quotaErr != nil {
		failures = f.reportFailure(execute, quotaErr, "find_quota_candidates")
		quota = nil
	}

	if err := finalizationAdmissionErr(admission, execute); err != nil {
		return false, errors.Join(failures, err)
	}
	due, dueErr := f.store.FindDeadlineFinalizationAdvertisers(execute)
	if dueErr != nil {
		failures = errors.Join(failures, f.reportFailure(execute, dueErr, "find_deadline_candidates"))
		due = nil
	}

	more, err := f.finalizeCandidates(admission, execute, quota, due)
	failures = errors.Join(failures, err)
	if err := finalizationAdmissionErr(admission, execute); err != nil {
		return more, errors.Join(failures, err)
	}
	full, err := f.recoverExpired(execute)
	return more || full, errors.Join(failures, err)
}

func finalizationAdmissionErr(admission, execute context.Context) error {
	if err := admission.Err(); err != nil {
		return err
	}
	return execute.Err()
}

func (f *Finalizer) finalizeCandidates(
	admission, execute context.Context,
	quota, due []int64,
) (bool, error) {
	var failures error
	var more bool
	seen := make(map[int64]bool, len(quota)+len(due))
	for _, id := range append(quota, due...) {
		if seen[id] {
			continue
		}
		seen[id] = true
		if finalizationAdmissionErr(admission, execute) != nil {
			break
		}
		full, err := f.finalizePending(execute, id)
		if err != nil {
			failures = errors.Join(failures, f.reportFailure(execute, err, "finalize_pending", "advertiser_id", id))
		}
		more = more || full
	}
	return more, failures
}

func (f *Finalizer) recoverExpired(ctx context.Context) (bool, error) {
	var recovered int64
	err := f.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		var err error
		recovered, err = f.store.FinalizeExpiredReservations(ctx, f.recoveryDelay, finalizationPortion)
		return err
	})
	if err != nil {
		return false, f.reportFailure(ctx, err, "recover_expired")
	}
	return recovered == finalizationPortion, nil
}

func (f *Finalizer) finalizePending(ctx context.Context, id int64) (bool, error) {
	var full bool
	err := f.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		var err error
		full, err = f.finalizePendingInTransaction(ctx, id)
		return err
	})
	return err == nil && full, err
}

func (f *Finalizer) finalizePendingInTransaction(ctx context.Context, id int64) (bool, error) {
	locked, err := f.store.LockFinalizationAdvertiser(ctx, id)
	if err != nil {
		return false, err
	}
	if !locked {
		return false, nil
	}
	quotas, err := f.store.LoadQuotas(ctx, id)
	if err != nil {
		return false, err
	}
	now := time.Now().UTC()
	through := now
	for _, q := range quotas {
		if q.Remaining == 0 && q.ResetsAt.After(through) {
			through = q.ResetsAt
		}
	}
	tasks, err := f.store.LockPendingFinalizationTasks(ctx, id, through, finalizationPortion)
	if err != nil {
		return false, err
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
		return false, nil
	}
	changed, err := f.store.UpdatePendingFinalizationTasks(ctx, id, finished)
	return len(tasks) == finalizationPortion && changed > 0, err
}

func (f *Finalizer) reportFailure(
	ctx context.Context,
	err error,
	operation string,
	attrs ...any,
) error {
	if ctx.Err() == nil {
		attrs = append(attrs, "operation", operation, "reason", failureReason(err))
		f.log.ErrorContext(ctx, "finalization failed", attrs...)
	}
	return fmt.Errorf("%s: %w", operation, err)
}
