// SPDX-License-Identifier: AGPL-3.0-or-later

package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/sidelkins/healthbase/internal/clock"
	"github.com/sidelkins/healthbase/internal/db"
	"github.com/sidelkins/healthbase/internal/domain"
)

var chicago = func() *time.Location {
	loc, err := time.LoadLocation("America/Chicago")
	if err != nil {
		panic(err)
	}
	return loc
}()

type fixture struct {
	svc   *Service
	q     *db.Queries
	db    *sql.DB
	clock *clock.Fake
}

// newFixture returns a service on a fresh in-memory database with default
// settings (America/Chicago), its clock at now.
func newFixture(t *testing.T, now time.Time) fixture {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	sqlDB, err := db.Open(context.Background(), db.MemoryPath, logger)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	clk := clock.NewFake(now)
	svc := New(sqlDB, clk, logger)
	if err := svc.EnsureDefaultSettings(context.Background(), chicago); err != nil {
		t.Fatal(err)
	}
	return fixture{svc: svc, q: db.New(sqlDB), db: sqlDB, clock: clk}
}

func ptr[T any](v T) *T { return &v }

// local returns an instant in America/Chicago.
func local(y int, m time.Month, d, h, mi int) time.Time {
	return time.Date(y, m, d, h, mi, 0, 0, chicago)
}

func count(t *testing.T, sqlDB *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := sqlDB.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func wantValidation(t *testing.T, err error, field string) {
	t.Helper()
	var ve *domain.ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("err = %v, want validation error on %q", err, field)
	}
	for _, f := range ve.Fields {
		if f.Field == field {
			return
		}
	}
	t.Fatalf("validation errors %v do not mention %q", ve.Fields, field)
}

func TestEnsureDefaultSettingsDoesNotOverwrite(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, local(2026, 12, 3, 12, 0))
	if _, err := f.svc.UpdateSettings(ctx, ActorUI, SettingsUpdate{Timezone: ptr("Europe/Berlin")}); err != nil {
		t.Fatal(err)
	}
	// A restart with a different TZ must not clobber the stored value.
	tokyo, _ := time.LoadLocation("Asia/Tokyo")
	if err := f.svc.EnsureDefaultSettings(ctx, tokyo); err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := SettingsView{Timezone: "Europe/Berlin", WeekStart: "monday", DayEndHour: 22, SecondaryMuscleCredit: 0.5, StepsSourcePriority: []string{}}
	if g, w := mustJSON(t, got), mustJSON(t, want); g != w {
		t.Fatalf("settings = %s, want %s", g, w)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestPruneIngestLogUsesClock(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	f := newFixture(t, now)
	if err := f.svc.LogIngest(ctx, IngestRecord{Source: "s", Endpoint: "/e", Payload: []byte("{}")}); err != nil {
		t.Fatal(err)
	}
	f.clock.Set(now.Add(-IngestLogRetention - time.Second))
	if err := f.svc.LogIngest(ctx, IngestRecord{Source: "s", Endpoint: "/e", Payload: []byte("{}")}); err != nil {
		t.Fatal(err)
	}
	f.clock.Set(now)
	n, err := f.svc.PruneIngestLog(ctx)
	if err != nil || n != 1 {
		t.Fatalf("PruneIngestLog = %d, %v; want 1, nil", n, err)
	}
}

func TestIngestStepsTotalIsIdempotent(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, local(2026, 12, 3, 15, 0))
	in := StepsIngest{Date: "2026-12-03", Steps: 8000, Source: "apple_health"}
	for range 2 {
		res, err := f.svc.IngestSteps(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		if res.SourceSteps != 8000 || res.DaySteps != 8000 || res.Mode != "total" || res.Duplicate {
			t.Fatalf("result = %+v", res)
		}
	}
	if n := count(t, f.db, `SELECT count(*) FROM steps_daily`); n != 1 {
		t.Fatalf("%d rows, want 1", n)
	}

	// A later, lower total is a correction and replaces the value.
	res, err := f.svc.IngestSteps(ctx, StepsIngest{Date: "2026-12-03", Steps: 7900, Source: "apple_health"})
	if err != nil || res.SourceSteps != 7900 {
		t.Fatalf("correction: %+v, %v", res, err)
	}
}

func TestIngestStepsDelta(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, local(2026, 12, 3, 15, 0))
	ingest := func(in StepsIngest) StepsIngestResult {
		t.Helper()
		in.Mode, in.Date, in.Source = "delta", "2026-12-03", "watch"
		res, err := f.svc.IngestSteps(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	if r := ingest(StepsIngest{Steps: 500}); r.SourceSteps != 500 || r.Duplicate {
		t.Fatalf("first delta: %+v", r)
	}
	if r := ingest(StepsIngest{Steps: 500}); r.SourceSteps != 500 || !r.Duplicate {
		t.Fatalf("re-sent delta without id should be ignored: %+v", r)
	}
	if r := ingest(StepsIngest{Steps: 300}); r.SourceSteps != 800 {
		t.Fatalf("different delta: %+v", r)
	}
	if r := ingest(StepsIngest{Steps: 500, ExternalID: "a"}); r.SourceSteps != 1300 || r.Duplicate {
		t.Fatalf("same size delta with an id counts: %+v", r)
	}
	if r := ingest(StepsIngest{Steps: 500, ExternalID: "b"}); r.SourceSteps != 1800 {
		t.Fatalf("second id: %+v", r)
	}
	if r := ingest(StepsIngest{Steps: 999, ExternalID: "b"}); r.SourceSteps != 1800 || !r.Duplicate {
		t.Fatalf("re-used id must be ignored: %+v", r)
	}

	// total resets the count; later deltas add to the new total.
	if _, err := f.svc.IngestSteps(ctx, StepsIngest{Date: "2026-12-03", Steps: 5000, Source: "watch"}); err != nil {
		t.Fatal(err)
	}
	if r := ingest(StepsIngest{Steps: 100, ExternalID: "c"}); r.SourceSteps != 5100 {
		t.Fatalf("delta after total: %+v", r)
	}
}

func TestIngestStepsDefaultsAndValidation(t *testing.T) {
	ctx := context.Background()
	// 23:30 in Chicago is already the next day in UTC.
	f := newFixture(t, local(2026, 12, 3, 23, 30))
	res, err := f.svc.IngestSteps(ctx, StepsIngest{Steps: 42, Source: " Apple_Health "})
	if err != nil {
		t.Fatal(err)
	}
	if res.Date != "2026-12-03" || res.Source != "apple_health" || res.Mode != "total" {
		t.Fatalf("defaults: %+v", res)
	}

	tests := []struct {
		name  string
		in    StepsIngest
		field string
	}{
		{"negative", StepsIngest{Steps: -1, Source: "x"}, "steps"},
		{"too many", StepsIngest{Steps: 2_000_000, Source: "x"}, "steps"},
		{"bad mode", StepsIngest{Steps: 1, Source: "x", Mode: "replace"}, "mode"},
		{"bad date", StepsIngest{Steps: 1, Source: "x", Date: "12/03/2026"}, "date"},
		{"future date", StepsIngest{Steps: 1, Source: "x", Date: "2026-12-05"}, "date"},
		{"missing source", StepsIngest{Steps: 1}, "source"},
		{"bad source", StepsIngest{Steps: 1, Source: "apple health"}, "source"},
		{"long id", StepsIngest{Steps: 1, Source: "x", Mode: "delta", ExternalID: strings.Repeat("x", 201)}, "external_id"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := f.svc.IngestSteps(ctx, tt.in)
			wantValidation(t, err, tt.field)
		})
	}
	// Tomorrow is allowed: a phone in another time zone may already be there.
	if _, err := f.svc.IngestSteps(ctx, StepsIngest{Steps: 1, Source: "x", Date: "2026-12-04"}); err != nil {
		t.Fatalf("tomorrow rejected: %v", err)
	}
}

func TestStatusTodaySteps(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, local(2026, 12, 3, 18, 0))

	st, err := f.svc.StatusToday(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.Date != "2026-12-03" || st.TimeLeftHours != 4 || st.Steps.Kind != nil || st.Steps.Goal != nil ||
		st.Steps.Met != nil || st.StepsPerHourNeeded != nil || st.StepsSource != nil || st.Steps.Current != 0 {
		t.Fatalf("no data, no goal: %s", mustJSON(t, st))
	}

	if _, err := f.svc.SetGoal(ctx, ActorUI, GoalInput{Metric: "steps_daily", Kind: "min", Target: ptr(10000.0)}); err != nil {
		t.Fatal(err)
	}
	for _, in := range []StepsIngest{{Steps: 7000, Source: "apple_health"}, {Steps: 8000, Source: "garmin"}} {
		if _, err := f.svc.IngestSteps(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	st, err = f.svc.StatusToday(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.Steps.Current != 8000 || *st.Steps.Remaining != 2000 || *st.Steps.Met || *st.Steps.Over ||
		st.Steps.Headroom != nil || *st.StepsPerHourNeeded != 500 || *st.StepsSource != "garmin" || *st.Steps.Kind != "min" {
		t.Fatalf("max across sources: %s", mustJSON(t, st))
	}

	// Priority overrides the max.
	if _, err := f.svc.UpdateSettings(ctx, ActorUI, SettingsUpdate{StepsSourcePriority: &[]string{"apple_health"}}); err != nil {
		t.Fatal(err)
	}
	st, _ = f.svc.StatusToday(ctx)
	if st.Steps.Current != 7000 || *st.Steps.Remaining != 3000 || *st.StepsPerHourNeeded != 750 || *st.StepsSource != "apple_health" {
		t.Fatalf("priority: %s", mustJSON(t, st))
	}

	// Rate rounds up: 3000 steps in 3h40m is 818.2/h, reported as 819.
	f.clock.Set(local(2026, 12, 3, 18, 20))
	st, _ = f.svc.StatusToday(ctx)
	if *st.StepsPerHourNeeded != 819 || st.TimeLeftHours != 3.67 {
		t.Fatalf("rounding: %s", mustJSON(t, st))
	}

	// After day end with steps remaining, no rate can make it up.
	f.clock.Set(local(2026, 12, 3, 22, 30))
	st, _ = f.svc.StatusToday(ctx)
	if st.TimeLeftHours != 0 || st.StepsPerHourNeeded != nil || *st.Steps.Remaining != 3000 {
		t.Fatalf("after day end: %s", mustJSON(t, st))
	}

	// Met: remaining 0, rate 0.
	if _, err := f.svc.IngestSteps(ctx, StepsIngest{Steps: 10500, Source: "apple_health"}); err != nil {
		t.Fatal(err)
	}
	st, _ = f.svc.StatusToday(ctx)
	if !*st.Steps.Met || *st.Steps.Remaining != 0 || *st.StepsPerHourNeeded != 0 || *st.Steps.Over {
		t.Fatalf("met: %s", mustJSON(t, st))
	}

	// Next day starts from zero.
	f.clock.Set(local(2026, 12, 4, 0, 5))
	st, _ = f.svc.StatusToday(ctx)
	if st.Date != "2026-12-04" || st.Steps.Current != 0 || *st.Steps.Remaining != 10000 {
		t.Fatalf("next day: %s", mustJSON(t, st))
	}
}

func TestStatusTodayMaxAndRangeGoals(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, local(2026, 12, 3, 12, 0))
	if _, err := f.svc.IngestSteps(ctx, StepsIngest{Steps: 12000, Source: "x"}); err != nil {
		t.Fatal(err)
	}

	if _, err := f.svc.SetGoal(ctx, ActorUI, GoalInput{Metric: "steps_daily", Kind: "max", Target: ptr(15000.0)}); err != nil {
		t.Fatal(err)
	}
	st, _ := f.svc.StatusToday(ctx)
	if *st.Steps.Headroom != 3000 || st.Steps.Remaining != nil || !*st.Steps.Met || st.StepsPerHourNeeded != nil {
		t.Fatalf("max: %s", mustJSON(t, st))
	}

	// Replacing today's goal with a range.
	if _, err := f.svc.SetGoal(ctx, ActorUI, GoalInput{Metric: "steps_daily", Kind: "range", Target: ptr(8000.0), TargetMax: ptr(11000.0)}); err != nil {
		t.Fatal(err)
	}
	st, _ = f.svc.StatusToday(ctx)
	if *st.Steps.GoalMax != 11000 || *st.Steps.Remaining != 0 || *st.Steps.Headroom != 0 || !*st.Steps.Over || *st.Steps.Met {
		t.Fatalf("range over: %s", mustJSON(t, st))
	}
}

func TestStatusTodayOnDSTDay(t *testing.T) {
	ctx := context.Background()
	// 2026-03-08 01:00 CST; at 02:00 clocks jump to 03:00 CDT.
	f := newFixture(t, local(2026, 3, 8, 1, 0))
	if _, err := f.svc.SetGoal(ctx, ActorUI, GoalInput{Metric: "steps_daily", Kind: "min", Target: ptr(10000.0)}); err != nil {
		t.Fatal(err)
	}
	st, err := f.svc.StatusToday(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.TimeLeftHours != 20 || *st.StepsPerHourNeeded != 500 {
		t.Fatalf("DST day: %s", mustJSON(t, st))
	}
}

func TestSetGoalHistoryAndChangeLog(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, local(2026, 6, 1, 9, 0))

	g1, err := f.svc.SetGoal(ctx, APIActor("rakazo"), GoalInput{Metric: "steps_daily", Kind: "min", Target: ptr(8000.0)})
	if err != nil {
		t.Fatal(err)
	}
	if g1.EffectiveFrom != "2026-06-01" || *g1.Target != 8000 || g1.Unit != "steps" || g1.Muscle != nil || g1.TargetMax != nil {
		t.Fatalf("g1 = %s", mustJSON(t, g1))
	}

	// Same day again replaces the row in place.
	f.clock.Advance(time.Hour)
	g2, err := f.svc.SetGoal(ctx, MCPActor("claude"), GoalInput{Metric: "steps_daily", Kind: "min", Target: ptr(9000.0)})
	if err != nil {
		t.Fatal(err)
	}
	if g2.ID != g1.ID || *g2.Target != 9000 {
		t.Fatalf("same-day replace: %s", mustJSON(t, g2))
	}

	// A later period and a scheduled future goal.
	f.clock.Set(local(2026, 7, 1, 9, 0))
	if _, err := f.svc.SetGoal(ctx, ActorUI, GoalInput{Metric: "steps_daily", Kind: "min", Target: ptr(10000.0)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SetGoal(ctx, ActorUI, GoalInput{Metric: "steps_daily", Kind: "min", Target: ptr(12000.0), EffectiveFrom: "2026-08-01"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SetGoal(ctx, ActorUI, GoalInput{Metric: "lifting_volume_weekly", Kind: "beat_previous"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SetGoal(ctx, ActorUI, GoalInput{Metric: "lifting_volume_weekly", Kind: "min", Target: ptr(30000.0), Muscle: "quads"}); err != nil {
		t.Fatal(err)
	}

	gv, err := f.svc.Goals(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	var current []string
	for _, g := range gv.Current {
		s := g.Metric + "=" + g.Kind
		if g.Target != nil {
			s += mustJSON(t, *g.Target)
		}
		if g.Muscle != nil {
			s += "@" + *g.Muscle
		}
		current = append(current, s)
	}
	if got := strings.Join(current, " "); got != "steps_daily=min10000 lifting_volume_weekly=beat_previous lifting_volume_weekly=min30000@quads" {
		t.Fatalf("current = %s", got)
	}
	if len(gv.History) != 5 {
		t.Fatalf("history has %d rows, want 5", len(gv.History))
	}
	noHistory, _ := f.svc.Goals(ctx, false)
	if noHistory.History != nil {
		t.Fatal("history returned without history=true")
	}

	// Status uses the goal in force on each day.
	st, _ := f.svc.StatusToday(ctx)
	if *st.Steps.Goal != 10000 {
		t.Fatalf("goal today = %v", *st.Steps.Goal)
	}
	f.clock.Set(local(2026, 8, 1, 9, 0))
	st, _ = f.svc.StatusToday(ctx)
	if *st.Steps.Goal != 12000 {
		t.Fatalf("scheduled goal = %v", *st.Steps.Goal)
	}

	entries, err := f.q.ListChangeLog(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 6 {
		t.Fatalf("%d change log entries, want 6", len(entries))
	}
	first := entries[len(entries)-1]
	if first.Actor != "api:rakazo" || first.Entity != "goal" || first.EntityKey != "steps_daily" || first.BeforeJson.Valid {
		t.Fatalf("first entry = %+v", first)
	}
	second := entries[len(entries)-2]
	if second.Actor != "mcp:claude" || !strings.Contains(second.BeforeJson.String, `"target":8000`) || !strings.Contains(second.AfterJson.String, `"target":9000`) {
		t.Fatalf("second entry = %+v", second)
	}
	if muscle := entries[0]; muscle.EntityKey != "lifting_volume_weekly:quads" || muscle.BeforeJson.Valid {
		t.Fatalf("muscle entry = %+v (before must not fall back to the all-muscle goal)", muscle)
	}
}

func TestSetGoalValidation(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, local(2026, 6, 1, 9, 0))
	tests := []struct {
		name  string
		in    GoalInput
		field string
	}{
		{"bad date", GoalInput{Metric: "steps_daily", Kind: "min", Target: ptr(1.0), EffectiveFrom: "June 1"}, "effective_from"},
		{"beat_previous on calories", GoalInput{Metric: "calories_daily", Kind: "beat_previous"}, "kind"},
		{"range inverted", GoalInput{Metric: "protein_g_daily", Kind: "range", Target: ptr(180.0), TargetMax: ptr(140.0)}, "target_max"},
		{"negative", GoalInput{Metric: "steps_daily", Kind: "min", Target: ptr(-1.0)}, "target"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := f.svc.SetGoal(ctx, ActorUI, tt.in)
			wantValidation(t, err, tt.field)
		})
	}
	// A bad date and a bad target are reported together.
	_, err := f.svc.SetGoal(ctx, ActorUI, GoalInput{Metric: "steps_daily", Kind: "min", Target: ptr(-1.0), EffectiveFrom: "nope"})
	wantValidation(t, err, "effective_from")
	wantValidation(t, err, "target")

	if n := count(t, f.db, `SELECT count(*) FROM goals`); n != 0 {
		t.Fatalf("invalid goals stored: %d", n)
	}
	if n := count(t, f.db, `SELECT count(*) FROM change_log`); n != 0 {
		t.Fatalf("invalid goals logged: %d", n)
	}
}

func TestUpdateSettings(t *testing.T) {
	ctx := context.Background()
	// 23:30 Chicago on Dec 3 is 06:30 Dec 4 in Berlin.
	f := newFixture(t, local(2026, 12, 3, 23, 30))

	if _, err := f.svc.UpdateSettings(ctx, APIActor("me"), SettingsUpdate{DayEndHour: ptr(25), WeekStart: ptr("someday")}); err == nil {
		t.Fatal("invalid update accepted")
	} else {
		wantValidation(t, err, "day_end_hour")
		wantValidation(t, err, "week_start")
	}

	got, err := f.svc.UpdateSettings(ctx, APIActor("me"), SettingsUpdate{
		Timezone: ptr("Europe/Berlin"), WeekStart: ptr("Sunday"), DayEndHour: ptr(21), SecondaryMuscleCredit: ptr(0.25),
		StepsSourcePriority: &[]string{"Garmin", "apple_health"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Timezone != "Europe/Berlin" || got.WeekStart != "sunday" || got.DayEndHour != 21 || got.SecondaryMuscleCredit != 0.25 ||
		strings.Join(got.StepsSourcePriority, ",") != "garmin,apple_health" {
		t.Fatalf("settings = %+v", got)
	}

	st, _ := f.svc.StatusToday(ctx)
	if st.Date != "2026-12-04" || st.Timezone != "Europe/Berlin" {
		t.Fatalf("time zone change not applied: %s", mustJSON(t, st))
	}

	// Unchanged values are not logged again; clearing a list is a change.
	if _, err := f.svc.UpdateSettings(ctx, APIActor("me"), SettingsUpdate{DayEndHour: ptr(21), StepsSourcePriority: &[]string{}}); err != nil {
		t.Fatal(err)
	}
	entries, _ := f.q.ListChangeLog(ctx, 100)
	if len(entries) != 6 {
		t.Fatalf("%d change log entries, want 6", len(entries))
	}
	last := entries[0]
	if last.EntityKey != "steps_source_priority" || last.BeforeJson.String != `["garmin","apple_health"]` || last.AfterJson.String != `[]` {
		t.Fatalf("last entry = %+v", last)
	}
	for _, e := range entries {
		if e.EntityKey == "day_end_hour" && (e.BeforeJson.String != "22" || e.AfterJson.String != "21") {
			t.Fatalf("day_end_hour entry = %+v", e)
		}
	}
}

func TestQuerySteps(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, local(2026, 12, 3, 12, 0))
	for _, in := range []StepsIngest{
		{Date: "2026-11-28", Steps: 4000, Source: "apple_health"},
		{Date: "2026-12-01", Steps: 9000, Source: "apple_health"},
		{Date: "2026-12-01", Steps: 9500, Source: "garmin"},
		{Date: "2026-12-03", Steps: 3000, Source: "apple_health"},
		{Date: "2026-11-01", Steps: 1, Source: "apple_health"}, // outside the default range
	} {
		if _, err := f.svc.IngestSteps(ctx, in); err != nil {
			t.Fatal(err)
		}
	}

	r, err := f.svc.QuerySteps(ctx, StepsQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if r.From != "2026-11-27" || r.To != "2026-12-03" || len(r.Days) != 7 || r.Total != 16500 || r.DaysWithData != 3 || r.DailyAverage != 2357.1 {
		t.Fatalf("default range: %s", mustJSON(t, r))
	}
	dec1 := r.Days[4]
	if dec1.Date != "2026-12-01" || dec1.Steps != 9500 || *dec1.Source != "garmin" || dec1.BySource["apple_health"] != 9000 {
		t.Fatalf("Dec 1 = %s", mustJSON(t, dec1))
	}
	if empty := r.Days[0]; empty.Steps != 0 || empty.Source != nil || len(empty.BySource) != 0 {
		t.Fatalf("empty day = %s", mustJSON(t, empty))
	}

	r, err = f.svc.QuerySteps(ctx, StepsQuery{From: "2026-12-01", To: "2026-12-01"})
	if err != nil || len(r.Days) != 1 || r.Total != 9500 {
		t.Fatalf("single day: %s %v", mustJSON(t, r), err)
	}

	for _, q := range []StepsQuery{{From: "2026-12-05", To: "2026-12-01"}, {From: "2025-01-01", To: "2026-12-01"}, {From: "yesterday"}} {
		if _, err := f.svc.QuerySteps(ctx, q); err == nil {
			t.Errorf("QuerySteps(%+v) succeeded", q)
		}
	}
}

func TestClearGoal(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, local(2026, 6, 1, 9, 0))
	set := func(in GoalInput) {
		t.Helper()
		if _, err := f.svc.SetGoal(ctx, ActorUI, in); err != nil {
			t.Fatal(err)
		}
	}
	set(GoalInput{Metric: "steps_daily", Kind: "min", Target: ptr(10000.0)})
	set(GoalInput{Metric: "steps_daily", Kind: "min", Target: ptr(12000.0), EffectiveFrom: "2026-09-01"})
	set(GoalInput{Metric: "lifting_volume_weekly", Kind: "beat_previous"})
	set(GoalInput{Metric: "lifting_volume_weekly", Kind: "min", Target: ptr(30000.0), Muscle: "quads"})

	// Remove the steps goal from July 1.
	f.clock.Set(local(2026, 7, 1, 9, 0))
	removed, err := f.svc.ClearGoal(ctx, APIActor("boss"), GoalClear{Metric: "steps_daily"})
	if err != nil {
		t.Fatal(err)
	}
	if removed.Kind != "none" || removed.Target != nil || removed.EffectiveFrom != "2026-07-01" {
		t.Fatalf("removal row = %s", mustJSON(t, removed))
	}
	st, _ := f.svc.StatusToday(ctx)
	if st.Steps.Goal != nil || st.Steps.Kind != nil || st.StepsPerHourNeeded != nil {
		t.Fatalf("status after removal: %s", mustJSON(t, st))
	}

	// Removing again is a 404: nothing is in force.
	if _, err := f.svc.ClearGoal(ctx, APIActor("boss"), GoalClear{Metric: "steps_daily"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second clear: %v, want ErrNotFound", err)
	}
	if _, err := f.svc.ClearGoal(ctx, ActorUI, GoalClear{Metric: "protein_g_daily"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("clear without goal: %v, want ErrNotFound", err)
	}

	// Earlier days keep their goal, and the scheduled change still happens...
	f.clock.Set(local(2026, 8, 31, 9, 0))
	if st, _ := f.svc.StatusToday(ctx); st.Steps.Goal != nil {
		t.Fatalf("Aug 31 should have no goal: %s", mustJSON(t, st))
	}
	f.clock.Set(local(2026, 9, 1, 9, 0))
	if st, _ := f.svc.StatusToday(ctx); st.Steps.Goal == nil || *st.Steps.Goal != 12000 {
		t.Fatalf("scheduled goal should apply: %s", mustJSON(t, st))
	}
	// ...unless it is cleared on its own date, which cancels it.
	if _, err := f.svc.ClearGoal(ctx, ActorUI, GoalClear{Metric: "steps_daily", EffectiveFrom: "2026-09-01"}); err != nil {
		t.Fatal(err)
	}
	if st, _ := f.svc.StatusToday(ctx); st.Steps.Goal != nil {
		t.Fatalf("cancelled goal still applies: %s", mustJSON(t, st))
	}

	// Removing the quads override leaves the all-muscle lifting goal.
	if _, err := f.svc.ClearGoal(ctx, ActorUI, GoalClear{Metric: "lifting_volume_weekly", Muscle: "quads"}); err != nil {
		t.Fatal(err)
	}
	gv, err := f.svc.Goals(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(gv.Current) != 1 || gv.Current[0].Kind != "beat_previous" || gv.Current[0].Muscle != nil {
		t.Fatalf("current goals = %s", mustJSON(t, gv.Current))
	}
	nones := 0
	for _, g := range gv.History {
		if g.Kind == "none" {
			nones++
		}
	}
	if len(gv.History) != 6 || nones != 3 {
		t.Fatalf("history = %s", mustJSON(t, gv.History))
	}

	// Each removal is in the change log with the goal it removed.
	rows, err := f.q.ListChangeLog(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	var julyRemoval db.ChangeLog
	for _, r := range rows {
		if r.Actor == "api:boss" {
			julyRemoval = r
		}
	}
	if !strings.Contains(julyRemoval.BeforeJson.String, `"target":10000`) || !strings.Contains(julyRemoval.AfterJson.String, `"kind":"none"`) {
		t.Fatalf("removal change log = %+v", julyRemoval)
	}

	// Validation.
	_, err = f.svc.ClearGoal(ctx, ActorUI, GoalClear{Metric: "steps_daily", Muscle: "quads", EffectiveFrom: "soon"})
	wantValidation(t, err, "effective_from")
	wantValidation(t, err, "muscle")
}

func TestIngestStepsRoundsFractionalCounts(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, local(2026, 12, 3, 15, 0))
	for _, tt := range []struct {
		in   float64
		want int64
	}{{7350.0, 7350}, {7350.4, 7350}, {7350.5, 7351}} {
		res, err := f.svc.IngestSteps(ctx, StepsIngest{Steps: tt.in, Source: "apple_health"})
		if err != nil || res.SourceSteps != tt.want {
			t.Errorf("steps %v stored as %d (%v), want %d", tt.in, res.SourceSteps, err, tt.want)
		}
	}
	_, err := f.svc.IngestSteps(ctx, StepsIngest{Steps: math.NaN(), Source: "x"})
	wantValidation(t, err, "steps")
}
