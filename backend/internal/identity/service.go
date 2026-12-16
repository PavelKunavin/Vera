package identity

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Service implements the identity use cases: registration, login, session
// validation, logout and profile lookup. Its dependencies are injected
// explicitly and it holds no global state.
type Service struct {
	store  *store
	logger *slog.Logger

	sessionTTL           time.Duration
	sessionTouchInterval time.Duration

	// hashSem bounds concurrent password hashing so a burst of requests
	// cannot exhaust the device's limited memory.
	hashSem chan struct{}
}

// NewService builds the identity service on top of the given pool. Zero
// Config fields fall back to the documented defaults.
func NewService(pool *pgxpool.Pool, cfg Config, logger *slog.Logger) *Service {
	if cfg.SessionTTL <= 0 {
		cfg.SessionTTL = DefaultSessionTTL
	}
	if cfg.SessionTouchInterval <= 0 {
		cfg.SessionTouchInterval = DefaultSessionTouchInterval
	}
	if cfg.MaxConcurrentHashes <= 0 {
		cfg.MaxConcurrentHashes = DefaultMaxConcurrentHashes
	}

	return &Service{
		store:                newStore(pool),
		logger:               logger,
		sessionTTL:           cfg.SessionTTL,
		sessionTouchInterval: cfg.SessionTouchInterval,
		hashSem:              make(chan struct{}, cfg.MaxConcurrentHashes),
	}
}

// Register creates a new account for the given email and password and issues a
// session. The email is normalised (lower-cased) before storage, and duplicate
// registration returns ErrEmailTaken.
//
// Account and session are written in a single database transaction, so a
// failure after the account row was inserted cannot leave a half-created
// account that would block a later retry. The session token is generated
// before the transaction begins; only its hash is stored.
func (s *Service) Register(ctx context.Context, email, password string) (AuthenticatedSession, error) {
	normalized := normalizeEmail(email)

	passwordHash, err := s.hashPasswordGuarded(ctx, password)
	if err != nil {
		return AuthenticatedSession{}, err
	}

	token, tokenHash, err := newSessionToken()
	if err != nil {
		return AuthenticatedSession{}, err
	}
	expiresAt := time.Now().Add(s.sessionTTL)

	acc, _, err := s.store.createAccountWithSession(ctx, normalized, passwordHash, tokenHash, expiresAt)
	if err != nil {
		// ErrEmailTaken passes through unchanged; other errors are already
		// wrapped. On any error the transaction is rolled back, so no
		// account row survives.
		return AuthenticatedSession{}, err
	}

	return AuthenticatedSession{
		Account:   acc,
		Token:     token,
		ExpiresAt: expiresAt,
	}, nil
}

// Login verifies credentials and issues a new session. Both an unknown email
// and a wrong password return ErrInvalidCredentials, and the password hash is
// computed even for unknown accounts so timing does not reveal existence.
func (s *Service) Login(ctx context.Context, email, password string) (AuthenticatedSession, error) {
	normalized := normalizeEmail(email)

	acc, storedHash, err := s.store.findAccountByEmail(ctx, normalized)
	if err != nil {
		if errors.Is(err, errAccountNotFound) {
			// Perform a dummy verification to keep timing comparable with
			// the real path, then return the same error as a wrong password.
			s.dummyVerify(ctx, password)
			return AuthenticatedSession{}, ErrInvalidCredentials
		}
		return AuthenticatedSession{}, err
	}

	ok, err := s.verifyPasswordGuarded(ctx, password, storedHash)
	if err != nil {
		return AuthenticatedSession{}, err
	}
	if !ok {
		return AuthenticatedSession{}, ErrInvalidCredentials
	}

	return s.issueSession(ctx, acc)
}

// Authenticate validates a raw session token and returns the session's
// account. Invalid, expired and revoked tokens all yield ErrInvalidToken. It
// also refreshes last_used_at, but at most once per SessionTouchInterval.
func (s *Service) Authenticate(ctx context.Context, token string) (Account, error) {
	if token == "" {
		return Account{}, ErrInvalidToken
	}

	sess, acc, err := s.store.findActiveSessionByToken(ctx, hashTokenString(token))
	if err != nil {
		if errors.Is(err, errSessionNotFound) {
			return Account{}, ErrInvalidToken
		}
		return Account{}, err
	}

	s.maybeTouch(ctx, sess)
	return acc, nil
}

// Logout revokes the session identified by the raw token. It is idempotent:
// revoking an already-unknown or already-revoked token is not an error.
func (s *Service) Logout(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	return s.store.revokeSession(ctx, hashTokenString(token))
}

// EmailsByIDs returns the email address of each account in ids, keyed by
// account id. An id with no account is omitted from the result rather than
// failing the whole lookup: the caller (for example a room's member list) still
// wants the members it can resolve. It is a read-only directory lookup that
// exposes no other account data and no password material. The query is issued
// with the caller's context and never mutates anything.
func (s *Service) EmailsByIDs(ctx context.Context, ids []string) (map[string]string, error) {
	if len(ids) == 0 {
		return map[string]string{}, nil
	}
	emails, err := s.store.emailsByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	return emails, nil
}

// PromoteToAdmin grants the admin role to the account with the given email, if
// it exists. It is the trusted, out-of-band way an administrator is created:
// it is called from configuration/bootstrap at startup (and could be exposed to
// an operator command), never from a public request. An account must already
// exist, so this cannot create a privileged account on its own; an unknown
// email is a no-op and does not create anything. It is idempotent. The returned
// bool reports whether a change was made.
func (s *Service) PromoteToAdmin(ctx context.Context, email string) (bool, error) {
	normalized := normalizeEmail(email)
	if normalized == "" {
		return false, ErrInvalidInput
	}
	changed, err := s.store.promoteToAdminByEmail(ctx, normalized)
	if err != nil {
		return false, err
	}
	if changed {
		s.logger.InfoContext(ctx, "account promoted to admin", "email", normalized)
	}
	return changed, nil
}

// issueSession creates a session row and returns the account with the raw
// token, which the client receives exactly once.
func (s *Service) issueSession(ctx context.Context, acc Account) (AuthenticatedSession, error) {
	token, tokenHash, err := newSessionToken()
	if err != nil {
		return AuthenticatedSession{}, err
	}

	expiresAt := time.Now().Add(s.sessionTTL)
	if _, err := s.store.createSession(ctx, acc.ID, tokenHash, expiresAt); err != nil {
		return AuthenticatedSession{}, err
	}

	return AuthenticatedSession{
		Account:   acc,
		Token:     token,
		ExpiresAt: expiresAt,
	}, nil
}

// maybeTouch updates a session's last_used_at only if enough time has passed
// since it was last recorded, avoiding a database write on every request.
func (s *Service) maybeTouch(ctx context.Context, sess Session) {
	if time.Since(sess.LastUsedAt) < s.sessionTouchInterval {
		return
	}
	if err := s.store.touchSession(ctx, sess.ID, time.Now()); err != nil {
		// A failed bookkeeping update must not fail an otherwise valid
		// request; log and continue.
		s.logger.WarnContext(ctx, "refresh session last_used_at", "error", err)
	}
}

// hashPasswordGuarded hashes a password while respecting the concurrency limit.
func (s *Service) hashPasswordGuarded(ctx context.Context, password string) (string, error) {
	release, err := s.acquireHashSlot(ctx)
	if err != nil {
		return "", err
	}
	defer release()
	return hashPassword(password)
}

// verifyPasswordGuarded verifies a password while respecting the concurrency
// limit.
func (s *Service) verifyPasswordGuarded(ctx context.Context, password, encoded string) (bool, error) {
	release, err := s.acquireHashSlot(ctx)
	if err != nil {
		return false, err
	}
	defer release()
	return verifyPassword(password, encoded)
}

// dummyVerify runs a verification against a constant throwaway hash so the
// unknown-email path costs roughly the same as a real verification.
func (s *Service) dummyVerify(ctx context.Context, password string) {
	release, err := s.acquireHashSlot(ctx)
	if err != nil {
		return
	}
	defer release()
	_, _ = verifyPassword(password, dummyPasswordHash)
}

// acquireHashSlot blocks until a hashing slot is free or the context is done,
// returning a release function on success.
func (s *Service) acquireHashSlot(ctx context.Context) (func(), error) {
	select {
	case s.hashSem <- struct{}{}:
		return func() { <-s.hashSem }, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("wait for hashing slot: %w", ctx.Err())
	}
}

// dummyPasswordHash is a syntactically valid Argon2id hash used only to keep
// login timing comparable for unknown emails. It corresponds to no real
// password.
const dummyPasswordHash = "$argon2id$v=19$m=32768,t=2,p=1$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
