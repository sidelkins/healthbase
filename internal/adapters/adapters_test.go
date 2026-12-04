// SPDX-License-Identifier: AGPL-3.0-or-later

package adapters

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"
)

type fakeRecorder struct {
	mu       sync.Mutex
	attempts int
	results  []error
	since    time.Time
}

func (r *fakeRecorder) LastSyncSuccess(context.Context, string) (time.Time, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.since, nil
}

func (r *fakeRecorder) RecordSyncAttempt(context.Context, string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.attempts++
	return nil
}

func (r *fakeRecorder) RecordSyncResult(_ context.Context, _ string, err error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.results = append(r.results, err)
	return nil
}

type fakeAdapter struct {
	mu    sync.Mutex
	err   error
	calls []time.Time
	block bool
}

func (a *fakeAdapter) Name() string { return "fake" }

func (a *fakeAdapter) Sync(ctx context.Context, since time.Time) error {
	a.mu.Lock()
	a.calls = append(a.calls, since)
	block, err := a.block, a.err
	a.mu.Unlock()
	if block {
		<-ctx.Done()
		return ctx.Err()
	}
	return err
}

func (a *fakeAdapter) count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.calls)
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestRunOnceRecords(t *testing.T) {
	ctx := context.Background()
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	rec := &fakeRecorder{since: since}
	a := &fakeAdapter{}
	s := NewScheduler(rec, quiet())
	if err := s.RunOnce(ctx, a); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	a.err = boom
	if err := s.RunOnce(ctx, a); !errors.Is(err, boom) {
		t.Errorf("err = %v", err)
	}
	if rec.attempts != 2 || len(rec.results) != 2 || rec.results[0] != nil || !errors.Is(rec.results[1], boom) {
		t.Errorf("recorded %d attempts, results %v", rec.attempts, rec.results)
	}
	if !a.calls[0].Equal(since) {
		t.Errorf("since = %v", a.calls[0])
	}
}

func TestRunOnceTimesOut(t *testing.T) {
	rec := &fakeRecorder{}
	s := NewScheduler(rec, quiet())
	s.Timeout = 10 * time.Millisecond
	err := s.RunOnce(context.Background(), &fakeAdapter{block: true})
	if !errors.Is(err, context.DeadlineExceeded) || len(rec.results) != 1 || rec.results[0] == nil {
		t.Errorf("err %v, results %v", err, rec.results)
	}
}

func TestRunRepeatsAndStops(t *testing.T) {
	rec := &fakeRecorder{}
	a := &fakeAdapter{}
	s := NewScheduler(rec, quiet(), Job{Adapter: a, Interval: 5 * time.Millisecond})
	s.FirstDelay = 0
	var jitterMax []time.Duration
	var mu sync.Mutex
	s.Jitter = func(limit time.Duration) time.Duration {
		mu.Lock()
		jitterMax = append(jitterMax, limit)
		mu.Unlock()
		return 0
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for a.count() < 3 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop")
	}
	if a.count() < 3 {
		t.Errorf("%d syncs", a.count())
	}
	mu.Lock()
	defer mu.Unlock()
	if jitterMax[0] != 500*time.Microsecond {
		t.Errorf("jitter up to %v, want a tenth of the interval", jitterMax[0])
	}
}

func TestShutdownIsNotRecordedAsFailure(t *testing.T) {
	rec := &fakeRecorder{}
	s := NewScheduler(rec, quiet())
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(10 * time.Millisecond); cancel() }()
	if err := s.RunOnce(ctx, &fakeAdapter{block: true}); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
	if len(rec.results) != 0 {
		t.Errorf("recorded %v", rec.results)
	}
}
