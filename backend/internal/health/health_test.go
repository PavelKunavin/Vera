package health

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// stubPinger is a Pinger whose result is set per test.
type stubPinger struct {
	err   error
	delay time.Duration
}

func (s stubPinger) Ping(ctx context.Context) error {
	if s.delay > 0 {
		select {
		case <-time.After(s.delay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return s.err
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func doRequest(t *testing.T, h http.HandlerFunc, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec
}

func TestLiveAlwaysOK(t *testing.T) {
	// A failing pinger must not affect liveness.
	h := New(stubPinger{err: errors.New("db is down")}, discardLogger(), time.Second)

	rec := doRequest(t, h.Live, "/health/live")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}

	var body Status
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Status != "ok" {
		t.Errorf("status field = %q, want ok", body.Status)
	}
}

func TestReadyOKWhenDatabaseReachable(t *testing.T) {
	h := New(stubPinger{}, discardLogger(), time.Second)

	rec := doRequest(t, h.Ready, "/health/ready")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var body Status
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Status != "ok" {
		t.Errorf("status field = %q, want ok", body.Status)
	}
}

func TestReadyUnavailableWhenDatabaseFails(t *testing.T) {
	h := New(stubPinger{err: errors.New("connection refused")}, discardLogger(), time.Second)

	rec := doRequest(t, h.Ready, "/health/ready")

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "connection refused") {
		t.Errorf("response leaked the internal error: %q", rec.Body.String())
	}
	var body Status
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Status != "unavailable" {
		t.Errorf("status field = %q, want unavailable", body.Status)
	}
}

func TestReadyUnavailableWhenDatabaseNotConfigured(t *testing.T) {
	h := New(nil, discardLogger(), time.Second)

	rec := doRequest(t, h.Ready, "/health/ready")

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}

func TestReadyTimesOutOnSlowDatabase(t *testing.T) {
	h := New(stubPinger{delay: 200 * time.Millisecond}, discardLogger(), 20*time.Millisecond)

	rec := doRequest(t, h.Ready, "/health/ready")

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}

func TestReadySetsNoStoreHeader(t *testing.T) {
	h := New(stubPinger{}, discardLogger(), time.Second)

	rec := doRequest(t, h.Ready, "/health/ready")

	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
}
