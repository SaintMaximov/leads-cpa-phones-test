package processing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"
)

type ResultStore interface {
	// VerifyReserved returns the current reservation status of each task in batch order and database time.
	VerifyReserved(ctx context.Context, batch domain.Batch) ([]bool, time.Time, error)
	SaveResults(ctx context.Context, batch domain.Batch) error
}

type AdvertiserClient interface {
	Check(ctx context.Context, advertiserID int64, phones []domain.Phone) (map[domain.Phone]domain.Membership, error)
}

type Worker struct {
	store     ResultStore
	client    AdvertiserClient
	timeout   time.Duration
	dbTimeout time.Duration
	dbSlots   chan struct{}
	logger    *slog.Logger
}

func NewWorker(store ResultStore, client AdvertiserClient, timeout, dbTimeout time.Duration, dbConcurrency int, logger *slog.Logger) *Worker {
	return &Worker{store: store, client: client, timeout: timeout, dbTimeout: dbTimeout, dbSlots: make(chan struct{}, dbConcurrency), logger: logger}
}

// Process executes a batch handed over after its reservation commits. It takes ownership of batch.Tasks.
func (w *Worker) Process(ctx context.Context, batch domain.Batch) error {
	if len(batch.Tasks) == 0 {
		return nil
	}
	dbNow, started, verifyErr := w.verify(ctx, &batch)
	if verifyErr != nil {
		batch.CompleteReserved(domain.TaskError)
		verifyErr = fmt.Errorf("verify reservations: %w", verifyErr)
	} else {
		w.check(ctx, &batch, dbNow, started)
	}
	saveErr := w.withDB(ctx, func(ctx context.Context) error {
		return w.store.SaveResults(ctx, batch)
	})
	if saveErr != nil {
		return errors.Join(verifyErr, fmt.Errorf("save results: %w", saveErr))
	}
	return verifyErr
}

func (w *Worker) verify(ctx context.Context, batch *domain.Batch) (time.Time, time.Time, error) {
	var reserved []bool
	var dbNow, started time.Time
	if err := w.withDB(ctx, func(ctx context.Context) error {
		started = time.Now()
		var err error
		reserved, dbNow, err = w.store.VerifyReserved(ctx, *batch)
		return err
	}); err != nil {
		return time.Time{}, time.Time{}, err
	}
	for i, confirmed := range reserved {
		if !confirmed {
			batch.Tasks[i].Status = domain.TaskError
		}
	}
	return dbNow, started, nil
}

func (w *Worker) check(ctx context.Context, batch *domain.Batch, dbNow, started time.Time) {
	var phones []domain.Phone
	var results map[domain.Phone]domain.Membership
	var err error
	// Anchor the launch decision to database time, conservatively including the
	// full verification round trip and all elapsed preparation time.
	now := dbNow.Add(time.Since(started))
	for {
		phones = batch.Prepare(now)
		if len(phones) == 0 {
			return
		}
		callCtx, cancel := context.WithTimeout(ctx, w.timeout)
		callErr := callCtx.Err()
		now = dbNow.Add(time.Since(started))
		if batch.HasExpiredReservation(now) {
			// At least one more task will be excluded before rebuilding the phone list.
			cancel()
			continue
		}
		defer cancel()
		if callErr != nil {
			batch.CompleteReserved(domain.TaskError)
			return
		}
		results, err = w.client.Check(callCtx, batch.AdvertiserID, phones)
		if callErr := callCtx.Err(); callErr != nil {
			err = callErr
		}
		cancel()
		break
	}
	if err != nil {
		status, reason := domain.TaskError, "advertiser call failed"
		switch {
		case errors.Is(err, domain.ErrRateLimited):
			status, reason = domain.TaskLimit, "advertiser rate limited the batch"
		case errors.Is(err, context.DeadlineExceeded):
			reason = "advertiser call timed out"
		}
		batch.CompleteReserved(status)
		if ctx.Err() == nil {
			w.logger.WarnContext(ctx, reason, "advertiser_id", batch.AdvertiserID)
		}
		return
	}
	batch.ApplyResults(results)
	if slices.ContainsFunc(phones, func(phone domain.Phone) bool {
		return results[phone].TaskStatus() == domain.TaskError
	}) {
		w.logger.WarnContext(ctx, "advertiser returned incomplete results", "advertiser_id", batch.AdvertiserID)
	}
}

func (w *Worker) withDB(ctx context.Context, operation func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, w.dbTimeout)
	defer cancel()
	select {
	case w.dbSlots <- struct{}{}:
		defer func() { <-w.dbSlots }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return operation(ctx)
}
