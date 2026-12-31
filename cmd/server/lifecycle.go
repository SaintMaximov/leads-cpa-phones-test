package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"
)

// Admission stops at the signal. Already admitted HTTP requests and workers share
// a separate cancellation signal and a single deadline for the entire drain.
func serve(stop context.Context, listener net.Listener, handler http.Handler, budget time.Duration, background func(context.Context, context.Context), closePool func()) error {
	admission, stopAdmission := context.WithCancel(stop)
	defer stopAdmission()
	execute, abort := context.WithCancel(context.Background())
	defer abort()
	server := &http.Server{
		Handler: handler, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 10 * time.Second, IdleTimeout: time.Minute,
		BaseContext: func(net.Listener) context.Context { return execute },
	}
	workersDone := make(chan struct{})
	go func() { defer close(workersDone); background(admission, execute) }()
	exited := make(chan error, 1)
	go func() { exited <- server.Serve(listener); stopAdmission() }()
	<-admission.Done()
	deadline, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	drained := make(chan error, 1)
	go func() {
		err := server.Shutdown(deadline)
		if err != nil {
			drained <- err
			return
		}
		if serveErr := <-exited; !errors.Is(serveErr, http.ErrServerClosed) {
			err = serveErr
		}
		<-workersDone
		closePool()
		drained <- err
	}()
	select {
	case err := <-drained:
		if err != nil {
			abort()
			_ = server.Close()
		}
		return err
	case <-deadline.Done():
		abort()
		_ = server.Close()
		return deadline.Err()
	}
}
