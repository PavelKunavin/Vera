// Package migration applies versioned SQL migrations to PostgreSQL.
//
// It is intentionally small: migrations are plain .up.sql files embedded in
// the binary, applied in order, each inside its own transaction, and recorded
// in a schema_migrations table. There are no down migrations, generators or CLI
// commands, because the current stage does not need them.
//
// Concurrent runs are serialised with a PostgreSQL advisory lock, so two
// processes starting at the same time cannot apply the same migration twice.
package migration

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// advisoryLockKey is a fixed key that identifies the Vera migration lock.
// Any process applying Vera migrations uses the same value, so they exclude
// each other via pg_advisory_lock.
const advisoryLockKey int64 = 7250625601

const (
	createMigrationsTable = `
CREATE TABLE IF NOT EXISTS schema_migrations (
    version    bigint      PRIMARY KEY,
    name       text        NOT NULL,
    applied_at timestamptz NOT NULL DEFAULT now()
)`

	acquireLock   = `SELECT pg_advisory_lock($1)`
	releaseLock   = `SELECT pg_advisory_unlock($1)`
	selectApplied = `SELECT version FROM schema_migrations`
	insertApplied = `INSERT INTO schema_migrations (version, name) VALUES ($1, $2)`
)

// migration is a single parsed migration file ready to be applied.
type migration struct {
	version int64
	name    string
	sql     string
}

// Runner applies migrations from a filesystem to a database.
type Runner struct {
	pool   *pgxpool.Pool
	fsys   fs.FS
	logger *slog.Logger
}

// New creates a Runner that reads migration files from fsys and applies them
// through pool.
func New(pool *pgxpool.Pool, fsys fs.FS, logger *slog.Logger) *Runner {
	return &Runner{pool: pool, fsys: fsys, logger: logger}
}

// Run applies every migration that has not yet been applied. It returns the
// names of the migrations it applied, in order. Running it again after a
// successful run applies nothing and returns an empty slice.
func (r *Runner) Run(ctx context.Context) ([]string, error) {
	migrations, err := load(r.fsys)
	if err != nil {
		return nil, err
	}

	// A single connection is used for the advisory lock, the bookkeeping
	// table and each migration transaction, so the lock stays on the same
	// session for the whole run.
	conn, err := r.pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("acquire migration connection: %w", err)
	}
	defer conn.Release()

	if _, err := conn.Exec(ctx, acquireLock, advisoryLockKey); err != nil {
		return nil, fmt.Errorf("acquire migration lock: %w", err)
	}
	defer func() {
		// The lock is released on a best-effort basis; closing the session
		// would release it anyway.
		if _, err := conn.Exec(context.WithoutCancel(ctx), releaseLock, advisoryLockKey); err != nil {
			r.logger.WarnContext(ctx, "release migration lock", "error", err)
		}
	}()

	if _, err := conn.Exec(ctx, createMigrationsTable); err != nil {
		return nil, fmt.Errorf("create schema_migrations table: %w", err)
	}

	applied, err := appliedVersions(ctx, conn)
	if err != nil {
		return nil, err
	}

	var ran []string
	for _, m := range migrations {
		if _, ok := applied[m.version]; ok {
			continue
		}
		if err := applyOne(ctx, conn, m); err != nil {
			return ran, err
		}
		ran = append(ran, m.name)
		r.logger.InfoContext(ctx, "applied migration", "version", m.version, "name", m.name)
	}

	return ran, nil
}

func appliedVersions(ctx context.Context, conn *pgxpool.Conn) (map[int64]struct{}, error) {
	rows, err := conn.Query(ctx, selectApplied)
	if err != nil {
		return nil, fmt.Errorf("read applied migrations: %w", err)
	}
	defer rows.Close()

	applied := make(map[int64]struct{})
	for rows.Next() {
		var v int64
		if err := rows.Scan(&v); err != nil {
			return nil, fmt.Errorf("scan applied migration: %w", err)
		}
		applied[v] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read applied migrations: %w", err)
	}
	return applied, nil
}

func applyOne(ctx context.Context, conn *pgxpool.Conn, m migration) error {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction for migration %s: %w", m.name, err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	if _, err := tx.Exec(ctx, m.sql); err != nil {
		return fmt.Errorf("apply migration %s: %w", m.name, err)
	}
	if _, err := tx.Exec(ctx, insertApplied, m.version, m.name); err != nil {
		return fmt.Errorf("record migration %s: %w", m.name, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit migration %s: %w", m.name, err)
	}
	return nil
}

// load reads every *.up.sql file from fsys, parses its version from the file
// name and returns the migrations sorted by version. Duplicate versions are
// rejected.
func load(fsys fs.FS) ([]migration, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("read migrations directory: %w", err)
	}

	seen := make(map[int64]string)
	var out []migration

	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".up.sql") {
			continue
		}

		version, err := parseVersion(name)
		if err != nil {
			return nil, err
		}
		if prev, ok := seen[version]; ok {
			return nil, fmt.Errorf("duplicate migration version %d: %q and %q", version, prev, name)
		}
		seen[version] = name

		content, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, fmt.Errorf("read migration %q: %w", name, err)
		}
		out = append(out, migration{version: version, name: name, sql: string(content)})
	}

	if len(out) == 0 {
		return nil, errors.New("no .up.sql migrations found")
	}

	sort.Slice(out, func(i, j int) bool { return out[i].version < out[j].version })
	return out, nil
}

// parseVersion extracts the leading numeric version from a file name such as
// "000001_initial_schema.up.sql".
func parseVersion(name string) (int64, error) {
	base := strings.TrimSuffix(name, ".up.sql")
	idx := strings.IndexByte(base, '_')
	if idx <= 0 {
		return 0, fmt.Errorf("migration %q must start with a numeric version and an underscore", name)
	}
	version, err := strconv.ParseInt(base[:idx], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("migration %q has an invalid version prefix: %w", name, err)
	}
	if version <= 0 {
		return 0, fmt.Errorf("migration %q must have a positive version", name)
	}
	return version, nil
}
