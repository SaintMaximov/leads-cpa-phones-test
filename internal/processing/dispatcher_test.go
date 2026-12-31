package processing

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"
	"github.com/stretchr/testify/require"
)

func TestDispatcherBacksOffAndRedactsReservationErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		var logs bytes.Buffer
		var calls int
		reserve := func(context.Context, int64, []int64) (*domain.Batch, ReservationInfo, error) {
			calls++
			if calls == 2 {
				stop()
				return nil, ReservationInfo{}, nil
			}
			return nil, ReservationInfo{Operation: "select_candidate"}, errors.New("private driver detail")
		}
		dispatcher := NewDispatcher(reserve, nil, 1, 1, slog.New(slog.NewJSONHandler(&logs, nil)))
		start := time.Now()
		dispatcher.Run(ctx, ctx)
		require.Positive(t, time.Since(start), "failed polls must not spin")

		var event map[string]any
		require.NoError(t, json.Unmarshal(logs.Bytes(), &event))
		require.Equal(t, "select_candidate", event["operation"])
		require.Equal(t, "database_error", event["reason"])
		require.NotContains(t, event, "advertiser_id")
		require.NotContains(t, logs.String(), "private driver detail")
	})
}

func TestSlowAdvertiserDoesNotStarveOthers(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	stop, drain := context.WithCancel(ctx)
	defer drain()
	started := make(chan int64, 3)
	release := make(chan struct{})
	var calls atomic.Int32
	reserve := func(_ context.Context, _ int64, excluded []int64) (*domain.Batch, ReservationInfo, error) {
		calls.Add(1)
		id := int64(1)
		if slices.Contains(excluded, id) {
			id = 2
		}
		return &domain.Batch{AdvertiserID: id}, ReservationInfo{}, nil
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
	reserve := func(ctx context.Context, _ int64, _ []int64) (*domain.Batch, ReservationInfo, error) {
		drain()
		if err := ctx.Err(); err != nil {
			return nil, ReservationInfo{}, err
		}
		return &domain.Batch{AdvertiserID: 1}, ReservationInfo{}, nil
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

func TestDispatcherWaitsForCanceledWorkerToReturn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		execute, cancel := context.WithCancel(t.Context())
		defer cancel()
		releaseWorker := make(chan struct{})
		release := sync.OnceFunc(func() { close(releaseWorker) })
		defer release()
		started := make(chan struct{})
		canceled := make(chan struct{})
		reserve := func(context.Context, int64, []int64) (*domain.Batch, ReservationInfo, error) {
			return &domain.Batch{AdvertiserID: 1}, ReservationInfo{}, nil
		}
		work := func(ctx context.Context, _ domain.Batch) error {
			close(started)
			<-ctx.Done()
			close(canceled)
			<-releaseWorker
			return nil
		}
		d := NewDispatcher(reserve, work, 1, 1, slog.New(slog.DiscardHandler))
		done := make(chan struct{})
		go func() { d.Run(t.Context(), execute); close(done) }()

		synctest.Wait()
		select {
		case <-started:
		default:
			t.Fatal("worker did not start")
		}

		cancel()
		synctest.Wait()
		select {
		case <-canceled:
		default:
			t.Fatal("worker did not receive cancellation")
		}
		select {
		case <-done:
			t.Fatal("dispatcher returned while its worker was still running")
		default:
		}

		release()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("dispatcher did not return after its worker finished")
		}
	})
}
