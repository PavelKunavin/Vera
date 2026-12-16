// Package migrations exposes the SQL migration files from backend/migrations
// as an embedded filesystem.
//
// The files are embedded into the binary so the server does not depend on the
// working directory or on migration files being shipped alongside it. The
// migration runner in internal/platform/migration reads this filesystem.
package migrations

import (
	"embed"
	"io/fs"
	"strings"
)

// FS contains every SQL migration file in this directory.
//
//go:embed *.sql
var FS embed.FS

// Count returns the number of up migrations embedded in the binary. Tests use it
// to assert that every migration was applied without hardcoding a version total,
// so adding a migration does not require editing the assertion.
func Count() int {
	entries, err := fs.ReadDir(FS, ".")
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".up.sql") {
			n++
		}
	}
	return n
}
