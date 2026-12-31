package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
)

// Limit rejects excess requests instead of adding a second queue before the pool.
func Limit(next http.Handler, maxRequests int, log *slog.Logger) http.Handler {
	slots := make(chan struct{}, maxRequests)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
			next.ServeHTTP(w, r)
		default:
			RejectRequest(w, r)
			log.WarnContext(r.Context(), "request rejected at capacity", "component", "api", "request_id", uuid.NewString())
		}
	})
}

// RejectRequest reports that a request could not be admitted.
func RejectRequest(w http.ResponseWriter, r *http.Request) {
	headers := w.Header()
	if r.ProtoMajor == 1 {
		// Skip the pre-response body drain and unblock cleanup after the write.
		headers.Set("Connection", "close")
		if r.ContentLength != 0 {
			_ = http.NewResponseController(w).SetReadDeadline(time.Now())
		}
	}
	headers.Set("Retry-After", "1")
	headers.Set("Cache-Control", "no-store")
	headers.Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusServiceUnavailable)
	_ = json.NewEncoder(w).Encode(unavailable)
}
