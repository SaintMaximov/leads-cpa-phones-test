package api

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestAdmissionRejectsBeforeHandler(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var calls atomic.Int32
	handler := Limit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			entered <- struct{}{}
			<-release
		}
		w.WriteHeader(http.StatusAccepted)
	}), 1, slog.New(slog.DiscardHandler))
	send := func() *httptest.ResponseRecorder {
		r := httptest.NewRecorder()
		handler.ServeHTTP(r, httptest.NewRequest(http.MethodPost, "/checks", nil))
		return r
	}
	done := make(chan struct{})
	go func() { defer close(done); send() }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("first request did not start")
	}
	second := send()
	close(release)
	<-done
	require.Equal(t, 503, second.Code)
	require.Equal(t, "1", second.Header().Get("Retry-After"))
	require.EqualValues(t, 1, calls.Load())
	require.Equal(t, 202, send().Code)
}
