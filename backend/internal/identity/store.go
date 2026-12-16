package identity

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// uniqueViolation is the PostgreSQL SQLSTATE for a unique constraint or index
// violation.
const uniqueViolation = "23505"

// store holds the SQL queries owned by the identity module. It is unexported
// so that other modules cannot bypass the Service and reach the tables
// directly.
type store struct {
	pool *pgxpool.Pool
}

func newStore(pool *pgxpool.Pool) *store {
	return &store{pool: pool}
}

const accountsColumns = `id, email, role, password_hash, created_at, updated_at`

// createAccountWithSession creates a new account and its first session inside a
// single transaction, so registration is atomic: either both rows exist or
// neither does. A unique-violation on the account email returns ErrEmailTaken
// and leaves no rows behind. The transaction is rolled back on any error.
func (s *store) createAccountWithSession(
	ctx context.Context,
	email, passwordHash, tokenHash string,
	expiresAt time.Time,
) (Account, Session, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Account{}, Session{}, fmt.Errorf("begin register transaction: %w", err)
	}
	// Rollback is a no-op after a successful Commit, so it is safe to defer.
	defer func() { _ = tx.Rollback(ctx) }()

	const accountQ = `
INSERT INTO accounts (email, password_hash)
VALUES ($1, $2)
RETURNING ` + accountsColumns

	var (
		acc  Account
		role string
		hash string
	)
	err = tx.QueryRow(ctx, accountQ, email, passwordHash).
		Scan(&acc.ID, &acc.Email, &role, &hash, &acc.CreatedAt, &acc.UpdatedAt)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
			return Account{}, Session{}, ErrEmailTaken
		}
		return Account{}, Session{}, fmt.Errorf("create account: %w", err)
	}
	acc.Role = Role(role)

	const sessionQ = `
INSERT INTO sessions (account_id, token_hash, expires_at)
VALUES ($1, $2, $3)
RETURNING id, account_id, created_at, expires_at, last_used_at, revoked_at`

	var sess Session
	err = tx.QueryRow(ctx, sessionQ, acc.ID, tokenHash, expiresAt).
		Scan(&sess.ID, &sess.AccountID, &sess.CreatedAt, &sess.ExpiresAt, &sess.LastUsedAt, &sess.RevokedAt)
	if err != nil {
		return Account{}, Session{}, fmt.Errorf("create session: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return Account{}, Session{}, fmt.Errorf("commit register transaction: %w", err)
	}
	return acc, sess, nil
}

// findAccountByEmail returns the account and its password hash for the given
// normalised email, or errAccountNotFound.
func (s *store) findAccountByEmail(ctx context.Context, email string) (Account, string, error) {
	const q = `
SELECT ` + accountsColumns + `
FROM accounts
WHERE lower(email) = $1`

	var (
		acc  Account
		role string
		hash string
	)
	err := s.pool.QueryRow(ctx, q, email).
		Scan(&acc.ID, &acc.Email, &role, &hash, &acc.CreatedAt, &acc.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Account{}, "", errAccountNotFound
	}
	if err != nil {
		return Account{}, "", fmt.Errorf("find account by email: %w", err)
	}
	acc.Role = Role(role)
	return acc, hash, nil
}

// getAccount returns the account with the given id, or errAccountNotFound.
func (s *store) getAccount(ctx context.Context, id string) (Account, error) {
	const q = `
SELECT ` + accountsColumns + `
FROM accounts
WHERE id = $1`

	var (
		acc  Account
		role string
		hash string
	)
	err := s.pool.QueryRow(ctx, q, id).
		Scan(&acc.ID, &acc.Email, &role, &hash, &acc.CreatedAt, &acc.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Account{}, errAccountNotFound
	}
	if err != nil {
		return Account{}, fmt.Errorf("get account: %w", err)
	}
	acc.Role = Role(role)
	return acc, nil
}

// createSession stores a new session for the account and returns it.
func (s *store) createSession(ctx context.Context, accountID, tokenHash string, expiresAt time.Time) (Session, error) {
	const q = `
INSERT INTO sessions (account_id, token_hash, expires_at)
VALUES ($1, $2, $3)
RETURNING id, account_id, created_at, expires_at, last_used_at, revoked_at`

	var sess Session
	err := s.pool.QueryRow(ctx, q, accountID, tokenHash, expiresAt).
		Scan(&sess.ID, &sess.AccountID, &sess.CreatedAt, &sess.ExpiresAt, &sess.LastUsedAt, &sess.RevokedAt)
	if err != nil {
		return Session{}, fmt.Errorf("create session: %w", err)
	}
	return sess, nil
}

// findActiveSessionByToken returns the session and its account for a token
// hash, only if the session is neither revoked nor expired. Otherwise it
// returns errSessionNotFound.
func (s *store) findActiveSessionByToken(ctx context.Context, tokenHash string) (Session, Account, error) {
	const q = `
SELECT s.id, s.account_id, s.created_at, s.expires_at, s.last_used_at, s.revoked_at,
       a.id, a.email, a.role, a.created_at, a.updated_at
FROM sessions s
JOIN accounts a ON a.id = s.account_id
WHERE s.token_hash = $1
  AND s.revoked_at IS NULL
  AND s.expires_at > now()`

	var (
		sess Session
		acc  Account
		role string
	)
	err := s.pool.QueryRow(ctx, q, tokenHash).Scan(
		&sess.ID, &sess.AccountID, &sess.CreatedAt, &sess.ExpiresAt, &sess.LastUsedAt, &sess.RevokedAt,
		&acc.ID, &acc.Email, &role, &acc.CreatedAt, &acc.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, Account{}, errSessionNotFound
	}
	if err != nil {
		return Session{}, Account{}, fmt.Errorf("find session by token: %w", err)
	}
	acc.Role = Role(role)
	return sess, acc, nil
}

// touchSession updates last_used_at for the given session.
func (s *store) touchSession(ctx context.Context, sessionID string, at time.Time) error {
	const q = `UPDATE sessions SET last_used_at = $2 WHERE id = $1`
	if _, err := s.pool.Exec(ctx, q, sessionID, at); err != nil {
		return fmt.Errorf("touch session: %w", err)
	}
	return nil
}

// revokeSession marks the session with the given token hash as revoked, if it
// is currently active. It is a no-op when no active session matches, so
// logout is idempotent.
func (s *store) revokeSession(ctx context.Context, tokenHash string) error {
	const q = `
UPDATE sessions
SET revoked_at = now()
WHERE token_hash = $1
  AND revoked_at IS NULL`
	if _, err := s.pool.Exec(ctx, q, tokenHash); err != nil {
		return fmt.Errorf("revoke session: %w", err)
	}
	return nil
}

// emailsByIDs returns the email of each account in ids, keyed by account id.
// Unknown ids are simply absent from the result. The order of ids does not
// matter and duplicates are harmless. It is a read-only directory lookup that
// reads nothing but the account id and email.
//
// Ids that are not well-formed UUIDs are filtered out before the query: the
// account id column is a UUID, so passing a malformed value would make the whole
// statement fail with a cast error. A malformed id cannot match an account, so
// dropping it yields the same result as "not found" while keeping a bad id from
// failing an otherwise valid lookup.
func (s *store) emailsByIDs(ctx context.Context, ids []string) (map[string]string, error) {
	valid := make([]string, 0, len(ids))
	for _, id := range ids {
		if isUUID(id) {
			valid = append(valid, id)
		}
	}
	if len(valid) == 0 {
		return map[string]string{}, nil
	}

	const q = `
SELECT id, email
FROM accounts
WHERE id = ANY($1)`

	rows, err := s.pool.Query(ctx, q, valid)
	if err != nil {
		return nil, fmt.Errorf("emails by ids: %w", err)
	}
	defer rows.Close()

	out := make(map[string]string, len(valid))
	for rows.Next() {
		var id, email string
		if err := rows.Scan(&id, &email); err != nil {
			return nil, fmt.Errorf("scan email by id: %w", err)
		}
		out[id] = email
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("emails by ids: %w", err)
	}
	return out, nil
}

// promoteToAdminByEmail promotes the account with the given (already
// normalised) email to the admin role, if it exists and is not already an
// admin. It returns whether a row was changed. It never creates an account: an
// admin must register first, so a privileged role can never be produced by the
// bootstrap alone.
func (s *store) promoteToAdminByEmail(ctx context.Context, email string) (bool, error) {
	const q = `
UPDATE accounts
SET role = 'admin', updated_at = now()
WHERE lower(email) = $1
  AND role <> 'admin'`
	tag, err := s.pool.Exec(ctx, q, email)
	if err != nil {
		return false, fmt.Errorf("promote account to admin: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}
