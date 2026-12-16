package identity_test

import (
	"context"
	"errors"
	"testing"

	"github.com/PavelKunavin/Vera/backend/internal/identity"
)

// The admin role and its bootstrap are the trusted, out-of-band path that makes
// a privileged account. These tests pin the rules: registration is never
// privileged, the bootstrap only elevates an existing account, and the role is
// visible on authenticated accounts.

func TestRegistrationIsNeverAdmin(t *testing.T) {
	ctx := context.Background()
	svc := newService(t, identity.Config{})

	auth, err := svc.Register(ctx, "user@example.com", "secret-password")
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	if auth.Account.Role != identity.RoleUser {
		t.Errorf("role = %q, want user (public registration never grants admin)", auth.Account.Role)
	}
	if auth.Account.IsAdmin() {
		t.Error("a freshly registered account is an admin")
	}

	acc, err := svc.Authenticate(ctx, auth.Token)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if acc.IsAdmin() {
		t.Error("authenticated registered account is an admin")
	}
}

func TestPromoteToAdminExistingAccount(t *testing.T) {
	ctx := context.Background()
	svc := newService(t, identity.Config{})

	auth, err := svc.Register(ctx, "Admin@Example.com", "secret-password")
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	// Promotion matches case-insensitively (the email is normalised).
	changed, err := svc.PromoteToAdmin(ctx, "admin@example.com")
	if err != nil {
		t.Fatalf("PromoteToAdmin: %v", err)
	}
	if !changed {
		t.Error("changed = false, want true for a real promotion")
	}

	// The role is resolved from the account row on the next authentication, so
	// the existing token already sees the new role.
	acc, err := svc.Authenticate(ctx, auth.Token)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if acc.Role != identity.RoleAdmin || !acc.IsAdmin() {
		t.Errorf("role = %q, want admin", acc.Role)
	}

	// Idempotent: a second promotion changes nothing.
	changed, err = svc.PromoteToAdmin(ctx, "admin@example.com")
	if err != nil {
		t.Fatalf("PromoteToAdmin (repeat): %v", err)
	}
	if changed {
		t.Error("changed = true on a repeat promotion, want false")
	}
}

func TestPromoteUnknownEmailIsNoOp(t *testing.T) {
	ctx := context.Background()
	svc := newService(t, identity.Config{})

	// An unknown email must not create an account.
	changed, err := svc.PromoteToAdmin(ctx, "ghost@example.com")
	if err != nil {
		t.Fatalf("PromoteToAdmin: %v", err)
	}
	if changed {
		t.Error("changed = true for an unknown email, want false")
	}

	// And it cannot be used to log in.
	if _, err := svc.Login(ctx, "ghost@example.com", "secret-password"); !errors.Is(err, identity.ErrInvalidCredentials) {
		t.Errorf("login as promoted-unknown err = %v, want ErrInvalidCredentials", err)
	}
}

func TestPromoteRejectsBlankEmail(t *testing.T) {
	ctx := context.Background()
	svc := newService(t, identity.Config{})

	if _, err := svc.PromoteToAdmin(ctx, "   "); !errors.Is(err, identity.ErrInvalidInput) {
		t.Errorf("err = %v, want ErrInvalidInput", err)
	}
}
