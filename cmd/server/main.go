package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/advertiser"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/api"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/checks"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/config"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/postgres"
	"github.com/SaintMaximov/leads-cpa-phones-test/internal/processing"
)

func main() {
	cfg, err := config.Load()
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	if err != nil {
		logger.Error(err.Error())
		os.Exit(1)
	}
	stop, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(stop, cfg, logger); err != nil {
		logger.Error(err.Error())
		os.Exit(1)
	}
}

func run(stop context.Context, cfg config.Config, log *slog.Logger) error {
	client, err := advertiser.Load(cfg.MockFile)
	if err != nil {
		return errors.New("cannot load advertiser rules; check ADVERTISER_MOCK_CONFIG")
	}
	ctx, cancel := context.WithTimeout(stop, config.DBTimeout)
	pool, err := postgres.Open(ctx, cfg.DatabaseURL, cfg.PoolSize, config.DBTimeout)
	cancel()
	if err != nil {
		return errors.New("cannot connect to PostgreSQL")
	}
	listener, err := net.Listen("tcp", cfg.Address)
	if err != nil {
		pool.Close()
		return errors.New("cannot listen on HTTP_ADDR")
	}
	store := postgres.New(pool, config.DBTimeout)
	handler := api.Limit(api.New(checks.New(store, store, cfg.QuotaWait), log), cfg.APIConcurrency, log)
	worker := processing.NewWorker(store, client, cfg.AdvertiserTimeout, config.DBTimeout, cfg.WorkerDBConcurrency, log.With("component", "worker"))
	reserve := func(ctx context.Context, after int64, excluded []int64) (*domain.Batch, processing.ReservationInfo, error) {
		return processing.ReserveBatch(ctx, store, store, after, excluded)
	}
	dispatcher := processing.NewDispatcher(reserve, worker.Process, cfg.Workers, cfg.PerAdvertiser, log.With("component", "dispatcher"))
	background := func(admission, execute context.Context) {
		finalizer := processing.NewFinalizer(store, store, cfg.AdvertiserTimeout+config.DBTimeout+cfg.Grace, log.With("component", "finalizer"))
		cleanup := processing.NewCleanup(store, store, cfg.Retention)
		var wg sync.WaitGroup
		wg.Go(func() { dispatcher.Run(admission, execute) })
		wg.Go(func() { maintain(admission, execute, finalizer, cleanup, log) })
		wg.Wait()
	}
	log.Info("accepting checks", "address", listener.Addr().String())
	err = serve(stop, listener, handler, cfg.ShutdownTimeout, background, pool.Close)
	if err != nil {
		return errors.New("HTTP server failed or shutdown deadline exceeded")
	}
	log.Info("shutdown completed")
	return nil
}

func maintain(
	admission, execute context.Context,
	f *processing.Finalizer,
	c *processing.Cleanup,
	log *slog.Logger,
) {
	var nextCleanup time.Time
	for admission.Err() == nil && execute.Err() == nil {
		more, err := f.RunOnce(admission, execute)
		cleanupDue := !time.Now().Before(nextCleanup)
		if admission.Err() != nil || execute.Err() != nil {
			return
		}
		if cleanupDue {
			if runCleanup(admission, execute, c, log) {
				more = true
			} else {
				nextCleanup = time.Now().Add(time.Minute)
			}
		}
		if more && err == nil {
			continue
		}
		select {
		case <-admission.Done():
			return
		case <-execute.Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func runCleanup(admission, execute context.Context, c *processing.Cleanup, log *slog.Logger) bool {
	full, err := c.RunOnce(execute)
	if err == nil {
		return full
	}
	if admission.Err() == nil {
		log.Error("cleanup failed", "component", "cleanup")
	}
	return false
}
