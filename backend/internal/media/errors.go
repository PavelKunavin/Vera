package media

import (
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// PostgreSQL SQLSTATE codes the media store translates. They are compared on the
// pgconn.PgError rather than on the driver error message, so the mapping stays
// stable.
const (
	uniqueViolation     = "23505"
	checkViolation      = "23514"
	foreignKeyViolation = "23503"
)

// Internal errors used to translate storage results. They are wrapped, never
// returned to callers and never leak through the public API.
var (
	// errAlreadyExists is raised when an asset for the content+kind already
	// exists (the partial unique index). The service turns it into a conflict
	// for a non-replacing upload.
	errAlreadyExists = errors.New("media: asset already exists for content and kind")

	// errUnknownReference is raised when a foreign key (content or account)
	// does not exist. The HTTP adapter validates these before the call, so this
	// is a defensive translation.
	errUnknownReference = errors.New("media: referenced content or account does not exist")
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

// isUniqueViolation reports whether err is a unique-constraint violation.
func isUniqueViolation(err error) bool {
	return pgErrorCode(err) == uniqueViolation
}

// isForeignKeyViolation reports whether err is a foreign-key violation.
func isForeignKeyViolation(err error) bool {
	return pgErrorCode(err) == foreignKeyViolation
}

// isUUID reports whether s is a canonical 8-4-4-4-12 hexadecimal UUID. It is
// used to reject malformed identifiers before they reach PostgreSQL. It is
// deliberately a plain shape check; the module adds no dependency for this.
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

// trimUUID trims surrounding whitespace from an identifier before validating
// it, so a caller is not rejected for an incidental space.
func trimUUID(s string) string {
	return strings.TrimSpace(s)
}
