package httpapi_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/identity"
	"github.com/PavelKunavin/Vera/backend/internal/identity/httpapi"
	"github.com/PavelKunavin/Vera/backend/internal/platform/migration"
	"github.com/PavelKunavin/Vera/backend/internal/platform/testdb"
	"github.com/PavelKunavin/Vera/backend/migrations"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// newServer builds a real identity service over an isolated migrated schema and
// wires it to the HTTP router, so the whole HTTP stack is exercised against a
// real PostgreSQL.
func newServer(t *testing.T) *http.ServeMux {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db := testdb.OpenIsolated(ctx, t)

	runner := migration.New(db.Pool, migrations.FS, discardLogger())
	if _, err := runner.Run(ctx); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	svc := identity.NewService(db.Pool, identity.Config{}, discardLogger())

	mux := http.NewServeMux()
	httpapi.New(svc, discardLogger()).RegisterRoutes(mux)
	return mux
}

type authBody struct {
	Account struct {
		ID    string `json:"id"`
		Email string `json:"email"`
	} `json:"account"`
	Token string `json:"token"`
}

func do(t *testing.T, mux *http.ServeMux, method, path, body, token string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestHTTPRegisterMeLogoutFlow(t *testing.T) {
	mux := newServer(t)

	// Register.
	regRec := do(t, mux, http.MethodPost, "/auth/register", `{"email":"user@example.com","password":"secret-password"}`, "")
	if regRec.Code != http.StatusCreated {
		t.Fatalf("register status = %d, want 201 (body: %s)", regRec.Code, regRec.Body.String())
	}
	var reg authBody
	if err := json.Unmarshal(regRec.Body.Bytes(), &reg); err != nil {
		t.Fatalf("decode register: %v", err)
	}
	if reg.Token == "" {
		t.Fatal("register returned no token")
	}

	// Me with the issued token.
	meRec := do(t, mux, http.MethodGet, "/me", "", reg.Token)
	if meRec.Code != http.StatusOK {
		t.Fatalf("me status = %d, want 200 (body: %s)", meRec.Code, meRec.Body.String())
	}
	var me struct {
		Email string `json:"email"`
	}
	if err := json.Unmarshal(meRec.Body.Bytes(), &me); err != nil {
		t.Fatalf("decode me: %v", err)
	}
	if me.Email != "user@example.com" {
		t.Errorf("me email = %q", me.Email)
	}

	// Logout.
	logoutRec := do(t, mux, http.MethodPost, "/auth/logout", "", reg.Token)
	if logoutRec.Code != http.StatusNoContent {
		t.Fatalf("logout status = %d, want 204", logoutRec.Code)
	}

	// The revoked token must no longer authenticate.
	afterRec := do(t, mux, http.MethodGet, "/me", "", reg.Token)
	if afterRec.Code != http.StatusUnauthorized {
		t.Fatalf("me after logout status = %d, want 401", afterRec.Code)
	}
}

func TestHTTPDuplicateRegistrationConflict(t *testing.T) {
	mux := newServer(t)

	if rec := do(t, mux, http.MethodPost, "/auth/register", `{"email":"user@example.com","password":"secret-password"}`, ""); rec.Code != http.StatusCreated {
		t.Fatalf("first register status = %d, want 201", rec.Code)
	}
	rec := do(t, mux, http.MethodPost, "/auth/register", `{"email":"USER@example.com","password":"secret-password"}`, "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate register status = %d, want 409", rec.Code)
	}
}

func TestHTTPLoginWithWrongPasswordIsUnauthorized(t *testing.T) {
	mux := newServer(t)

	if rec := do(t, mux, http.MethodPost, "/auth/register", `{"email":"user@example.com","password":"secret-password"}`, ""); rec.Code != http.StatusCreated {
		t.Fatalf("register status = %d, want 201", rec.Code)
	}

	wrong := do(t, mux, http.MethodPost, "/auth/login", `{"email":"user@example.com","password":"nope-nope"}`, "")
	unknown := do(t, mux, http.MethodPost, "/auth/login", `{"email":"ghost@example.com","password":"nope-nope"}`, "")

	if wrong.Code != http.StatusUnauthorized || unknown.Code != http.StatusUnauthorized {
		t.Fatalf("statuses = %d/%d, want 401/401", wrong.Code, unknown.Code)
	}
	if wrong.Body.String() != unknown.Body.String() {
		t.Errorf("wrong-password and unknown-email responses differ: %q vs %q", wrong.Body.String(), unknown.Body.String())
	}
}
