// SPDX-License-Identifier: AGPL-3.0-or-later

package service

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/sidelkins/healthbase/internal/db"
)

// maxSyncErrorLen caps the stored error text.
const maxSyncErrorLen = 500

// SyncStatus is the state of one pull adapter.
type SyncStatus struct {
	Adapter       string     `json:"adapter" example:"opengym" doc:"Pull adapter name, such as opengym."`
	LastAttemptAt *time.Time `json:"last_attempt_at" doc:"When a sync last started; null before the first."`
	LastSuccessAt *time.Time `json:"last_success_at" doc:"When a sync last finished without error; null before the first."`
	LastErrorAt   *time.Time `json:"last_error_at" doc:"When a sync last failed; null if none has."`
	LastError     *string    `json:"last_error" doc:"What went wrong that time; null if no sync has failed. Still set after a later success: compare last_error_at with last_success_at."`
	Cursor        string     `json:"-"`
}

func syncStatusOf(r db.SyncState, loc *time.Location) (SyncStatus, error) {
	out := SyncStatus{Adapter: r.Adapter, Cursor: r.Cursor}
	for _, f := range []struct {
		raw sql.NullString
		dst **time.Time
	}{{r.LastAttemptAt, &out.LastAttemptAt}, {r.LastSuccessAt, &out.LastSuccessAt}, {r.LastErrorAt, &out.LastErrorAt}} {
		if !f.raw.Valid {
			continue
		}
		t, err := db.ParseTime(f.raw.String)
		if err != nil {
			return SyncStatus{}, err
		}
		t = t.In(loc)
		*f.dst = &t
	}
	if r.LastErrorAt.Valid {
		out.LastError = &r.LastError
	}
	return out, nil
}

// SyncStatus returns an adapter's state; zero values before its first run.
func (s *Service) SyncStatus(ctx context.Context, adapter string) (SyncStatus, error) {
	set, err := loadSettings(ctx, s.q)
	if err != nil {
		return SyncStatus{}, err
	}
	r, err := s.q.GetSyncState(ctx, adapter)
	if errNoRows(err) {
		return SyncStatus{Adapter: adapter}, nil
	}
	if err != nil {
		return SyncStatus{}, fmt.Errorf("load sync state: %w", err)
	}
	return syncStatusOf(r, set.Location)
}

// SyncStatuses returns the state of every adapter that has run.
func (s *Service) SyncStatuses(ctx context.Context) ([]SyncStatus, error) {
	set, err := loadSettings(ctx, s.q)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListSyncStates(ctx)
	if err != nil {
		return nil, fmt.Errorf("load sync state: %w", err)
	}
	out := make([]SyncStatus, 0, len(rows))
	for _, r := range rows {
		st, err := syncStatusOf(r, set.Location)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, nil
}

// RecordSyncAttempt notes that an adapter's sync started.
func (s *Service) RecordSyncAttempt(ctx context.Context, adapter string) error {
	err := s.q.UpsertSyncAttempt(ctx, db.UpsertSyncAttemptParams{Adapter: adapter, LastAttemptAt: nullTime(s.clock.Now())})
	if err != nil {
		return fmt.Errorf("record sync attempt: %w", err)
	}
	return nil
}

// RecordSyncResult notes how an adapter's sync ended: syncErr nil for success.
func (s *Service) RecordSyncResult(ctx context.Context, adapter string, syncErr error) error {
	now := nullTime(s.clock.Now())
	var err error
	if syncErr == nil {
		err = s.q.RecordSyncSuccess(ctx, db.RecordSyncSuccessParams{LastSuccessAt: now, Adapter: adapter})
	} else {
		err = s.q.RecordSyncError(ctx, db.RecordSyncErrorParams{LastErrorAt: now, LastError: truncate(syncErr.Error(), maxSyncErrorLen), Adapter: adapter})
	}
	if err != nil {
		return fmt.Errorf("record sync result: %w", err)
	}
	return nil
}

// SetSyncCursor stores where an adapter got to, for its next run.
func (s *Service) SetSyncCursor(ctx context.Context, adapter, cursor string) error {
	if err := s.q.SetSyncCursor(ctx, db.SetSyncCursorParams{Adapter: adapter, Cursor: cursor}); err != nil {
		return fmt.Errorf("store sync cursor: %w", err)
	}
	return nil
}

func nullTime(t time.Time) sql.NullString {
	return sql.NullString{String: db.FormatTime(t), Valid: true}
}

// LastSyncSuccess returns when an adapter last synced without error; the zero
// time if it never has.
func (s *Service) LastSyncSuccess(ctx context.Context, adapter string) (time.Time, error) {
	st, err := s.SyncStatus(ctx, adapter)
	if err != nil || st.LastSuccessAt == nil {
		return time.Time{}, err
	}
	return *st.LastSuccessAt, nil
}
