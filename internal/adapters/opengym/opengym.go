// SPDX-License-Identifier: AGPL-3.0-or-later

// Package opengym pulls finished workouts from a self-hosted openGym server
// (https://github.com/DuarteSantos8/openGym) through its scoped-token API.
//
// openGym keeps a profile as one JSON document; GET /api/token/data returns
// the parts a token may see, and GET /api/token/data/rev its revision. Each
// sync reads the revision and, when it moved, the document, and makes the
// stored sets of every workout match it: one Healthbase session per openGym
// workout, keyed by the workout id. Workouts deleted in openGym are removed.
package opengym

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/sidelkins/healthbase/internal/service"
)

// Name is the adapter's name and the source of the sets it stores.
const Name = "opengym"

// convertVersion is part of the sync cursor. Bump it when Convert changes
// what it produces, so the next sync rereads an unchanged profile.
const convertVersion = 1

// Store is what the adapter needs from the service.
type Store interface {
	SyncStatus(ctx context.Context, adapter string) (service.SyncStatus, error)
	SetSyncCursor(ctx context.Context, adapter, cursor string) error
	SyncSessions(ctx context.Context, in service.SessionSync) (service.SyncResult, error)
}

// Adapter syncs openGym workouts.
type Adapter struct {
	client *Client
	store  Store
	logger *slog.Logger
}

// New returns the adapter.
func New(client *Client, store Store, logger *slog.Logger) *Adapter {
	return &Adapter{client: client, store: store, logger: logger.With("adapter", Name)}
}

// Name implements adapters.Adapter.
func (a *Adapter) Name() string { return Name }

func cursorOf(rev int64) string { return fmt.Sprintf("v%d:%d", convertVersion, rev) }

// Sync implements adapters.Adapter. openGym returns the whole document, so
// since is not needed: an unchanged revision is what lets a sync stop early.
func (a *Adapter) Sync(ctx context.Context, _ time.Time) error {
	st, err := a.store.SyncStatus(ctx, Name)
	if err != nil {
		return err
	}
	rev, err := a.client.Rev(ctx)
	if err != nil {
		return err
	}
	if st.Cursor == cursorOf(rev) {
		return nil
	}
	doc, err := a.client.Data(ctx)
	if err != nil {
		return err
	}
	if doc.State == nil {
		// The profile has never synced from a device: nothing to read yet.
		return a.store.SetSyncCursor(ctx, Name, cursorOf(doc.Rev))
	}
	if doc.State.Workouts == nil {
		return errors.New("openGym's document has no workouts: give OPENGYM_TOKEN the Workouts category at See (make a new token in Settings > Integrations > API tokens)")
	}
	conv, err := Convert(doc.State)
	if err != nil {
		return err
	}
	res, err := a.store.SyncSessions(ctx, service.SessionSync{
		Source: Name, Sessions: conv.Sessions, Prune: true, Keep: conv.KeepIDs,
	})
	if err != nil {
		return err
	}
	log := a.logger.Info
	if conv.Unreadable > 0 {
		log = a.logger.Warn
	}
	log("synced openGym", "rev", doc.Rev, "workouts", res.Sessions, "inserted", res.Inserted, "updated", res.Updated,
		"deleted", res.Deleted, "unchanged", res.Unchanged, "unreadable_workouts", conv.Unreadable,
		"unknown_exercises", conv.UnknownExercises)
	return a.store.SetSyncCursor(ctx, Name, cursorOf(doc.Rev))
}
