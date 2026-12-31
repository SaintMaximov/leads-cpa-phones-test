package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDrainKeepsActiveWorkAlive(t *testing.T) {
	stop, cancel := context.WithCancel(t.Context())
	defer cancel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	var completed bool
	background := func(stop, execute context.Context) {
		cancel()
		<-stop.Done()
		completed = execute.Err() == nil
	}
	closed := false
	err = serve(stop, listener, http.NotFoundHandler(), time.Second, background, func() { closed = completed })
	require.NoError(t, err)
	require.True(t, closed, "storage must remain available until work finishes")
}

func TestShutdownRejectsLateHandlerAdmission(t *testing.T) {
	stop, cancel := context.WithCancel(t.Context())
	handler := admit(stop, &sync.RWMutex{}, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("late request reached application")
	}))
	cancel()
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/checks", nil))
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.Equal(t, "close", w.Header().Get("Connection"))
	require.Contains(t, w.Body.String(), `"code":"service_unavailable"`)
}

func TestShutdownCancelsStalledWork(t *testing.T) {
	stop, cancel := context.WithCancel(t.Context())
	defer cancel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	exited := make(chan struct{})
	background := func(stop, execute context.Context) {
		defer close(exited)
		cancel()
		<-execute.Done()
	}
	err = serve(stop, listener, http.NotFoundHandler(), 50*time.Millisecond, background, func() {})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Fatal("active work did not receive cancellation")
	}
}

func TestShutdownTimeoutClosesPoolAfterActiveHandlerReturns(t *testing.T) {
	stop, cancel := context.WithCancel(t.Context())
	defer cancel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = listener.Close() }()

	releaseHandler := make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseHandler) })
	defer release()
	handlerCanceled := make(chan struct{})
	handlerReturned := make(chan struct{})
	handler := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		defer close(handlerReturned)
		cancel()
		<-r.Context().Done()
		close(handlerCanceled)
		<-releaseHandler
	})
	poolClosed := make(chan bool, 1)
	closePool := func() {
		select {
		case <-handlerReturned:
			poolClosed <- true
		default:
			poolClosed <- false
		}
	}
	done := make(chan error, 1)
	go func() {
		done <- serve(stop, listener, handler, 50*time.Millisecond,
			func(admission, _ context.Context) { <-admission.Done() }, closePool)
	}()
	clientDone := make(chan error, 1)
	go func() {
		client := &http.Client{Timeout: 2 * time.Second}
		resp, err := client.Get("http://" + listener.Addr().String())
		if resp != nil {
			_ = resp.Body.Close()
		}
		clientDone <- err
	}()

	select {
	case err := <-done:
		require.ErrorIs(t, err, context.DeadlineExceeded)
	case <-time.After(time.Second):
		t.Fatal("shutdown waited on a stuck handler")
	}
	select {
	case <-handlerCanceled:
	case <-time.After(time.Second):
		t.Fatal("handler did not receive forced cancellation")
	}
	select {
	case err := <-clientDone:
		require.Error(t, err, "shutdown must close the active connection")
	case <-time.After(time.Second):
		t.Fatal("shutdown left the active connection open")
	}
	release()
	select {
	case closedAfterHandler := <-poolClosed:
		require.True(t, closedAfterHandler, "pool closed while a handler could still use it")
	case <-time.After(time.Second):
		t.Fatal("pool was not closed after the handler returned")
	}
}
