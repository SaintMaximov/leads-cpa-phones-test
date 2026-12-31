package api

import (
	"bufio"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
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
	server := httptest.NewServer(handler)
	defer server.Close()
	send := func() *httptest.ResponseRecorder {
		r := httptest.NewRecorder()
		handler.ServeHTTP(r, httptest.NewRequest(http.MethodPost, "/checks", nil))
		return r
	}
	done := make(chan struct{})
	go func() { defer close(done); send() }()
	releaseSlot := sync.OnceFunc(func() { close(release) })
	defer func() {
		releaseSlot()
		<-done
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first request did not start")
	}

	conn, err := net.DialTimeout("tcp", server.Listener.Addr().String(), 2*time.Second)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	require.NoError(t, conn.SetDeadline(time.Now().Add(2*time.Second)))
	// Leave most of the body unsent until the response and connection close.
	_, err = io.WriteString(conn, "POST /checks HTTP/1.1\r\nHost: localhost\r\nContent-Length: 100\r\n\r\n{")
	require.NoError(t, err)

	reader := bufio.NewReader(conn)
	rejected, err := http.ReadResponse(reader, nil)
	require.NoError(t, err)
	defer func() { _ = rejected.Body.Close() }()
	require.Equal(t, http.StatusServiceUnavailable, rejected.StatusCode)
	require.Equal(t, "1", rejected.Header.Get("Retry-After"))
	require.Equal(t, "no-store", rejected.Header.Get("Cache-Control"))
	require.Equal(t, "application/json", rejected.Header.Get("Content-Type"))
	require.True(t, rejected.Close)
	body, err := io.ReadAll(rejected.Body)
	require.NoError(t, err)
	require.JSONEq(t, `{"code":"service_unavailable","message":"The service is temporarily unavailable."}`, string(body))
	_, err = reader.ReadByte()
	require.ErrorIs(t, err, io.EOF)
	require.EqualValues(t, 1, calls.Load())

	releaseSlot()
	<-done
	require.Equal(t, http.StatusAccepted, send().Code)
}
