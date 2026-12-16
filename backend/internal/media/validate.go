package media

import (
	"path/filepath"
	"strings"
)

// Allowed content types per kind. The declared type must be in the allowlist for
// the kind; a caller cannot store an arbitrary type. The set is deliberately
// small and covers the formats the app actually produces or plays.
//
// Note: the declared type is the *declared* type. It is not treated as proof of
// the bytes' real format (that would require a content sniff, which is a later
// concern); it is stored so the asset is served with a sane, allow-listed
// Content-Type and so a poster and a video can never be confused. Uploaded files
// are never executed, only served as bytes.
var allowedTypes = map[Kind]map[string]bool{
	KindPoster: {
		"image/jpeg": true,
		"image/png":  true,
		"image/webp": true,
	},
	KindVideo: {
		"video/mp4":        true,
		"video/webm":       true,
		"video/quicktime":  true,
		"video/x-matroska": true,
	},
}

// normalizeContentType lower-cases a declared media type and strips any
// parameters (for example a "; charset=..." suffix), so "Image/PNG" and
// "image/png;charset=binary" both normalise to the bare type the allowlist
// holds.
func normalizeContentType(raw string) string {
	value := strings.TrimSpace(raw)
	if i := strings.IndexByte(value, ';'); i >= 0 {
		value = value[:i]
	}
	return strings.ToLower(strings.TrimSpace(value))
}

// typeAllowed reports whether the normalised type is allowed for the kind.
func typeAllowed(kind Kind, normalized string) bool {
	allowed, ok := allowedTypes[kind]
	if !ok {
		return false
	}
	return allowed[normalized]
}

// sanitizeFilename reduces an uploader-supplied file name to a safe base name:
// it strips any directory component (so "../x" or "a/b" cannot carry a path) and
// bounds the length. It never returns a path separator. An empty result is
// treated as invalid by the caller.
func sanitizeFilename(name string) string {
	// Normalise backslashes too, since a client may send a Windows-style name.
	name = strings.ReplaceAll(name, "\\", "/")
	base := filepath.Base(name)
	base = strings.TrimSpace(base)
	if base == "." || base == ".." {
		return ""
	}
	if len([]rune(base)) > maxFilenameLength {
		base = string([]rune(base)[:maxFilenameLength])
	}
	return base
}
