package viewing

import (
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// PostgreSQL SQLSTATE codes the viewing store translates. They are compared on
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
// violation. Viewing raises this code for an illegal status transition, for a
// forbidden edit of an immutable session field, for changing a frozen payment
// link, for a forbidden participant edit and for exceeding the viewer limit.
func isCheckViolation(err error) bool {
	return pgErrorCode(err) == checkViolation
}

// isUniqueViolation reports whether err is a unique-constraint violation. The
// viewing store uses it to detect a concurrent active participation insert.
func isUniqueViolation(err error) bool {
	return pgErrorCode(err) == uniqueViolation
}

// isForeignKeyViolation reports whether err is a foreign-key violation. The
// store uses it to report an unknown organiser or participant account.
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

// normalizeTerritory trims and upper-cases a territory code, so " us " and
// "US" both become "US".
func normalizeTerritory(s string) string {
	return strings.ToUpper(strings.TrimSpace(s))
}

// validTerritory reports whether s is a two-letter upper-case territory code in
// the shape the database and licensing enforce. Whether the code is an actually
// assigned country is not checked: this is shape validation, not a registry.
func validTerritory(s string) bool {
	if len(s) != 2 {
		return false
	}
	for i := 0; i < 2; i++ {
		if s[i] < 'A' || s[i] > 'Z' {
			return false
		}
	}
	return true
}
