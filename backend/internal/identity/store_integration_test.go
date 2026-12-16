package identity

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/platform/migration"
	"github.com/PavelKunavin/Vera/backend/internal/platform/testdb"
	"github.com/PavelKunavin/Vera/backend/migrations"
)

// testLogger discards log output in internal tests.
func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// newTestStore opens an isolated migrated schema and returns a store bound to
// it together with the database for direct inspection.
func newTestStore(t *testing.T) (*store, testdb.Database) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db := testdb.OpenIsolated(ctx, t)

	runner := migration.New(db.Pool, migrations.FS, testLogger())
	if _, err := runner.Run(ctx); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	return newStore(db.Pool), db
}

// TestCreateAccountWithSessionRollsBackOnSessionFailure proves that when the
// session insert fails, the account insert performed earlier in the same
// transaction is rolled back, so no half-created account survives. This is the
// exact failure mode the atomic registration fix addresses.
func TestCreateAccountWithSessionRollsBackOnSessionFailure(t *testing.T) {
	ctx := context.Background()
	st, db := newTestStore(t)

	// Force the second insert to fail by reusing a token hash that is already
	// present. The first call succeeds and commits normally.
	const reusedTokenHash = "duplicate-token-hash"
	expiresAt := time.Now().Add(time.Hour)

	if _, _, err := st.createAccountWithSession(ctx, "first@example.com", "hash-1", reusedTokenHash, expiresAt); err != nil {
		t.Fatalf("first createAccountWithSession: %v", err)
	}

	// The second call inserts a new account but then hits the unique index on
	// sessions.token_hash. The whole transaction must roll back.
	_, _, err := st.createAccountWithSession(ctx, "second@example.com", "hash-2", reusedTokenHash, expiresAt)
	if err == nil {
		t.Fatal("second createAccountWithSession succeeded, want an error from the duplicate token hash")
	}
	if err == ErrEmailTaken {
		t.Fatal("duplicate token hash was reported as ErrEmailTaken; account and session errors are conflated")
	}

	// The account row for the second email must not exist.
	var count int
	if err := db.Pool.QueryRow(ctx, "SELECT count(*) FROM accounts WHERE email = $1", "second@example.com").Scan(&count); err != nil {
		t.Fatalf("count accounts: %v", err)
	}
	if count != 0 {
		t.Errorf("accounts rows for second@example.com = %d, want 0 (transaction did not roll back)", count)
	}

	// The first account must still be intact.
	if err := db.Pool.QueryRow(ctx, "SELECT count(*) FROM accounts WHERE email = $1", "first@example.com").Scan(&count); err != nil {
		t.Fatalf("count accounts: %v", err)
	}
	if count != 1 {
		t.Errorf("accounts rows for first@example.com = %d, want 1", count)
	}
}

// TestCreateAccountWithSessionDuplicateEmailIsErrEmailTaken confirms the
// competing-registration path still reports ErrEmailTaken and writes nothing.
func TestCreateAccountWithSessionDuplicateEmailIsErrEmailTaken(t *testing.T) {
	ctx := context.Background()
	st, db := newTestStore(t)
	expiresAt := time.Now().Add(time.Hour)

	if _, _, err := st.createAccountWithSession(ctx, "user@example.com", "hash-1", "token-1", expiresAt); err != nil {
		t.Fatalf("first createAccountWithSession: %v", err)
	}

	_, _, err := st.createAccountWithSession(ctx, "user@example.com", "hash-2", "token-2", expiresAt)
	if err != ErrEmailTaken {
		t.Fatalf("duplicate email error = %v, want ErrEmailTaken", err)
	}

	var count int
	if err := db.Pool.QueryRow(ctx, "SELECT count(*) FROM accounts WHERE email = $1", "user@example.com").Scan(&count); err != nil {
		t.Fatalf("count accounts: %v", err)
	}
	if count != 1 {
		t.Errorf("accounts rows = %d, want 1", count)
	}

	// The rejected attempt must not have left its session behind either.
	if err := db.Pool.QueryRow(ctx, "SELECT count(*) FROM sessions WHERE token_hash = $1", "token-2").Scan(&count); err != nil {
		t.Fatalf("count sessions: %v", err)
	}
	if count != 0 {
		t.Errorf("sessions rows for rejected token = %d, want 0", count)
	}
}
