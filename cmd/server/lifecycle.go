package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/api"
)

// Admission stops at the signal. Already admitted HTTP requests and workers share
// a separate cancellation signal and a single deadline for the entire drain.
func serve(stop context.Context, listener net.Listener, handler http.Handler, budget time.Duration, background func(context.Context, context.Context), closePool func()) error {
	admission, stopAdmission := context.WithCancel(stop)
	defer stopAdmission()
	execute, abort := context.WithCancel(context.Background())
	defer abort()

	var gate sync.RWMutex
	server := &http.Server{
		Handler:           admit(admission, &gate, handler),
		ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 10 * time.Second, IdleTimeout: time.Minute,
		BaseContext: func(net.Listener) context.Context { return execute },
	}

	poolDone := make(chan struct{})
	go func() {
		background(admission, execute)
		<-admission.Done()
		// An admitted handler holds a read lock until its last use of the pool.
		gate.Lock()
		closePool()
		gate.Unlock()
		close(poolDone)
	}()
	exited := make(chan error, 1)
	go func() { exited <- server.Serve(listener); stopAdmission() }()
	<-admission.Done()
	deadline, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	httpDone := make(chan error, 1)
	go func() {
		err := server.Shutdown(deadline)
		if err != nil {
			abort()
			_ = server.Close()
		}
		if serveErr := <-exited; err == nil && !errors.Is(serveErr, http.ErrServerClosed) {
			err = serveErr
		}
		httpDone <- err
	}()

	var err error
	select {
	case err = <-httpDone:
	case <-deadline.Done():
		return deadline.Err()
	}
	select {
	case <-poolDone:
		return err
	case <-deadline.Done():
		return deadline.Err()
	}
}

func admit(stop context.Context, gate *sync.RWMutex, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !gate.TryRLock() {
			api.RejectRequest(w)
			return
		}
		defer gate.RUnlock()
		if stop.Err() != nil {
			api.RejectRequest(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}
