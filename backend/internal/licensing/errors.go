package licensing

import (
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// isNotFound reports whether err is the module-internal "row not found"
// sentinel, possibly wrapped by the store. It keeps the mapping from storage
// results to the public ErrNotFound in one place.
func isNotFound(err error) bool {
	return errors.Is(err, errRowNotFound)
}

// isCheckViolation reports whether err is a PostgreSQL check-constraint
// violation (SQLSTATE 23514). The licensing schema raises this code for
// incomplete activated terms, for a missing territory at activation and for a
// forbidden edit of an activated version.
func isCheckViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23514"
}

// isUUID reports whether s is a canonical 8-4-4-4-12 hexadecimal UUID. It is
// used to reject malformed identifiers before they reach PostgreSQL, so a
// malformed id is reported as "not found" rather than as a database error. It
// intentionally does not validate the version or variant nibbles: the goal is
// shape validation, and the module adds no dependency for this.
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

// maxReferenceLength bounds the licensor and contract reference strings; it
// matches the database CHECK constraints so validation and storage agree.
const maxReferenceLength = 200

// normalizeReference trims surrounding whitespace.
func normalizeReference(s string) string {
	return strings.TrimSpace(s)
}

// validateReference trims and validates a licensor or contract reference,
// returning the normalised value. It must be non-empty and within the length
// bound shared with the database.
func validateReference(s string) (string, error) {
	trimmed := normalizeReference(s)
	if trimmed == "" {
		return "", ErrInvalidInput
	}
	if len([]rune(trimmed)) > maxReferenceLength {
		return "", ErrInvalidInput
	}
	return trimmed, nil
}

// normalizeTerritory upper-cases and trims a country code, so "us" and " US "
// both become "US".
func normalizeTerritory(s string) string {
	return strings.ToUpper(strings.TrimSpace(s))
}

// validTerritory reports whether s is a two-letter upper-case country code in
// the shape the database enforces. Whether the code is actually assigned is not
// checked: this is shape validation, not a country registry.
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

// normalizeTerritories trims, upper-cases and de-duplicates a list of country
// codes, preserving first-seen order. The returned slice is always non-nil when
// the input is non-empty.
func normalizeTerritories(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		code := normalizeTerritory(raw)
		if _, ok := seen[code]; ok {
			continue
		}
		seen[code] = struct{}{}
		out = append(out, code)
	}
	return out
}
