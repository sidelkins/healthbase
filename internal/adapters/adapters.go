// SPDX-License-Identifier: AGPL-3.0-or-later

// Package adapters runs pull adapters: integrations that fetch data from
// another service on a schedule, as opposed to sources that push to the
// ingest endpoints. Each adapter lives in its own subpackage.
package adapters

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"
)

// Adapter pulls data from one source into the service.
type Adapter interface {
	// Name identifies the adapter in sync_state and logs, such as "opengym".
	Name() string
	// Sync fetches what changed since the last successful sync (the zero time
	// on the first run) and stores it. It must be safe to repeat.
	Sync(ctx context.Context, since time.Time) error
}

// Recorder keeps each adapter's sync_state. *service.Service implements it.
type Recorder interface {
	LastSyncSuccess(ctx context.Context, adapter string) (time.Time, error)
	RecordSyncAttempt(ctx context.Context, adapter string) error
	RecordSyncResult(ctx context.Context, adapter string, syncErr error) error
}

// Job is an adapter and how often to run it.
type Job struct {
	Adapter  Adapter
	Interval time.Duration
}

// Scheduler runs jobs in the background, each on its own interval.
type Scheduler struct {
	rec    Recorder
	logger *slog.Logger
	jobs   []Job

	// FirstDelay is how long after Run the first sync of each job starts;
	// jitter is added to it as to every interval.
	FirstDelay time.Duration
	// Timeout bounds one sync.
	Timeout time.Duration
	// Jitter returns a random duration in [0, limit). Replaceable in tests.
	Jitter func(limit time.Duration) time.Duration
}

// NewScheduler returns a scheduler for jobs.
func NewScheduler(rec Recorder, logger *slog.Logger, jobs ...Job) *Scheduler {
	return &Scheduler{
		rec: rec, logger: logger, jobs: jobs,
		FirstDelay: 10 * time.Second,
		Timeout:    2 * time.Minute,
		Jitter: func(limit time.Duration) time.Duration {
			if limit <= 0 {
				return 0
			}
			return rand.N(limit) //nolint:gosec // scheduling jitter, not security
		},
	}
}

// Run starts every job and blocks until ctx is done and running syncs have
// returned.
func (s *Scheduler) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, j := range s.jobs {
		wg.Go(func() { s.loop(ctx, j) })
	}
	wg.Wait()
}

// loop runs one job until ctx is done. Each wait is the interval plus up to
// a tenth of it at random, so adapters started together drift apart and a
// restart loop doesn't hit the source in lockstep.
func (s *Scheduler) loop(ctx context.Context, j Job) {
	wait := s.FirstDelay + s.Jitter(j.Interval/10)
	for {
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		_ = s.RunOnce(ctx, j.Adapter)
		wait = j.Interval + s.Jitter(j.Interval/10)
	}
}

// RunOnce runs one sync of a, recording it in sync_state, and returns its
// error. Failures are logged; the next run retries.
func (s *Scheduler) RunOnce(ctx context.Context, a Adapter) error {
	name := a.Name()
	log := s.logger.With("adapter", name)
	if err := s.rec.RecordSyncAttempt(ctx, name); err != nil {
		log.Error("record sync attempt", "err", err)
	}
	since, err := s.rec.LastSyncSuccess(ctx, name)
	if err != nil {
		log.Error("load sync state", "err", err)
	}
	runCtx, cancel := context.WithTimeout(ctx, s.Timeout)
	start := time.Now()
	syncErr := a.Sync(runCtx, since)
	cancel()
	if errors.Is(syncErr, context.Canceled) && ctx.Err() != nil {
		return syncErr // shutting down: not a failure of the source
	}
	// Record the result even if ctx was cancelled meanwhile.
	recCtx, recCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer recCancel()
	if err := s.rec.RecordSyncResult(recCtx, name, syncErr); err != nil {
		log.Error("record sync result", "err", err)
	}
	if syncErr != nil {
		log.Warn("sync failed", "err", syncErr, "duration", time.Since(start).Round(time.Millisecond))
	} else {
		log.Debug("sync done", "duration", time.Since(start).Round(time.Millisecond))
	}
	return syncErr
}
