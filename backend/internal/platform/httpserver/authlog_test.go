package httpserver

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// captureLogger returns a logger writing plain text to a buffer, plus the
// buffer, so a test can assert what was (and was not) logged.
func captureLogger() (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	return slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})), &buf
}

func TestAuthAccessLogRecordsReceiptAndCompletion(t *testing.T) {
	logger, buf := captureLogger()

	var called bool
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusCreated)
	})
	h := withAuthAccessLog(logger, next)

	req := httptest.NewRequest(http.MethodPost, "/auth/register", strings.NewReader(`{"email":"a@b.c","password":"secret"}`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if !called {
		t.Fatal("wrapped handler was not called")
	}
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", rec.Code)
	}

	out := buf.String()
	if !strings.Contains(out, "auth request received") {
		t.Errorf("missing receipt log, got: %s", out)
	}
	if !strings.Contains(out, "auth request completed") {
		t.Errorf("missing completion log, got: %s", out)
	}
	if !strings.Contains(out, "method=POST") {
		t.Errorf("missing method in log, got: %s", out)
	}
	if !strings.Contains(out, "path=/auth/register") {
		t.Errorf("missing path in log, got: %s", out)
	}
	if !strings.Contains(out, "status=201") {
		t.Errorf("missing final status in log, got: %s", out)
	}
	if !strings.Contains(out, "duration_ms=") {
		t.Errorf("missing duration in log, got: %s", out)
	}
}

func TestAuthAccessLogCoversLogin(t *testing.T) {
	logger, buf := captureLogger()

	h := withAuthAccessLog(logger, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))

	req := httptest.NewRequest(http.MethodPost, "/auth/login", nil)
	h.ServeHTTP(httptest.NewRecorder(), req)

	out := buf.String()
	if !strings.Contains(out, "path=/auth/login") || !strings.Contains(out, "status=401") {
		t.Errorf("login request not logged with status, got: %s", out)
	}
}

func TestAuthAccessLogDefaultsImplicit200ToStatus200(t *testing.T) {
	logger, buf := captureLogger()

	// A handler that writes a body without calling WriteHeader sends 200
	// implicitly; the recorder must still report 200.
	h := withAuthAccessLog(logger, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))

	req := httptest.NewRequest(http.MethodPost, "/auth/login", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(buf.String(), "status=200") {
		t.Errorf("implicit 200 not reported as status=200, got: %s", buf.String())
	}
}

func TestAuthAccessLogIgnoresNonAuthPaths(t *testing.T) {
	logger, buf := captureLogger()

	h := withAuthAccessLog(logger, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/me"},
		{http.MethodPost, "/auth/logout"},
		{http.MethodGet, "/health/ready"},
		{http.MethodGet, "/realtime"},
		{http.MethodGet, "/auth/register"}, // wrong method on a watched path
		{http.MethodGet, "/auth/login"},    // wrong method on a watched path
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		h.ServeHTTP(httptest.NewRecorder(), req)
	}

	if buf.Len() != 0 {
		t.Errorf("expected no logs for non-diagnostic requests, got: %s", buf.String())
	}
}

func TestAuthAccessLogNeverLogsCredentials(t *testing.T) {
	logger, buf := captureLogger()

	h := withAuthAccessLog(logger, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"token":"super-secret-token"}`))
	}))

	req := httptest.NewRequest(http.MethodPost, "/auth/register", strings.NewReader(`{"email":"user@example.com","password":"super-secret-pass"}`))
	req.Header.Set("Authorization", "Bearer super-secret-token")
	req.Header.Set("Cookie", "session=super-secret-cookie")
	h.ServeHTTP(httptest.NewRecorder(), req)

	out := buf.String()
	for _, secret := range []string{
		"user@example.com",
		"super-secret-pass",
		"super-secret-token",
		"super-secret-cookie",
		"Bearer",
		"password",
	} {
		if strings.Contains(out, secret) {
			t.Errorf("access log leaked %q: %s", secret, out)
		}
	}
}

func TestAuthAccessLogPreservesResponseThroughRecorder(t *testing.T) {
	logger, _ := captureLogger()

	h := withAuthAccessLog(logger, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":{"code":"email_taken"}}`))
	}))

	req := httptest.NewRequest(http.MethodPost, "/auth/register", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}
	if !strings.Contains(rec.Body.String(), "email_taken") {
		t.Errorf("response body was altered: %q", rec.Body.String())
	}
}
