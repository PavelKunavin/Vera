// Package health provides the liveness and readiness HTTP handlers.
//
// Liveness reports whether the process and HTTP server are running and never
// touches external dependencies. Readiness reports whether the service can
// serve traffic, which for the current stage means that PostgreSQL is
// reachable.
package health

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"
)

// Pinger is the minimal view of the database pool that readiness needs.
// Depending on an interface keeps the handler easy to test with a fake.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Status is the JSON body returned by the health endpoints.
type Status struct {
	Status  string `json:"status"`
	Details string `json:"details,omitempty"`
}

// Handlers serves the health endpoints. It holds only immutable,
// explicitly injected dependencies.
type Handlers struct {
	db     Pinger
	logger *slog.Logger

	// readyTimeout bounds the database check so a slow or hung database
	// cannot stall the readiness response indefinitely.
	readyTimeout time.Duration
}

// New creates health handlers. A nil db makes the readiness endpoint report
// "not ready"; the readyTimeout defaults to two seconds when non-positive.
func New(db Pinger, logger *slog.Logger, readyTimeout time.Duration) *Handlers {
	if readyTimeout <= 0 {
		readyTimeout = 2 * time.Second
	}
	return &Handlers{db: db, logger: logger, readyTimeout: readyTimeout}
}

// Live handles GET /health/live. It always returns 200 while the process is
// able to serve requests and does not contact the database.
func (h *Handlers) Live(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, h.logger, http.StatusOK, Status{Status: "ok"})
}

// Ready handles GET /health/ready. It pings the database within a bounded
// timeout and returns 200 when it is reachable, or 503 otherwise. Internal
// errors are logged but never exposed in the response body.
func (h *Handlers) Ready(w http.ResponseWriter, r *http.Request) {
	if h.db == nil {
		h.logger.ErrorContext(r.Context(), "readiness check failed", "reason", "database not configured")
		writeJSON(w, h.logger, http.StatusServiceUnavailable, Status{
			Status:  "unavailable",
			Details: "database is not available",
		})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), h.readyTimeout)
	defer cancel()

	if err := h.db.Ping(ctx); err != nil {
		h.logger.ErrorContext(r.Context(), "readiness check failed", "error", err)
		writeJSON(w, h.logger, http.StatusServiceUnavailable, Status{
			Status:  "unavailable",
			Details: "database is not available",
		})
		return
	}

	writeJSON(w, h.logger, http.StatusOK, Status{Status: "ok"})
}

func writeJSON(w http.ResponseWriter, logger *slog.Logger, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)

	if err := json.NewEncoder(w).Encode(body); err != nil {
		// The status line is already sent, so the only sensible reaction is
		// to log the failure.
		logger.Error("write health response", "error", err)
	}
}
