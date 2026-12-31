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
	reserve := func(ctx context.Context, after int64, excluded []int64) (*domain.Batch, error) {
		return processing.ReserveBatch(ctx, store, store, after, excluded)
	}
	dispatcher := processing.NewDispatcher(reserve, worker.Process, cfg.Workers, cfg.PerAdvertiser, log.With("component", "dispatcher"))
	background := func(admission, execute context.Context) {
		maintenanceTx := drainingManager{stop: admission, store: store}
		finalizer := processing.NewFinalizer(store, maintenanceTx, cfg.AdvertiserTimeout+config.DBTimeout+cfg.Grace, log.With("component", "finalizer"))
		cleanup := processing.NewCleanup(store, maintenanceTx, cfg.Retention)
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

// Stop between maintenance transactions without cancelling an active one.
type drainingManager struct {
	stop  context.Context
	store *postgres.Store
}

func (m drainingManager) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	if err := m.stop.Err(); err != nil {
		return err
	}
	return m.store.WithinTransaction(ctx, fn)
}

func maintain(stop, execute context.Context, f *processing.Finalizer, c *processing.Cleanup, log *slog.Logger) {
	var nextCleanup time.Time
	for stop.Err() == nil && execute.Err() == nil {
		more, err := f.RunOnce(execute)
		if stop.Err() != nil {
			return
		}
		if !time.Now().Before(nextCleanup) {
			full, cleanupErr := c.RunOnce(execute)
			if cleanupErr != nil && stop.Err() == nil {
				log.Error("cleanup failed", "component", "cleanup")
			}
			if full && cleanupErr == nil {
				more = true
			} else {
				nextCleanup = time.Now().Add(time.Minute)
			}
		}
		if more && err == nil {
			continue
		}
		select {
		case <-stop.Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}
