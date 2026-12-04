// SPDX-License-Identifier: AGPL-3.0-or-later

package service

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/sidelkins/healthbase/internal/clock"
	"github.com/sidelkins/healthbase/internal/db"
)

func newTestService(t *testing.T, now time.Time) (*Service, *db.Queries) {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	sqlDB, err := db.Open(context.Background(), db.MemoryPath, logger)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	return New(sqlDB, clock.NewFake(now), logger), db.New(sqlDB)
}

func TestEnsureDefaultSettingsDoesNotOverwrite(t *testing.T) {
	ctx := context.Background()
	svc, q := newTestService(t, time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC))

	chicago, _ := time.LoadLocation("America/Chicago")
	if err := svc.EnsureDefaultSettings(ctx, chicago); err != nil {
		t.Fatal(err)
	}
	if err := q.UpsertSetting(ctx, db.UpsertSettingParams{Key: SettingTimezone, Value: "Europe/Berlin", UpdatedAt: "x"}); err != nil {
		t.Fatal(err)
	}
	// A restart with a different TZ must not clobber the stored value.
	tokyo, _ := time.LoadLocation("Asia/Tokyo")
	if err := svc.EnsureDefaultSettings(ctx, tokyo); err != nil {
		t.Fatal(err)
	}

	settings, err := q.ListSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, s := range settings {
		got[s.Key] = s.Value
	}
	want := map[string]string{
		SettingTimezone:              "Europe/Berlin",
		SettingWeekStart:             "monday",
		SettingDayEndHour:            "22",
		SettingSecondaryMuscleCredit: "0.5",
		SettingStepsSourcePriority:   "",
	}
	if len(got) != len(want) {
		t.Fatalf("settings = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}

func TestPruneIngestLogUsesClock(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	svc, q := newTestService(t, now)

	for _, at := range []time.Time{now, now.Add(-IngestLogRetention - time.Second)} {
		if _, err := q.InsertIngestLog(ctx, db.InsertIngestLogParams{Source: "s", Endpoint: "/e", ReceivedAt: db.FormatTime(at), Payload: []byte("{}")}); err != nil {
			t.Fatal(err)
		}
	}
	n, err := svc.PruneIngestLog(ctx)
	if err != nil || n != 1 {
		t.Fatalf("PruneIngestLog = %d, %v; want 1, nil", n, err)
	}
}
