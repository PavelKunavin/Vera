package migration_test

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/PavelKunavin/Vera/backend/internal/platform/migration"
	"github.com/PavelKunavin/Vera/backend/internal/platform/testdb"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// countApplied reports how many rows the schema_migrations table has.
func countApplied(t *testing.T, ctx context.Context, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM schema_migrations").Scan(&n); err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	return n
}

func TestRunnerAppliesMigrationsOnce(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db := testdb.OpenIsolated(ctx, t)
	fsys := fstest.MapFS{
		"000001_first.up.sql":  {Data: []byte("CREATE TABLE first (id int PRIMARY KEY);")},
		"000002_second.up.sql": {Data: []byte("CREATE TABLE second (id int PRIMARY KEY);")},
	}

	runner := migration.New(db.Pool, fsys, discardLogger())

	applied, err := runner.Run(ctx)
	if err != nil {
		t.Fatalf("first Run: %v", err)
	}
	if len(applied) != 2 {
		t.Fatalf("first Run applied %d migrations, want 2", len(applied))
	}
	if got := countApplied(t, ctx, db.Pool); got != 2 {
		t.Fatalf("schema_migrations has %d rows, want 2", got)
	}

	// Re-running must apply nothing.
	applied, err = runner.Run(ctx)
	if err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if len(applied) != 0 {
		t.Fatalf("second Run applied %d migrations, want 0", len(applied))
	}
	if got := countApplied(t, ctx, db.Pool); got != 2 {
		t.Fatalf("schema_migrations has %d rows after re-run, want 2", got)
	}
}

func TestRunnerRollsBackFailedMigration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db := testdb.OpenIsolated(ctx, t)
	fsys := fstest.MapFS{
		// The first statement is valid, the second is not. The whole
		// migration must roll back, leaving no table and no record.
		"000001_broken.up.sql": {Data: []byte(
			"CREATE TABLE transient (id int PRIMARY KEY);\nTHIS IS NOT SQL;",
		)},
	}

	runner := migration.New(db.Pool, fsys, discardLogger())

	if _, err := runner.Run(ctx); err == nil {
		t.Fatal("Run succeeded on a broken migration, want error")
	}

	var exists bool
	if err := db.Pool.QueryRow(ctx,
		"SELECT to_regclass('transient') IS NOT NULL",
	).Scan(&exists); err != nil {
		t.Fatalf("check transient table: %v", err)
	}
	if exists {
		t.Error("transient table exists after failed migration, want rollback")
	}
	if got := countApplied(t, ctx, db.Pool); got != 0 {
		t.Errorf("schema_migrations has %d rows after failed migration, want 0", got)
	}
}

func TestRunnerOrdersMigrations(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db := testdb.OpenIsolated(ctx, t)
	// 000002 depends on the table created by 000001; if order were wrong
	// the run would fail.
	fsys := fstest.MapFS{
		"000002_insert.up.sql": {Data: []byte("INSERT INTO ordered (id) VALUES (1);")},
		"000001_table.up.sql":  {Data: []byte("CREATE TABLE ordered (id int PRIMARY KEY);")},
	}

	runner := migration.New(db.Pool, fsys, discardLogger())
	if _, err := runner.Run(ctx); err != nil {
		t.Fatalf("Run: %v", err)
	}

	var id int
	if err := db.Pool.QueryRow(ctx, "SELECT id FROM ordered").Scan(&id); err != nil {
		t.Fatalf("read ordered row: %v", err)
	}
	if id != 1 {
		t.Errorf("id = %d, want 1", id)
	}
}
