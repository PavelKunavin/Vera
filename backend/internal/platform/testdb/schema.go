package testdb

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/platform/database"
)

// OpenIsolated creates a fresh PostgreSQL schema and returns a pool whose
// search_path is limited to that schema. Tests can then create tables and run
// migrations without touching anything else in the shared database.
//
// The schema is dropped when the test finishes. The test is skipped when
// VERA_TEST_DATABASE_URL is unset.
func OpenIsolated(ctx context.Context, t *testing.T) Database {
	t.Helper()

	baseDSN := Require(t)

	admin, err := database.OpenDSN(ctx, baseDSN, 5*time.Second, 4, 0)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(admin.Close)

	schema := fmt.Sprintf("vera_test_%d", time.Now().UnixNano())

	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+quoteIdent(schema)); err != nil {
		t.Fatalf("create test schema: %v", err)
	}
	t.Cleanup(func() {
		dropCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := admin.Exec(dropCtx, "DROP SCHEMA "+quoteIdent(schema)+" CASCADE"); err != nil {
			t.Logf("drop test schema %s: %v", schema, err)
		}
	})

	scopedDSN, err := withSearchPath(baseDSN, schema)
	if err != nil {
		t.Fatalf("build scoped DSN: %v", err)
	}

	pool, err := database.OpenDSN(ctx, scopedDSN, 5*time.Second, 4, 0)
	if err != nil {
		t.Fatalf("open scoped test database: %v", err)
	}
	t.Cleanup(pool.Close)

	return Database{Pool: pool, Schema: schema}
}

// withSearchPath adds a search_path option to a PostgreSQL DSN so that all
// objects created through it live in the given schema.
func withSearchPath(dsn, schema string) (string, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return "", fmt.Errorf("parse DSN: %w", err)
	}
	q := u.Query()
	q.Set("options", "-csearch_path="+schema)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func quoteIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}
