package main

import (
	"context"
	"net"
	"net/http"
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
