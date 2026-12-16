package identity_test

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/identity"
	"github.com/PavelKunavin/Vera/backend/internal/platform/migration"
	"github.com/PavelKunavin/Vera/backend/internal/platform/testdb"
	"github.com/PavelKunavin/Vera/backend/migrations"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// newService creates an isolated schema, applies the real embedded migrations
// to it and returns a configured identity service bound to that schema.
func newService(t *testing.T, cfg identity.Config) *identity.Service {
	t.Helper()
	svc, _ := newServiceWithDB(t, cfg)
	return svc
}

// newServiceWithDB is like newService but also returns the isolated database,
// so a test can inspect stored rows directly.
func newServiceWithDB(t *testing.T, cfg identity.Config) (*identity.Service, testdb.Database) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db := testdb.OpenIsolated(ctx, t)

	runner := migration.New(db.Pool, migrations.FS, discardLogger())
	if _, err := runner.Run(ctx); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	return identity.NewService(db.Pool, cfg, discardLogger()), db
}

func TestRegisterAndAuthenticate(t *testing.T) {
	ctx := context.Background()
	svc := newService(t, identity.Config{})

	auth, err := svc.Register(ctx, "User@Example.com", "secret-password")
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	if auth.Token == "" {
		t.Fatal("Register returned an empty token")
	}
	// Email must be normalised to lower case.
	if auth.Account.Email != "user@example.com" {
		t.Errorf("email = %q, want user@example.com", auth.Account.Email)
	}

	acc, err := svc.Authenticate(ctx, auth.Token)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if acc.ID != auth.Account.ID {
		t.Errorf("authenticated account id = %q, want %q", acc.ID, auth.Account.ID)
	}
}

func TestRegisterDuplicateEmailConflict(t *testing.T) {
	ctx := context.Background()
	svc := newService(t, identity.Config{})

	if _, err := svc.Register(ctx, "user@example.com", "secret-password"); err != nil {
		t.Fatalf("first Register: %v", err)
	}

	// Same email, different case, must conflict.
	_, err := svc.Register(ctx, "USER@example.com", "another-password")
	if err != identity.ErrEmailTaken {
		t.Fatalf("second Register error = %v, want ErrEmailTaken", err)
	}
}

func TestConcurrentRegistrationOfSameEmail(t *testing.T) {
	ctx := context.Background()
	svc := newService(t, identity.Config{})

	const attempts = 5
	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		successes int
		conflicts int
	)
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := svc.Register(ctx, "race@example.com", "secret-password")
			mu.Lock()
			defer mu.Unlock()
			switch err {
			case nil:
				successes++
			case identity.ErrEmailTaken:
				conflicts++
			default:
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	wg.Wait()

	if successes != 1 {
		t.Errorf("successes = %d, want exactly 1", successes)
	}
	if conflicts != attempts-1 {
		t.Errorf("conflicts = %d, want %d", conflicts, attempts-1)
	}
}

func TestLoginWithCorrectPassword(t *testing.T) {
	ctx := context.Background()
	svc := newService(t, identity.Config{})

	if _, err := svc.Register(ctx, "user@example.com", "secret-password"); err != nil {
		t.Fatalf("Register: %v", err)
	}

	auth, err := svc.Login(ctx, "user@example.com", "secret-password")
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if auth.Token == "" {
		t.Fatal("Login returned an empty token")
	}
}

func TestLoginWithWrongPasswordOrUnknownEmailIsIndistinguishable(t *testing.T) {
	ctx := context.Background()
	svc := newService(t, identity.Config{})

	if _, err := svc.Register(ctx, "user@example.com", "secret-password"); err != nil {
		t.Fatalf("Register: %v", err)
	}

	_, errWrongPassword := svc.Login(ctx, "user@example.com", "wrong-password")
	_, errUnknownEmail := svc.Login(ctx, "nobody@example.com", "wrong-password")

	if errWrongPassword != identity.ErrInvalidCredentials {
		t.Errorf("wrong password error = %v, want ErrInvalidCredentials", errWrongPassword)
	}
	if errUnknownEmail != identity.ErrInvalidCredentials {
		t.Errorf("unknown email error = %v, want ErrInvalidCredentials", errUnknownEmail)
	}
}

func TestAuthenticateRejectsUnknownToken(t *testing.T) {
	ctx := context.Background()
	svc := newService(t, identity.Config{})

	if _, err := svc.Authenticate(ctx, "not-a-real-token"); err != identity.ErrInvalidToken {
		t.Fatalf("error = %v, want ErrInvalidToken", err)
	}
}

func TestExpiredSessionIsRejected(t *testing.T) {
	ctx := context.Background()
	// A negative TTL is not allowed by config, but this service is built
	// directly; use a tiny TTL and wait it out.
	svc := newService(t, identity.Config{SessionTTL: time.Millisecond})

	auth, err := svc.Register(ctx, "user@example.com", "secret-password")
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	time.Sleep(20 * time.Millisecond)

	if _, err := svc.Authenticate(ctx, auth.Token); err != identity.ErrInvalidToken {
		t.Fatalf("error = %v, want ErrInvalidToken for expired session", err)
	}
}

func TestLogoutRevokesSession(t *testing.T) {
	ctx := context.Background()
	svc := newService(t, identity.Config{})

	auth, err := svc.Register(ctx, "user@example.com", "secret-password")
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	if _, err := svc.Authenticate(ctx, auth.Token); err != nil {
		t.Fatalf("Authenticate before logout: %v", err)
	}

	if err := svc.Logout(ctx, auth.Token); err != nil {
		t.Fatalf("Logout: %v", err)
	}

	if _, err := svc.Authenticate(ctx, auth.Token); err != identity.ErrInvalidToken {
		t.Fatalf("error after logout = %v, want ErrInvalidToken", err)
	}
}

func TestLogoutIsIdempotent(t *testing.T) {
	ctx := context.Background()
	svc := newService(t, identity.Config{})

	auth, err := svc.Register(ctx, "user@example.com", "secret-password")
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	if err := svc.Logout(ctx, auth.Token); err != nil {
		t.Fatalf("first Logout: %v", err)
	}
	if err := svc.Logout(ctx, auth.Token); err != nil {
		t.Fatalf("second Logout: %v", err)
	}
}

func TestPasswordIsNotStoredInPlaintext(t *testing.T) {
	ctx := context.Background()
	svc, db := newServiceWithDB(t, identity.Config{})

	const password = "super-secret-password"
	if _, err := svc.Register(ctx, "user@example.com", password); err != nil {
		t.Fatalf("Register: %v", err)
	}

	var stored string
	if err := db.Pool.QueryRow(ctx, "SELECT password_hash FROM accounts WHERE email = $1", "user@example.com").Scan(&stored); err != nil {
		t.Fatalf("read password_hash: %v", err)
	}
	if stored == password {
		t.Fatal("password is stored in plaintext")
	}
	if !strings.HasPrefix(stored, "$argon2id$") {
		t.Errorf("stored password hash is not Argon2id: %q", stored)
	}
	if strings.Contains(stored, password) {
		t.Fatal("stored hash contains the plaintext password")
	}
}

func TestSessionTokenIsStoredOnlyAsHash(t *testing.T) {
	ctx := context.Background()
	svc, db := newServiceWithDB(t, identity.Config{})

	auth, err := svc.Register(ctx, "user@example.com", "secret-password")
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	var tokenHash string
	if err := db.Pool.QueryRow(ctx, "SELECT token_hash FROM sessions LIMIT 1").Scan(&tokenHash); err != nil {
		t.Fatalf("read token_hash: %v", err)
	}
	if tokenHash == auth.Token {
		t.Fatal("raw session token is stored in the database")
	}
	if strings.Contains(tokenHash, auth.Token) {
		t.Fatal("stored token hash contains the raw token")
	}
}

func TestEmailsByIDsResolvesKnownAccounts(t *testing.T) {
	ctx := context.Background()
	svc := newService(t, identity.Config{})

	a, err := svc.Register(ctx, "a@example.com", "secret-password")
	if err != nil {
		t.Fatalf("Register a: %v", err)
	}
	b, err := svc.Register(ctx, "b@example.com", "secret-password")
	if err != nil {
		t.Fatalf("Register b: %v", err)
	}

	emails, err := svc.EmailsByIDs(ctx, []string{a.Account.ID, b.Account.ID, "missing-id"})
	if err != nil {
		t.Fatalf("EmailsByIDs: %v", err)
	}
	if emails[a.Account.ID] != "a@example.com" {
		t.Errorf("email for a = %q, want a@example.com", emails[a.Account.ID])
	}
	if emails[b.Account.ID] != "b@example.com" {
		t.Errorf("email for b = %q, want b@example.com", emails[b.Account.ID])
	}
	// An unknown id is omitted, not an error: a member list must still resolve
	// the accounts it can.
	if _, ok := emails["missing-id"]; ok {
		t.Error("unknown id should not appear in the result")
	}
}

func TestEmailsByIDsEmptyInput(t *testing.T) {
	ctx := context.Background()
	svc := newService(t, identity.Config{})

	emails, err := svc.EmailsByIDs(ctx, nil)
	if err != nil {
		t.Fatalf("EmailsByIDs(nil): %v", err)
	}
	if len(emails) != 0 {
		t.Errorf("emails = %v, want empty", emails)
	}
}
