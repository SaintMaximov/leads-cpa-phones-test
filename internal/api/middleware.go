package api

import (
	"encoding/json"
	"log/slog"
	"net/http"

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
			RejectRequest(w)
			log.WarnContext(r.Context(), "request rejected at capacity", "component", "api", "request_id", uuid.NewString())
		}
	})
}

// RejectRequest reports that a request could not be admitted.
func RejectRequest(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "1")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusServiceUnavailable)
	_ = json.NewEncoder(w).Encode(unavailable)
}
