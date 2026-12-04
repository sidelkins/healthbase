// SPDX-License-Identifier: AGPL-3.0-or-later

// Package db holds the SQLite schema migrations, the sqlc-generated queries
// and the helpers to open the database.
package db

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"time"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// TimeFormat is how instants are stored: UTC, fixed width, lexically sortable.
const TimeFormat = "2006-01-02T15:04:05.000000Z"

// DateFormat is how local calendar dates are stored.
const DateFormat = "2006-01-02"

// FormatTime renders t in TimeFormat (converted to UTC).
func FormatTime(t time.Time) string { return t.UTC().Format(TimeFormat) }

// ParseTime parses a value written by FormatTime.
func ParseTime(s string) (time.Time, error) { return time.Parse(TimeFormat, s) }

// MemoryPath opens a private in-memory database (for tests).
const MemoryPath = ":memory:"

// Open opens the SQLite database at path and applies pending migrations.
//
// The pool is limited to one connection: this is a single-user service, and
// serialising access rules out SQLITE_BUSY and keeps an in-memory database
// alive for the lifetime of the pool. Never call the *sql.DB while holding a
// transaction from it, or the call will wait forever.
func Open(ctx context.Context, path string, logger *slog.Logger) (*sql.DB, error) {
	pragmas := url.Values{}
	for _, p := range []string{"foreign_keys(1)", "busy_timeout(5000)", "journal_mode(WAL)", "synchronous(NORMAL)"} {
		pragmas.Add("_pragma", p)
	}
	pragmas.Set("_txlock", "immediate")

	dsn := "file:" + path + "?" + pragmas.Encode()
	if path == MemoryPath {
		dsn = ":memory:?" + pragmas.Encode()
	}
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)
	sqlDB.SetConnMaxLifetime(0)
	sqlDB.SetConnMaxIdleTime(0)

	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("connect to sqlite %s: %w", path, err)
	}
	if err := Migrate(ctx, sqlDB, logger); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	return sqlDB, nil
}

// Migrate applies all pending embedded migrations.
func Migrate(ctx context.Context, sqlDB *sql.DB, logger *slog.Logger) error {
	fsys, err := fs.Sub(migrationsFS, "migrations")
	if err != nil {
		return fmt.Errorf("migrations fs: %w", err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, sqlDB, fsys)
	if err != nil {
		return fmt.Errorf("create migration provider: %w", err)
	}
	results, err := provider.Up(ctx)
	if err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}
	for _, r := range results {
		logger.InfoContext(ctx, "applied migration",
			slog.Int64("version", r.Source.Version),
			slog.String("file", r.Source.Path),
			slog.Duration("duration", r.Duration))
	}
	return nil
}
