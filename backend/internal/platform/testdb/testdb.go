// Package testdb locates and opens the PostgreSQL database used by
// integration tests.
//
// Integration tests are skipped unless VERA_TEST_DATABASE_URL is set. This
// keeps `go test ./...` green on machines without PostgreSQL while still
// exercising the real database where it is available, for example in Termux:
//
//	export VERA_TEST_DATABASE_URL='postgres://user:pass@127.0.0.1:5432/vera_test?sslmode=disable'
//	go test ./...
//
// Tests are expected to clean up after themselves; this package deliberately
// does not truncate or drop anything, because the database may be shared.
package testdb

import (
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// EnvVar is the environment variable holding the integration test DSN.
const EnvVar = "VERA_TEST_DATABASE_URL"

// Database bundles a pool opened for integration tests.
type Database struct {
	Pool   *pgxpool.Pool
	Schema string
}

// URL returns the configured integration test DSN and whether it was set.
func URL() (string, bool) {
	v := os.Getenv(EnvVar)
	return v, v != ""
}

// Require skips the test when no test database is configured, otherwise it
// returns the DSN.
func Require(t *testing.T) string {
	t.Helper()
	dsn, ok := URL()
	if !ok {
		t.Skipf("integration test skipped: set %s to run it", EnvVar)
	}
	return dsn
}
