package catalog

import "errors"

// isNotFound reports whether err is the module-internal "row not found"
// sentinel, possibly wrapped by the store. It keeps the mapping from storage
// results to the public ErrNotFound in one place.
func isNotFound(err error) bool {
	return errors.Is(err, errRowNotFound)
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
