package billing

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// PostgreSQL SQLSTATE codes the billing store translates. They are compared on
// the pgconn.PgError rather than on the driver error message, so the mapping
// stays stable.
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

// isCheckViolation reports whether err is a PostgreSQL check-constraint
// violation. Billing raises this code for an illegal status transition, for a
// forbidden edit of an immutable payment field and for editing or deleting a
// payment attempt.
func isCheckViolation(err error) bool {
	return pgErrorCode(err) == checkViolation
}

// isUniqueViolation reports whether err is a unique-constraint violation. The
// billing store uses it to detect a concurrent idempotency insert.
func isUniqueViolation(err error) bool {
	return pgErrorCode(err) == uniqueViolation
}

// isForeignKeyViolation reports whether err is a foreign-key violation. The
// store uses it to report an unknown payer for creation.
func isForeignKeyViolation(err error) bool {
	return pgErrorCode(err) == foreignKeyViolation
}

// isUUID reports whether s is a canonical 8-4-4-4-12 hexadecimal UUID. It is
// used to reject malformed identifiers before they reach PostgreSQL, so a
// malformed id is reported as "not found" rather than as a database error. It
// does not validate the version or variant nibbles: the goal is shape
// validation, and the module adds no dependency for this.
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

// maxIdempotencyKeyLength bounds idempotency keys; it matches the database
// CHECK constraint so validation and storage agree.
const maxIdempotencyKeyLength = 200

// maxFailureReasonLength bounds the free-form failure reason stored on a failed
// attempt. It is generous but finite, so a caller cannot store unbounded text.
const maxFailureReasonLength = 500

// validateIdempotencyKey trims and validates an idempotency key. It must be
// non-empty and within the length bound shared with the database.
func validateIdempotencyKey(key string) (string, error) {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" || len(trimmed) > maxIdempotencyKeyLength {
		return "", ErrInvalidInput
	}
	return trimmed, nil
}

// normalizeCurrency trims and upper-cases a currency code, so "usd" and " USD "
// both become "USD".
func normalizeCurrency(s string) string {
	return strings.ToUpper(strings.TrimSpace(s))
}

// validCurrency reports whether s is a three-letter upper-case currency code in
// the shape the database enforces. Whether the code is actually assigned is not
// checked: this is shape validation, not a currency registry.
func validCurrency(s string) bool {
	if len(s) != 3 {
		return false
	}
	for i := 0; i < 3; i++ {
		if s[i] < 'A' || s[i] > 'Z' {
			return false
		}
	}
	return true
}

// normalizeFailureReason trims a failure reason and returns it as a pointer, or
// nil when it is empty after trimming. A non-empty reason beyond the length
// bound is rejected.
func normalizeFailureReason(s string) (*string, error) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil, nil
	}
	if len([]rune(trimmed)) > maxFailureReasonLength {
		return nil, ErrInvalidInput
	}
	return &trimmed, nil
}

// canonicalRequestHash computes a stable hash of a request's identifying
// parameters. It is stored with an idempotency record so that reusing a key
// with different parameters can be detected as a conflict. The hash is over a
// canonical JSON encoding of the values, which is deterministic for the simple
// types used here.
func canonicalRequestHash(v any) string {
	encoded, err := json.Marshal(v)
	if err != nil {
		// The values are simple scalars; marshalling cannot fail. If it ever
		// did, an unusable hash would be safer than a panic, and the empty
		// string never equals a real hash, so a conflict is still detected.
		return ""
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}
