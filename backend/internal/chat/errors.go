package chat

import (
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
)

// Sentinel errors returned by the Service. HTTP handlers map them to stable
// status codes. ErrNotFound deliberately covers both "no such room" and "you
// are not a member", so a non-member cannot learn that a room exists, matching
// the cinemaroom module's own behaviour.
var (
	// ErrNotFound is returned when a room does not exist or the caller is not
	// a member of it.
	ErrNotFound = errors.New("chat: room not found")

	// ErrInvalidInput is returned when a caller supplies an invalid argument,
	// such as a malformed room id, a malformed or missing idempotency key, an
	// empty message, a message of only whitespace, an over-long message, text
	// that is not valid UTF-8, or a malformed cursor.
	ErrInvalidInput = errors.New("chat: invalid input")

	// ErrIdempotencyConflict is returned when a send reuses an idempotency key
	// already used by the same sender in the same room for a different
	// message.
	ErrIdempotencyConflict = errors.New("chat: idempotency key reused with different content")
)

// Internal errors used to translate storage results. They are wrapped, never
// returned to callers and never leak.
var (
	errRowNotFound      = errors.New("chat: row not found")
	errIdempotencyClash = errors.New("chat: idempotency key reused with different content")
)

// PostgreSQL SQLSTATE codes the chat store translates, compared on the
// pgconn.PgError rather than on the driver message so the mapping stays stable.
const (
	uniqueViolation     = "23505"
	checkViolation      = "23514"
	foreignKeyViolation = "23503"
)

// isNotFound reports whether err is the module-internal "row not found"
// sentinel, possibly wrapped by the store.
func isNotFound(err error) bool {
	return errors.Is(err, errRowNotFound)
}

// pgErrorCode returns the SQLSTATE code of err when it is a PostgreSQL error,
// otherwise the empty string.
func pgErrorCode(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

// isUniqueViolation reports whether err is a unique-constraint violation. The
// chat store uses it to detect a concurrent send with the same idempotency key.
func isUniqueViolation(err error) bool {
	return pgErrorCode(err) == uniqueViolation
}

// isCheckViolation reports whether err is a PostgreSQL check-constraint
// violation. Chat raises this code for a forbidden edit or delete of an
// immutable message.
func isCheckViolation(err error) bool {
	return pgErrorCode(err) == checkViolation
}

// isForeignKeyViolation reports whether err is a foreign-key violation. The
// store uses it to report an unknown sender account.
func isForeignKeyViolation(err error) bool {
	return pgErrorCode(err) == foreignKeyViolation
}

// isUUID reports whether s is a canonical 8-4-4-4-12 hexadecimal UUID. It is
// used to reject malformed identifiers before they reach PostgreSQL, so a
// malformed id is reported as "not found" or "invalid" rather than as a
// database error. It does not validate the version or variant nibbles: the goal
// is shape validation, and the module adds no dependency for this.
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

// validateContent validates message text and returns it unchanged. It rejects a
// message that is empty or only whitespace, is over the character limit, or is
// not valid UTF-8. The text is stored as sent (not trimmed) so formatting is
// preserved; only the presence of a non-whitespace character is required.
func validateContent(content string) (string, error) {
	if !utf8.ValidString(content) {
		return "", ErrInvalidInput
	}
	if strings.TrimSpace(content) == "" {
		return "", ErrInvalidInput
	}
	if utf8.RuneCountInString(content) > maxMessageLength {
		return "", ErrInvalidInput
	}
	return content, nil
}
