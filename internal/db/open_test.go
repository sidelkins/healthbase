// SPDX-License-Identifier: AGPL-3.0-or-later

package db

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"
)

func discard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestOpenMemoryAppliesMigrations(t *testing.T) {
	ctx := context.Background()
	sqlDB, err := Open(ctx, MemoryPath, discard())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })

	for _, table := range []string{"settings", "ingest_log", "change_log", "sync_state", "goose_db_version"} {
		var n int
		if err := sqlDB.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Errorf("table %s missing", table)
		}
	}

	var fk int
	if err := sqlDB.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil || fk != 1 {
		t.Errorf("foreign_keys = %d, %v; want 1", fk, err)
	}

	// Running migrations again is a no-op.
	if err := Migrate(ctx, sqlDB, discard()); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}
}

func TestOpenFileUsesWAL(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "test.db")
	sqlDB, err := Open(ctx, path, discard())
	if err != nil {
		t.Fatal(err)
	}
	var mode string
	if err := sqlDB.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "wal" {
		t.Errorf("journal_mode = %q, %v; want wal", mode, err)
	}
	sqlDB.Close()

	// Reopening an already-migrated file works.
	sqlDB, err = Open(ctx, path, discard())
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	sqlDB.Close()
}

func TestPruneIngestLog(t *testing.T) {
	ctx := context.Background()
	sqlDB, err := Open(ctx, MemoryPath, discard())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	q := New(sqlDB)

	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	for _, age := range []time.Duration{0, 29 * 24 * time.Hour, 31 * 24 * time.Hour, 90 * 24 * time.Hour} {
		if _, err := q.InsertIngestLog(ctx, InsertIngestLogParams{
			Source: "test", Endpoint: "/v1/ingest/steps", ReceivedAt: FormatTime(now.Add(-age)), Payload: []byte(`{}`),
		}); err != nil {
			t.Fatal(err)
		}
	}
	n, err := q.PruneIngestLog(ctx, FormatTime(now.Add(-30*24*time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("pruned %d rows, want 2", n)
	}
}

func TestTimeFormatRoundTripAndSorts(t *testing.T) {
	chicago, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Fatal(err)
	}
	a := time.Date(2026, 11, 1, 1, 30, 0, 0, chicago) // first 01:30 (CDT)
	b := a.Add(time.Hour)                             // second 01:30 (CST)
	fa, fb := FormatTime(a), FormatTime(b)
	if fa >= fb {
		t.Fatalf("%s should sort before %s", fa, fb)
	}
	got, err := ParseTime(fa)
	if err != nil || !got.Equal(a) {
		t.Fatalf("ParseTime(%s) = %v, %v; want %v", fa, got, err, a)
	}
}
