package health_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/health"
	"github.com/PavelKunavin/Vera/backend/internal/platform/testdb"
)

func newLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// TestReadyWithRealDatabase verifies the readiness handler against the real
// test database: it must report 200 while the database is reachable and 503
// after the pool is closed.
func TestReadyWithRealDatabase(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db := testdb.OpenIsolated(ctx, t)
	handlers := health.New(db.Pool, newLogger(), time.Second)

	rec := httptest.NewRecorder()
	handlers.Ready(rec, httptest.NewRequest(http.MethodGet, "/health/ready", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("ready status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}

	var body health.Status
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Status != "ok" {
		t.Errorf("status = %q, want ok", body.Status)
	}

	// Closing the pool makes the database unavailable for this handler.
	db.Pool.Close()

	rec = httptest.NewRecorder()
	handlers.Ready(rec, httptest.NewRequest(http.MethodGet, "/health/ready", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("ready status after close = %d, want 503", rec.Code)
	}
}
