// Package identity implements the Vera identity module: account registration,
// authentication and session management.
//
// The module owns the accounts and sessions tables. It exposes a small public
// surface (Service, Config, Account, Session and the sentinel errors) while
// its SQL and password/token internals stay private to the package. Other
// modules must go through this public surface rather than touching the tables
// directly.
package identity

import (
	"errors"
	"strings"
	"time"
)

// Sentinel errors returned by the Service. HTTP handlers map them to stable
// status codes; they deliberately do not leak account existence or internals.
var (
	// ErrEmailTaken is returned when registering an email that already
	// exists (case-insensitively).
	ErrEmailTaken = errors.New("identity: email already registered")

	// ErrInvalidCredentials is returned for both an unknown email and a wrong
	// password, so callers cannot distinguish the two.
	ErrInvalidCredentials = errors.New("identity: invalid credentials")

	// ErrInvalidToken is returned when a session token is missing, unknown,
	// expired or revoked.
	ErrInvalidToken = errors.New("identity: invalid or expired session")

	// ErrInvalidInput is returned when a caller supplies an invalid argument,
	// such as an empty email to the admin bootstrap.
	ErrInvalidInput = errors.New("identity: invalid input")
)

// Internal errors used to translate database results. They are wrapped, never
// returned to clients, and never leak through the public API.
var (
	errAccountNotFound = errors.New("identity: account not found")
	errSessionNotFound = errors.New("identity: session not found")
)

// Role is an account's broad permission level across Vera. The set is
// deliberately tiny for the first version and extensible by extending this
// type and the accounts_role_valid constraint together.
type Role string

const (
	// RoleUser is an ordinary account. It is the default for every account,
	// so a registration or an account created before roles existed is an
	// ordinary user.
	RoleUser Role = "user"

	// RoleAdmin is an account allowed to perform administrative operations
	// (for example managing the content catalog). It is never granted by a
	// public request; see the Service's admin bootstrap.
	RoleAdmin Role = "admin"
)

// Valid reports whether r is a known account role.
func (r Role) Valid() bool {
	return r == RoleUser || r == RoleAdmin
}

// Account is a registered user. It never carries the password hash.
type Account struct {
	ID        string
	Email     string
	Role      Role
	CreatedAt time.Time
	UpdatedAt time.Time
}

// IsAdmin reports whether the account has the administrator role.
func (a Account) IsAdmin() bool {
	return a.Role == RoleAdmin
}

// Session is a server-side authenticated session. The raw token is never part
// of it; only its hash is stored in the database.
type Session struct {
	ID         string
	AccountID  string
	CreatedAt  time.Time
	ExpiresAt  time.Time
	LastUsedAt time.Time
	RevokedAt  *time.Time
}

// AuthenticatedSession is the result of a successful registration or login:
// the account plus the raw session token, which the client receives once.
type AuthenticatedSession struct {
	Account   Account
	Token     string
	ExpiresAt time.Time
}

// Config holds the tunable identity settings. Zero values fall back to
// defaults in NewService.
type Config struct {
	// SessionTTL is how long a newly issued session remains valid.
	SessionTTL time.Duration

	// SessionTouchInterval is the minimum delay between updates of a
	// session's last_used_at, so that not every authenticated request writes
	// to the database.
	SessionTouchInterval time.Duration

	// MaxConcurrentHashes bounds how many password hashes can be computed at
	// once, protecting the limited memory of the target device from
	// unbounded concurrent requests.
	MaxConcurrentHashes int
}

// Defaults applied when a Config field is left at its zero value.
const (
	DefaultSessionTTL           = 30 * 24 * time.Hour
	DefaultSessionTouchInterval = 5 * time.Minute
	DefaultMaxConcurrentHashes  = 2
)

// normalizeEmail lower-cases and trims an email so that it matches the
// case-insensitive uniqueness rule of the accounts table.
func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// isUUID reports whether s is a canonical 8-4-4-4-12 hexadecimal UUID. It is
// used to reject malformed identifiers before they reach PostgreSQL, so a
// malformed value is never sent as a malformed uuid cast. It does not validate
// the version or variant nibbles: the goal is shape validation, and the module
// adds no dependency for this.
func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < 36; i++ {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !isHexDigit(c) {
				return false
			}
		}
	}
	return true
}

func isHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') ||
		(c >= 'a' && c <= 'f') ||
		(c >= 'A' && c <= 'F')
}
