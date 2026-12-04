// SPDX-License-Identifier: AGPL-3.0-or-later

// Package service orchestrates the database and the pure domain logic. The
// REST API, the MCP server and the web UI all call into it, so behaviour is
// defined in exactly one place. Its request and response types are the wire
// types of the API.
package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/sidelkins/healthbase/internal/clock"
	"github.com/sidelkins/healthbase/internal/db"
	"github.com/sidelkins/healthbase/internal/domain"
)

// IngestLogRetention is how long raw ingest payloads are kept.
const IngestLogRetention = 30 * 24 * time.Hour

// ErrNotFound reports that the thing to read or change does not exist. The
// wrapping error's message says what was missing.
var ErrNotFound = errors.New("not found")

// Actor identifies who made a change, for the change log.
type Actor string

// ActorUI is the web UI's admin user.
const ActorUI Actor = "ui"

// APIActor is a REST API token.
func APIActor(tokenName string) Actor { return Actor("api:" + tokenName) }

// MCPActor is an MCP client token.
func MCPActor(tokenName string) Actor { return Actor("mcp:" + tokenName) }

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

// inTx runs fn in a transaction. fn must use only the Queries it is given:
// the pool has a single connection, so touching s.q inside fn would block.
func (s *Service) inTx(ctx context.Context, fn func(q *db.Queries) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	if err := fn(s.q.WithTx(tx)); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// recordChange appends to the audit log. before and after are marshalled to
// JSON; nil becomes SQL NULL.
func recordChange(ctx context.Context, q *db.Queries, at time.Time, actor Actor, entity, key string, before, after any) error {
	toJSON := func(v any) (sql.NullString, error) {
		if v == nil {
			return sql.NullString{}, nil
		}
		b, err := json.Marshal(v)
		if err != nil {
			return sql.NullString{}, err
		}
		return sql.NullString{String: string(b), Valid: true}, nil
	}
	b, err := toJSON(before)
	if err != nil {
		return fmt.Errorf("encode change: %w", err)
	}
	a, err := toJSON(after)
	if err != nil {
		return fmt.Errorf("encode change: %w", err)
	}
	if err := q.InsertChangeLog(ctx, db.InsertChangeLogParams{
		ChangedAt: db.FormatTime(at), Actor: string(actor), Entity: entity, EntityKey: key, BeforeJson: b, AfterJson: a,
	}); err != nil {
		return fmt.Errorf("record change: %w", err)
	}
	return nil
}

// EnsureDefaultSettings writes the default value of every setting that is not
// yet stored. Existing values are never overwritten, so the time zone from the
// environment only seeds the first start; afterwards the stored setting wins.
func (s *Service) EnsureDefaultSettings(ctx context.Context, tz *time.Location) error {
	now := db.FormatTime(s.clock.Now())
	for key, value := range domain.DefaultSettings(tz).Encode() {
		if err := s.q.InsertSettingIfMissing(ctx, db.InsertSettingIfMissingParams{Key: key, Value: value, UpdatedAt: now}); err != nil {
			return fmt.Errorf("seed setting %s: %w", key, err)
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
