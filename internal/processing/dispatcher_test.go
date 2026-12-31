package processing

import (
	"context"
	"log/slog"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"
	"github.com/stretchr/testify/require"
)

func TestSlowAdvertiserDoesNotStarveOthers(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	stop, drain := context.WithCancel(ctx)
	defer drain()
	started := make(chan int64, 3)
	release := make(chan struct{})
	var calls atomic.Int32
	reserve := func(ctx context.Context, after int64, excluded []int64) (*domain.Batch, error) {
		calls.Add(1)
		id := int64(1)
		if slices.Contains(excluded, id) {
			id = 2
		}
		return &domain.Batch{AdvertiserID: id}, nil
	}
	work := func(ctx context.Context, b domain.Batch) error {
		started <- b.AdvertiserID
		select {
		case <-ctx.Done():
		case <-release:
		}
		return nil
	}
	d := NewDispatcher(reserve, work, 3, 2, slog.New(slog.DiscardHandler))
	done := make(chan struct{})
	go func() { d.Run(stop, ctx); close(done) }()
	var ids []int64
	for range 3 {
		select {
		case id := <-started:
			ids = append(ids, id)
		case <-ctx.Done():
			t.Fatal("blocked by slow advertiser")
		}
	}
	require.ElementsMatch(t, []int64{1, 1, 2}, ids)
	drain()
	close(release)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("dispatcher failed to drain")
	}
	require.EqualValues(t, 3, calls.Load())
}

func TestStopDuringReservation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	stop, drain := context.WithCancel(ctx)
	defer drain()
	var processed atomic.Int32
	reserve := func(ctx context.Context, _ int64, _ []int64) (*domain.Batch, error) {
		drain()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return &domain.Batch{AdvertiserID: 1}, nil
	}
	work := func(ctx context.Context, _ domain.Batch) error {
		if ctx.Err() == nil {
			processed.Add(1)
		}
		return nil
	}
	d := NewDispatcher(reserve, work, 1, 1, slog.New(slog.DiscardHandler))
	d.Run(stop, ctx)
	require.EqualValues(t, 1, processed.Load())
}
