package processing

import (
	"context"
	"fmt"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/transaction"
)

const cleanupPortion = 10

type CleanupStore interface {
	LockExpiredChecks(ctx context.Context, retention time.Duration, limit int) ([]int64, error)
	DeleteExpiredChecks(ctx context.Context, ids []int64) (int64, error)
}

type Cleanup struct {
	store     CleanupStore
	tx        transaction.Manager
	retention time.Duration
}

func NewCleanup(store CleanupStore, tx transaction.Manager, retention time.Duration) *Cleanup {
	return &Cleanup{store: store, tx: tx, retention: retention}
}

// RunOnce removes at most one portion of completed checks and reports whether it was full.
func (c *Cleanup) RunOnce(ctx context.Context) (more bool, err error) {
	var deleted int64
	err = c.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		ids, err := c.store.LockExpiredChecks(ctx, c.retention, cleanupPortion)
		if err != nil {
			return fmt.Errorf("select expired checks: %w", err)
		}
		if len(ids) == 0 {
			return nil
		}
		deleted, err = c.store.DeleteExpiredChecks(ctx, ids)
		if err != nil {
			return fmt.Errorf("delete expired checks: %w", err)
		}
		return nil
	})
	return err == nil && deleted == cleanupPortion, err
}
