package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/checks"
	"github.com/google/uuid"
)

type CheckService interface {
	Create(ctx context.Context, phones []string, offerIDs []int64) (string, error)
	GetResult(ctx context.Context, publicID string) (checks.Result, error)
}

type handler struct {
	service CheckService
	logger  *slog.Logger
}

func New(service CheckService, logger *slog.Logger) http.Handler {
	h := handler{service: service, logger: logger.With("component", "api")}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /checks", h.endpoint(h.createCheck))
	mux.HandleFunc("GET /checks/{id}", h.endpoint(h.getCheck))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			w.Header().Set("Cache-Control", "no-store")
		}
		mux.ServeHTTP(w, r)
	})
}

func (h handler) endpoint(fn func(http.ResponseWriter, *http.Request) (int, any)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		status, body := fn(w, r)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		writeErr := json.NewEncoder(w).Encode(body)

		_, route, _ := strings.Cut(r.Pattern, " ")
		log := h.logger.With("request_id", uuid.NewString(), "route", route, "method", r.Method, "status", status, "duration_ms", time.Since(start).Milliseconds())
		level := slog.LevelInfo
		if problem, ok := body.(errorResponse); ok {
			log = log.With("code", problem.Code)
		}
		if status >= http.StatusInternalServerError {
			level = slog.LevelError
		}
		if writeErr != nil {
			log = log.With("response_write_failed", true)
		}
		log.Log(r.Context(), level, "HTTP request")
	}
}
