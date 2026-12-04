// SPDX-License-Identifier: AGPL-3.0-or-later

// Package service orchestrates the database and the pure domain logic. The
// REST API, the MCP server and the web UI all call into it, so behaviour is
// defined in exactly one place.
package service

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"

	"github.com/sidelkins/healthbase/internal/clock"
	"github.com/sidelkins/healthbase/internal/db"
)

// IngestLogRetention is how long raw ingest payloads are kept.
const IngestLogRetention = 30 * 24 * time.Hour

// Setting keys.
const (
	SettingTimezone              = "timezone"
	SettingWeekStart             = "week_start"
	SettingDayEndHour            = "day_end_hour"
	SettingSecondaryMuscleCredit = "secondary_muscle_credit"
	SettingStepsSourcePriority   = "steps_source_priority"
)

// Service is the application core.
type Service struct {
	db     *sql.DB
	q      *db.Queries
	clock  clock.Clock
	logger *slog.Logger
}

// New returns a Service backed by sqlDB.
func New(sqlDB *sql.DB, clk clock.Clock, logger *slog.Logger) *Service {
	return &Service{db: sqlDB, q: db.New(sqlDB), clock: clk, logger: logger}
}

// Ping reports whether the database is reachable.
func (s *Service) Ping(ctx context.Context) error {
	if err := s.db.PingContext(ctx); err != nil {
		return fmt.Errorf("ping database: %w", err)
	}
	return nil
}

// EnsureDefaultSettings writes the default value of every setting that is not
// yet stored. Existing values are never overwritten, so the timezone from the
// environment only seeds the first start; afterwards the stored setting wins.
func (s *Service) EnsureDefaultSettings(ctx context.Context, tz *time.Location) error {
	now := db.FormatTime(s.clock.Now())
	defaults := []struct{ key, value string }{
		{SettingTimezone, tz.String()},
		{SettingWeekStart, "monday"},
		{SettingDayEndHour, "22"},
		{SettingSecondaryMuscleCredit, "0.5"},
		{SettingStepsSourcePriority, ""}, // empty: max across sources
	}
	for _, d := range defaults {
		if err := s.q.InsertSettingIfMissing(ctx, db.InsertSettingIfMissingParams{Key: d.key, Value: d.value, UpdatedAt: now}); err != nil {
			return fmt.Errorf("seed setting %s: %w", d.key, err)
		}
	}
	return nil
}

// PruneIngestLog deletes raw ingest payloads older than IngestLogRetention.
func (s *Service) PruneIngestLog(ctx context.Context) (int64, error) {
	cutoff := db.FormatTime(s.clock.Now().Add(-IngestLogRetention))
	n, err := s.q.PruneIngestLog(ctx, cutoff)
	if err != nil {
		return 0, fmt.Errorf("prune ingest log: %w", err)
	}
	return n, nil
}

// RunMaintenance prunes the ingest log now and then every interval until ctx
// is done.
func (s *Service) RunMaintenance(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if n, err := s.PruneIngestLog(ctx); err != nil {
			if ctx.Err() == nil {
				s.logger.ErrorContext(ctx, "maintenance failed", slog.Any("error", err))
			}
		} else if n > 0 {
			s.logger.InfoContext(ctx, "pruned ingest log", slog.Int64("rows", n))
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
