package httpapi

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

	"github.com/PavelKunavin/Vera/backend/internal/identity"
)

// fakeIdentity is a controllable fake of the Identity interface used by the
// HTTP handler tests. It lets each test return a chosen error or result
// without a database.
type fakeIdentity struct {
	registerFn     func(ctx context.Context, email, password string) (identity.AuthenticatedSession, error)
	loginFn        func(ctx context.Context, email, password string) (identity.AuthenticatedSession, error)
	authenticateFn func(ctx context.Context, token string) (identity.Account, error)
	logoutFn       func(ctx context.Context, token string) error
}

func (f fakeIdentity) Register(ctx context.Context, email, password string) (identity.AuthenticatedSession, error) {
	return f.registerFn(ctx, email, password)
}

func (f fakeIdentity) Login(ctx context.Context, email, password string) (identity.AuthenticatedSession, error) {
	return f.loginFn(ctx, email, password)
}

func (f fakeIdentity) Authenticate(ctx context.Context, token string) (identity.Account, error) {
	return f.authenticateFn(ctx, token)
}

func (f fakeIdentity) Logout(ctx context.Context, token string) error {
	return f.logoutFn(ctx, token)
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// newTestServer builds a mux with the identity routes and a fake service.
func newTestServer(svc Identity) *http.ServeMux {
	mux := http.NewServeMux()
	New(svc, discardLogger()).RegisterRoutes(mux)
	return mux
}

func sampleSession(email string) identity.AuthenticatedSession {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return identity.AuthenticatedSession{
		Account: identity.Account{
			ID: "acc-1", Email: email, CreatedAt: now, UpdatedAt: now,
		},
		Token:     "token-abc",
		ExpiresAt: now.Add(24 * time.Hour),
	}
}

func postJSON(t *testing.T, mux *http.ServeMux, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestRegisterSuccess(t *testing.T) {
	mux := newTestServer(fakeIdentity{
		registerFn: func(_ context.Context, email, password string) (identity.AuthenticatedSession, error) {
			if email != "user@example.com" {
				t.Errorf("service received email %q, want user@example.com", email)
			}
			return sampleSession(email), nil
		},
	})

	rec := postJSON(t, mux, "/auth/register", `{"email":"user@example.com","password":"secret123"}`)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 (body: %s)", rec.Code, rec.Body.String())
	}

	var resp authResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Token != "token-abc" {
		t.Errorf("token = %q, want token-abc", resp.Token)
	}
	if resp.Account.Email != "user@example.com" {
		t.Errorf("email = %q", resp.Account.Email)
	}
	if strings.Contains(rec.Body.String(), "password") {
		t.Error("response mentions password")
	}
}

func TestRegisterDuplicateEmailConflict(t *testing.T) {
	mux := newTestServer(fakeIdentity{
		registerFn: func(context.Context, string, string) (identity.AuthenticatedSession, error) {
			return identity.AuthenticatedSession{}, identity.ErrEmailTaken
		},
	})

	rec := postJSON(t, mux, "/auth/register", `{"email":"user@example.com","password":"secret123"}`)

	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	if code := errorCode(t, rec); code != "email_taken" {
		t.Errorf("error code = %q, want email_taken", code)
	}
}

func TestRegisterRejectsInvalidEmail(t *testing.T) {
	mux := newTestServer(fakeIdentity{
		registerFn: func(context.Context, string, string) (identity.AuthenticatedSession, error) {
			t.Error("service should not be called for invalid email")
			return identity.AuthenticatedSession{}, nil
		},
	})

	rec := postJSON(t, mux, "/auth/register", `{"email":"not-an-email","password":"secret123"}`)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if code := errorCode(t, rec); code != "invalid_email" {
		t.Errorf("error code = %q, want invalid_email", code)
	}
}

func TestRegisterRejectsShortPassword(t *testing.T) {
	mux := newTestServer(fakeIdentity{
		registerFn: func(context.Context, string, string) (identity.AuthenticatedSession, error) {
			t.Error("service should not be called for a short password")
			return identity.AuthenticatedSession{}, nil
		},
	})

	rec := postJSON(t, mux, "/auth/register", `{"email":"user@example.com","password":"short"}`)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if code := errorCode(t, rec); code != "invalid_password" {
		t.Errorf("error code = %q, want invalid_password", code)
	}
}

func TestRegisterRejectsMalformedJSON(t *testing.T) {
	mux := newTestServer(fakeIdentity{
		registerFn: func(context.Context, string, string) (identity.AuthenticatedSession, error) {
			t.Error("service should not be called for malformed JSON")
			return identity.AuthenticatedSession{}, nil
		},
	})

	rec := postJSON(t, mux, "/auth/register", `{"email":`)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if code := errorCode(t, rec); code != "invalid_json" {
		t.Errorf("error code = %q, want invalid_json", code)
	}
}

func TestRegisterRejectsOversizedBody(t *testing.T) {
	mux := newTestServer(fakeIdentity{
		registerFn: func(context.Context, string, string) (identity.AuthenticatedSession, error) {
			t.Error("service should not be called for an oversized body")
			return identity.AuthenticatedSession{}, nil
		},
	})

	big := `{"email":"user@example.com","password":"` + strings.Repeat("a", 8192) + `"}`
	rec := postJSON(t, mux, "/auth/register", big)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", rec.Code)
	}
}

func TestLoginSuccess(t *testing.T) {
	mux := newTestServer(fakeIdentity{
		loginFn: func(_ context.Context, email, password string) (identity.AuthenticatedSession, error) {
			return sampleSession(email), nil
		},
	})

	rec := postJSON(t, mux, "/auth/login", `{"email":"user@example.com","password":"secret123"}`)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var resp authResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Token == "" {
		t.Error("login response has no token")
	}
}

func TestLoginWrongCredentialsUnauthorized(t *testing.T) {
	mux := newTestServer(fakeIdentity{
		loginFn: func(context.Context, string, string) (identity.AuthenticatedSession, error) {
			return identity.AuthenticatedSession{}, identity.ErrInvalidCredentials
		},
	})

	rec := postJSON(t, mux, "/auth/login", `{"email":"user@example.com","password":"wrong-password"}`)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	if code := errorCode(t, rec); code != "invalid_credentials" {
		t.Errorf("error code = %q, want invalid_credentials", code)
	}
}

func TestMeWithValidToken(t *testing.T) {
	mux := newTestServer(fakeIdentity{
		authenticateFn: func(_ context.Context, token string) (identity.Account, error) {
			if token != "token-abc" {
				t.Errorf("service received token %q", token)
			}
			return sampleSession("user@example.com").Account, nil
		},
	})

	req := httptest.NewRequest(http.MethodGet, "/me", nil)
	req.Header.Set("Authorization", "Bearer token-abc")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var acc accountResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &acc); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if acc.Email != "user@example.com" {
		t.Errorf("email = %q", acc.Email)
	}
	if strings.Contains(rec.Body.String(), "password") || strings.Contains(rec.Body.String(), "token") {
		t.Errorf("me response leaks sensitive fields: %s", rec.Body.String())
	}
}

func TestMeWithoutTokenUnauthorized(t *testing.T) {
	mux := newTestServer(fakeIdentity{
		authenticateFn: func(context.Context, string) (identity.Account, error) {
			t.Error("service should not be called without a token")
			return identity.Account{}, nil
		},
	})

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/me", nil))

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func TestMeWithInvalidTokenUnauthorized(t *testing.T) {
	mux := newTestServer(fakeIdentity{
		authenticateFn: func(context.Context, string) (identity.Account, error) {
			return identity.Account{}, identity.ErrInvalidToken
		},
	})

	req := httptest.NewRequest(http.MethodGet, "/me", nil)
	req.Header.Set("Authorization", "Bearer bad-token")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	if code := errorCode(t, rec); code != "unauthorized" {
		t.Errorf("error code = %q, want unauthorized", code)
	}
}

func TestLogoutSuccess(t *testing.T) {
	var got string
	mux := newTestServer(fakeIdentity{
		logoutFn: func(_ context.Context, token string) error {
			got = token
			return nil
		},
	})

	req := httptest.NewRequest(http.MethodPost, "/auth/logout", nil)
	req.Header.Set("Authorization", "Bearer token-abc")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	if got != "token-abc" {
		t.Errorf("logout received token %q", got)
	}
}

func TestLogoutWithoutTokenUnauthorized(t *testing.T) {
	mux := newTestServer(fakeIdentity{
		logoutFn: func(context.Context, string) error {
			t.Error("service should not be called without a token")
			return nil
		},
	})

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/auth/logout", nil))

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func TestInternalErrorIsNotLeaked(t *testing.T) {
	mux := newTestServer(fakeIdentity{
		registerFn: func(context.Context, string, string) (identity.AuthenticatedSession, error) {
			return identity.AuthenticatedSession{}, errors.New("database exploded: secret:5432")
		},
	})

	rec := postJSON(t, mux, "/auth/register", `{"email":"user@example.com","password":"secret123"}`)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "secret") || strings.Contains(rec.Body.String(), "database exploded") {
		t.Errorf("internal error leaked to client: %s", rec.Body.String())
	}
}

// errorCode decodes the uniform error envelope and returns its code.
func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var resp errorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode error envelope: %v (body: %s)", err, rec.Body.String())
	}
	return resp.Error.Code
}

// Ensure the fake satisfies the interface at compile time.
var _ Identity = fakeIdentity{}
