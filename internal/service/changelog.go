// SPDX-License-Identifier: AGPL-3.0-or-later

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/sidelkins/healthbase/internal/db"
)

// Change log limits.
const (
	DefaultChangeLogLimit = 50
	MaxChangeLogLimit     = 500
)

// ChangeEntry is one recorded change to goals, settings or exercises.
type ChangeEntry struct {
	ID        int64           `json:"id"`
	ChangedAt time.Time       `json:"changed_at" doc:"When the change was made, in the configured time zone."`
	Actor     string          `json:"actor" example:"api:rakazo" doc:"Who made it: ui, api:<token name> or mcp:<token name>."`
	Entity    string          `json:"entity" example:"goal" doc:"What changed: goal, setting, exercise_muscles or exercise_aliases."`
	Key       string          `json:"key" example:"lifting_volume_weekly:quads" doc:"Which one: the goal's metric (with :muscle for a per-muscle goal), the setting name, or the exercise name."`
	Before    json.RawMessage `json:"before" doc:"Value before the change; null when there was none."`
	After     json.RawMessage `json:"after" doc:"Value after the change; null when it was removed."`
}

// ChangeLog returns the latest changes, newest first. limit defaults to
// DefaultChangeLogLimit and is capped at MaxChangeLogLimit.
func (s *Service) ChangeLog(ctx context.Context, limit int) ([]ChangeEntry, error) {
	if limit <= 0 {
		limit = DefaultChangeLogLimit
	}
	limit = min(limit, MaxChangeLogLimit)
	set, err := loadSettings(ctx, s.q)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListChangeLog(ctx, int64(limit))
	if err != nil {
		return nil, fmt.Errorf("load change log: %w", err)
	}
	out := make([]ChangeEntry, len(rows))
	for i, r := range rows {
		at, err := db.ParseTime(r.ChangedAt)
		if err != nil {
			return nil, err
		}
		e := ChangeEntry{ID: r.ID, ChangedAt: at.In(set.Location), Actor: r.Actor, Entity: r.Entity, Key: r.EntityKey,
			Before: json.RawMessage("null"), After: json.RawMessage("null")}
		if r.BeforeJson.Valid {
			e.Before = json.RawMessage(r.BeforeJson.String)
		}
		if r.AfterJson.Valid {
			e.After = json.RawMessage(r.AfterJson.String)
		}
		out[i] = e
	}
	return out, nil
}
