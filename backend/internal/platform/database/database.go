// Package database creates and owns the PostgreSQL connection pool used by
// the Vera backend.
//
// The pool is created from configuration and returned to the caller; it is
// never stored in a global variable. Callers are responsible for closing it
// through the returned *pgxpool.Pool when the application shuts down.
package database

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/PavelKunavin/Vera/backend/internal/platform/config"
)

// Open creates a connection pool for the configured database, verifies it
// with a Ping and returns it. The caller owns the pool and must close it.
//
// A connection string is built without ever embedding the password in a
// value that could be logged; the password is passed to pgx separately.
func Open(ctx context.Context, cfg config.Database) (*pgxpool.Pool, error) {
	return OpenDSN(ctx, connectionString(cfg), cfg.ConnectTimeout, cfg.MaxConns, cfg.MinConns)
}

// OpenDSN creates a pool from a raw connection string. It is used by Open
// and by integration tests that receive a DSN directly. The DSN is not
// logged. A non-positive connectTimeout defaults to five seconds.
func OpenDSN(ctx context.Context, dsn string, connectTimeout time.Duration, maxConns, minConns int32) (*pgxpool.Pool, error) {
	if connectTimeout <= 0 {
		connectTimeout = 5 * time.Second
	}

	poolCfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse database config: %w", err)
	}

	if maxConns > 0 {
		poolCfg.MaxConns = maxConns
	}
	if minConns >= 0 {
		poolCfg.MinConns = minConns
	}
	poolCfg.ConnConfig.ConnectTimeout = connectTimeout
	poolCfg.MaxConnLifetime = time.Hour
	poolCfg.MaxConnIdleTime = 30 * time.Minute

	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("create database pool: %w", err)
	}

	pingCtx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()

	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}

	return pool, nil
}

// connectionString builds a libpq-style connection URI. The password is
// URL-escaped so it survives special characters. The DSN is never logged.
func connectionString(cfg config.Database) string {
	u := &url.URL{
		Scheme: "postgres",
		Host:   cfg.Host + ":" + strconv.Itoa(cfg.Port),
		Path:   "/" + cfg.Name,
	}
	if cfg.Password != "" {
		u.User = url.UserPassword(cfg.User, cfg.Password)
	} else {
		u.User = url.User(cfg.User)
	}

	q := u.Query()
	q.Set("sslmode", cfg.SSLMode)
	u.RawQuery = q.Encode()

	return u.String()
}
