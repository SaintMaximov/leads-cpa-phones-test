package processing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"
)

type ResultStore interface {
	// VerifyReserved reports whether each task is still reserved, in batch order.
	VerifyReserved(ctx context.Context, batch domain.Batch) ([]bool, error)
	SaveResults(ctx context.Context, batch domain.Batch) error
}

type AdvertiserClient interface {
	Check(
		ctx context.Context,
		advertiserID int64,
		phones []domain.Phone,
	) (map[domain.Phone]domain.Membership, error)
}

type Worker struct {
	store     ResultStore
	client    AdvertiserClient
	timeout   time.Duration
	dbTimeout time.Duration
	dbSlots   chan struct{}
	logger    *slog.Logger
}

func NewWorker(
	store ResultStore,
	client AdvertiserClient,
	timeout, dbTimeout time.Duration,
	dbConcurrency int,
	logger *slog.Logger,
) *Worker {
	return &Worker{store: store, client: client, timeout: timeout, dbTimeout: dbTimeout, dbSlots: make(chan struct{}, dbConcurrency), logger: logger}
}

// Process executes a batch handed over after its reservation commits. It takes ownership of batch.Tasks.
func (w *Worker) Process(ctx context.Context, batch domain.Batch) error {
	if len(batch.Tasks) == 0 {
		return nil
	}
	verifyErr := w.verify(ctx, &batch)
	if verifyErr != nil {
		batch.CompleteReserved(domain.TaskError)
		verifyErr = fmt.Errorf("verify reservations: %w", verifyErr)
	} else {
		w.check(ctx, &batch)
	}
	saveErr := w.withDB(ctx, func(ctx context.Context) error {
		return w.store.SaveResults(ctx, batch)
	})
	if saveErr != nil {
		return errors.Join(verifyErr, fmt.Errorf("save results: %w", saveErr))
	}
	return verifyErr
}

func (w *Worker) verify(ctx context.Context, batch *domain.Batch) error {
	var reserved []bool
	if err := w.withDB(ctx, func(ctx context.Context) error {
		var err error
		reserved, err = w.store.VerifyReserved(ctx, *batch)
		return err
	}); err != nil {
		return err
	}
	for i, confirmed := range reserved {
		if !confirmed {
			batch.Tasks[i].Status = domain.TaskError
		}
	}
	return nil
}

func (w *Worker) check(ctx context.Context, batch *domain.Batch) {
	for {
		phones := batch.Prepare(time.Now().UTC())
		if len(phones) == 0 {
			return
		}
		callCtx, cancel := context.WithTimeout(ctx, w.timeout)
		if batch.HasExpiredReservation(time.Now().UTC()) {
			cancel()
			continue
		}
		defer cancel()
		if callCtx.Err() != nil {
			batch.CompleteReserved(domain.TaskError)
			return
		}

		results, err := w.client.Check(callCtx, batch.AdvertiserID, phones)
		if callErr := callCtx.Err(); callErr != nil {
			err = callErr
		}
		w.finishCheck(ctx, batch, results, err)
		return
	}
}

func (w *Worker) finishCheck(
	ctx context.Context,
	batch *domain.Batch,
	results map[domain.Phone]domain.Membership,
	err error,
) {
	if err == nil {
		if batch.ApplyResults(results) {
			w.logger.WarnContext(ctx, "advertiser returned incomplete results", "advertiser_id", batch.AdvertiserID)
		}
		return
	}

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
