// SPDX-License-Identifier: AGPL-3.0-or-later

package domain

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"
)

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func d(s string) Date {
	date, err := ParseDate(s)
	if err != nil {
		panic(err)
	}
	return date
}

func ptr[T any](v T) *T { return &v }

func TestParseDate(t *testing.T) {
	for _, ok := range []string{"2026-12-03", "2024-02-29"} {
		if got, err := ParseDate(ok); err != nil || got.String() != ok {
			t.Errorf("ParseDate(%q) = %v, %v", ok, got, err)
		}
	}
	for _, bad := range []string{"", "2026-2-3", "2026-02-30", "2025-02-29", "03/12/2026", "2026-12-03T00:00:00Z"} {
		if _, err := ParseDate(bad); err == nil {
			t.Errorf("ParseDate(%q) succeeded", bad)
		}
	}
}

func TestDateArithmetic(t *testing.T) {
	a := d("2026-03-07")
	if got := a.AddDays(2).String(); got != "2026-03-09" {
		t.Errorf("AddDays across DST weekend = %s", got)
	}
	if got := d("2026-12-31").AddDays(1).String(); got != "2027-01-01" {
		t.Errorf("AddDays across year = %s", got)
	}
	if n := d("2026-03-01").DaysUntil(d("2026-04-01")); n != 31 {
		t.Errorf("DaysUntil = %d, want 31", n)
	}
	if n := d("2026-04-01").DaysUntil(d("2026-03-01")); n != -31 {
		t.Errorf("DaysUntil backwards = %d, want -31", n)
	}
	if !a.Before(a.AddDays(1)) || !a.AddDays(1).After(a) || a.Compare(d("2026-03-07")) != 0 {
		t.Error("comparison broken")
	}
	if d("2026-12-07").Weekday() != time.Monday {
		t.Error("2026-12-07 should be a Monday")
	}
}

func TestDateOf(t *testing.T) {
	chicago := mustLoc(t, "America/Chicago")
	tests := []struct {
		instant time.Time
		want    string
	}{
		// 23:30 local on Dec 3 is already Dec 4 in UTC.
		{time.Date(2026, 12, 4, 5, 30, 0, 0, time.UTC), "2026-12-03"},
		{time.Date(2026, 12, 4, 6, 0, 0, 0, time.UTC), "2026-12-04"},
		// Spring forward: 2026-03-08 02:00 CST -> 03:00 CDT.
		{time.Date(2026, 3, 8, 7, 59, 0, 0, time.UTC), "2026-03-08"},
		{time.Date(2026, 3, 9, 4, 59, 0, 0, time.UTC), "2026-03-08"}, // 23:59 CDT
		{time.Date(2026, 3, 9, 5, 0, 0, 0, time.UTC), "2026-03-09"},
	}
	for _, tt := range tests {
		if got := DateOf(tt.instant, chicago).String(); got != tt.want {
			t.Errorf("DateOf(%v) = %s, want %s", tt.instant, got, tt.want)
		}
	}
}

func TestTimeLeft(t *testing.T) {
	chicago := mustLoc(t, "America/Chicago")
	at := func(y int, m time.Month, day, h, mi int) time.Time {
		return time.Date(y, m, day, h, mi, 0, 0, chicago)
	}
	tests := []struct {
		name   string
		now    time.Time
		endH   int
		want   time.Duration
		reason string
	}{
		{"ordinary afternoon", at(2026, 12, 3, 14, 30), 22, 7*time.Hour + 30*time.Minute, ""},
		{"exactly at day end", at(2026, 12, 3, 22, 0), 22, 0, ""},
		{"after day end", at(2026, 12, 3, 23, 15), 22, 0, ""},
		{"midnight end", at(2026, 12, 3, 23, 15), 24, 45 * time.Minute, ""},
		{"spring forward loses an hour", at(2026, 3, 8, 1, 0), 22, 20 * time.Hour, "02:00-03:00 does not exist"},
		{"fall back gains an hour", at(2026, 11, 1, 0, 30), 22, 22*time.Hour + 30*time.Minute, "01:00-02:00 happens twice"},
		{"after DST switch, same day", at(2026, 3, 8, 12, 0), 22, 10 * time.Hour, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := TimeLeft(tt.now, chicago, tt.endH); got != tt.want {
				t.Errorf("TimeLeft = %v, want %v %s", got, tt.want, tt.reason)
			}
		})
	}
}

func TestPerHourNeeded(t *testing.T) {
	tests := []struct {
		remaining float64
		left      time.Duration
		want      float64
		ok        bool
	}{
		{2000, 4 * time.Hour, 500, true},
		{0, 4 * time.Hour, 0, true},
		{0, 0, 0, true},
		{2000, 0, 0, false},
		{1500, 90 * time.Minute, 1000, true},
	}
	for _, tt := range tests {
		got, ok := PerHourNeeded(tt.remaining, tt.left)
		if got != tt.want || ok != tt.ok {
			t.Errorf("PerHourNeeded(%v, %v) = %v, %v; want %v, %v", tt.remaining, tt.left, got, ok, tt.want, tt.ok)
		}
	}
}

func TestEvaluateDaily(t *testing.T) {
	minGoal := &Goal{Kind: KindMin, Target: 10000}
	maxGoal := &Goal{Kind: KindMax, Target: 2200}
	rangeGoal := &Goal{Kind: KindRange, Target: 140, TargetMax: 180}
	tests := []struct {
		name string
		goal *Goal
		cur  float64
		want DailyStatus
	}{
		{"no goal", nil, 5000, DailyStatus{Current: 5000}},
		{"min below", minGoal, 8000, DailyStatus{HasGoal: true, Kind: KindMin, Goal: 10000, Current: 8000, Remaining: 2000}},
		{"min exactly", minGoal, 10000, DailyStatus{HasGoal: true, Kind: KindMin, Goal: 10000, Current: 10000, Met: true}},
		{"min above is not over", minGoal, 12000, DailyStatus{HasGoal: true, Kind: KindMin, Goal: 10000, Current: 12000, Met: true}},
		{"max under", maxGoal, 1800, DailyStatus{HasGoal: true, Kind: KindMax, Goal: 2200, Current: 1800, Headroom: 400, Met: true}},
		{"max exactly", maxGoal, 2200, DailyStatus{HasGoal: true, Kind: KindMax, Goal: 2200, Current: 2200, Met: true}},
		{"max over", maxGoal, 2500, DailyStatus{HasGoal: true, Kind: KindMax, Goal: 2200, Current: 2500, Over: true}},
		{"range below", rangeGoal, 100, DailyStatus{HasGoal: true, Kind: KindRange, Goal: 140, GoalMax: 180, Current: 100, Remaining: 40, Headroom: 80}},
		{"range inside", rangeGoal, 150, DailyStatus{HasGoal: true, Kind: KindRange, Goal: 140, GoalMax: 180, Current: 150, Headroom: 30, Met: true}},
		{"range upper bound", rangeGoal, 180, DailyStatus{HasGoal: true, Kind: KindRange, Goal: 140, GoalMax: 180, Current: 180, Met: true}},
		{"range above", rangeGoal, 200, DailyStatus{HasGoal: true, Kind: KindRange, Goal: 140, GoalMax: 180, Current: 200, Over: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := EvaluateDaily(tt.goal, tt.cur); got != tt.want {
				t.Errorf("got %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

func TestValidateGoal(t *testing.T) {
	day := d("2026-12-03")
	tests := []struct {
		name      string
		spec      GoalSpec
		wantField string // "" means valid
	}{
		{"steps min", GoalSpec{Metric: "steps_daily", Kind: "min", Target: ptr(10000.0), EffectiveFrom: day}, ""},
		{"calories max", GoalSpec{Metric: "calories_daily", Kind: "max", Target: ptr(2200.0), EffectiveFrom: day}, ""},
		{"protein range", GoalSpec{Metric: "protein_g_daily", Kind: "range", Target: ptr(140.0), TargetMax: ptr(180.0), EffectiveFrom: day}, ""},
		{"range equal bounds", GoalSpec{Metric: "protein_g_daily", Kind: "range", Target: ptr(150.0), TargetMax: ptr(150.0), EffectiveFrom: day}, ""},
		{"lifting beat_previous", GoalSpec{Metric: "lifting_volume_weekly", Kind: "beat_previous", EffectiveFrom: day}, ""},
		{"lifting per muscle", GoalSpec{Metric: "lifting_volume_weekly", Kind: "min", Target: ptr(20000.0), Muscle: "Quads", EffectiveFrom: day}, ""},
		{"unknown metric", GoalSpec{Metric: "sleep", Kind: "min", Target: ptr(8.0), EffectiveFrom: day}, "metric"},
		{"unknown kind", GoalSpec{Metric: "steps_daily", Kind: "exact", Target: ptr(1.0), EffectiveFrom: day}, "kind"},
		{"beat_previous on steps", GoalSpec{Metric: "steps_daily", Kind: "beat_previous", EffectiveFrom: day}, "kind"},
		{"missing target", GoalSpec{Metric: "steps_daily", Kind: "min", EffectiveFrom: day}, "target"},
		{"zero target", GoalSpec{Metric: "steps_daily", Kind: "min", Target: ptr(0.0), EffectiveFrom: day}, "target"},
		{"negative target", GoalSpec{Metric: "steps_daily", Kind: "min", Target: ptr(-5.0), EffectiveFrom: day}, "target"},
		{"NaN target", GoalSpec{Metric: "steps_daily", Kind: "min", Target: ptr(math.NaN()), EffectiveFrom: day}, "target"},
		{"huge target", GoalSpec{Metric: "steps_daily", Kind: "min", Target: ptr(1e12), EffectiveFrom: day}, "target"},
		{"target_max on min", GoalSpec{Metric: "steps_daily", Kind: "min", Target: ptr(1.0), TargetMax: ptr(2.0), EffectiveFrom: day}, "target_max"},
		{"range missing max", GoalSpec{Metric: "protein_g_daily", Kind: "range", Target: ptr(140.0), EffectiveFrom: day}, "target_max"},
		{"range inverted", GoalSpec{Metric: "protein_g_daily", Kind: "range", Target: ptr(180.0), TargetMax: ptr(140.0), EffectiveFrom: day}, "target_max"},
		{"beat_previous with target", GoalSpec{Metric: "lifting_volume_weekly", Kind: "beat_previous", Target: ptr(1.0), EffectiveFrom: day}, "target"},
		{"muscle on steps", GoalSpec{Metric: "steps_daily", Kind: "min", Target: ptr(1.0), Muscle: "quads", EffectiveFrom: day}, "muscle"},
		{"unknown muscle", GoalSpec{Metric: "lifting_volume_weekly", Kind: "beat_previous", Muscle: "neck", EffectiveFrom: day}, "muscle"},
		{"no effective_from", GoalSpec{Metric: "steps_daily", Kind: "min", Target: ptr(1.0)}, "effective_from"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, err := ValidateGoal(tt.spec)
			if tt.wantField == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if g.Muscle != "" && g.Muscle != MuscleQuads {
					t.Errorf("muscle not normalised: %q", g.Muscle)
				}
				return
			}
			var ve *ValidationError
			if !errors.As(err, &ve) {
				t.Fatalf("err = %v, want *ValidationError", err)
			}
			found := false
			for _, f := range ve.Fields {
				found = found || f.Field == tt.wantField
			}
			if !found {
				t.Errorf("errors %v do not mention %q", ve.Fields, tt.wantField)
			}
		})
	}
}

func TestResolveGoal(t *testing.T) {
	created := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	goals := []Goal{
		{ID: 1, Metric: MetricStepsDaily, Kind: KindMin, Target: 8000, EffectiveFrom: d("2026-01-01"), CreatedAt: created},
		{ID: 2, Metric: MetricStepsDaily, Kind: KindMin, Target: 10000, EffectiveFrom: d("2026-06-01"), CreatedAt: created.AddDate(0, 5, 0)},
		// Entered later but back-dated: applies from 2026-03-01.
		{ID: 3, Metric: MetricStepsDaily, Kind: KindMin, Target: 9000, EffectiveFrom: d("2026-03-01"), CreatedAt: created.AddDate(0, 8, 0)},
		// Scheduled for the future.
		{ID: 4, Metric: MetricStepsDaily, Kind: KindMin, Target: 12000, EffectiveFrom: d("2027-01-01"), CreatedAt: created.AddDate(0, 9, 0)},
		{ID: 5, Metric: MetricCaloriesDaily, Kind: KindMax, Target: 2200, EffectiveFrom: d("2026-01-01"), CreatedAt: created},
		{ID: 10, Metric: MetricLiftingVolumeWeekly, Kind: KindBeatPrevious, EffectiveFrom: d("2026-01-01"), CreatedAt: created},
		{ID: 11, Metric: MetricLiftingVolumeWeekly, Kind: KindMin, Target: 30000, Muscle: MuscleQuads, EffectiveFrom: d("2026-05-01"), CreatedAt: created},
	}
	tests := []struct {
		name   string
		metric Metric
		muscle Muscle
		day    string
		wantID int64 // 0 means no goal
	}{
		{"before any goal", MetricStepsDaily, "", "2025-12-31", 0},
		{"first day of first goal", MetricStepsDaily, "", "2026-01-01", 1},
		{"day before back-dated change", MetricStepsDaily, "", "2026-02-28", 1},
		{"back-dated change applies", MetricStepsDaily, "", "2026-03-01", 3},
		{"day before later change", MetricStepsDaily, "", "2026-05-31", 3},
		{"later change applies", MetricStepsDaily, "", "2026-06-01", 2},
		{"future goal not yet", MetricStepsDaily, "", "2026-12-31", 2},
		{"future goal arrives", MetricStepsDaily, "", "2027-01-01", 4},
		{"other metric independent", MetricCaloriesDaily, "", "2026-12-03", 5},
		{"no protein goal", MetricProteinDaily, "", "2026-12-03", 0},
		{"muscle falls back to all-muscle goal before override", MetricLiftingVolumeWeekly, MuscleQuads, "2026-04-30", 10},
		{"muscle override applies", MetricLiftingVolumeWeekly, MuscleQuads, "2026-05-01", 11},
		{"other muscle uses all-muscle goal", MetricLiftingVolumeWeekly, MuscleChest, "2026-05-01", 10},
		{"all-muscle query ignores overrides", MetricLiftingVolumeWeekly, "", "2026-05-01", 10},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, ok := ResolveGoal(goals, tt.metric, tt.muscle, d(tt.day))
			var gotID int64
			if ok {
				gotID = g.ID
			}
			if gotID != tt.wantID {
				t.Errorf("resolved goal %d, want %d", gotID, tt.wantID)
			}
		})
	}
}

func TestResolveGoalSameDayTieBreak(t *testing.T) {
	day := d("2026-06-01")
	c := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	goals := []Goal{
		{ID: 1, Metric: MetricStepsDaily, Target: 1, EffectiveFrom: day, CreatedAt: c.Add(time.Hour)},
		{ID: 2, Metric: MetricStepsDaily, Target: 2, EffectiveFrom: day, CreatedAt: c},
		{ID: 3, Metric: MetricStepsDaily, Target: 3, EffectiveFrom: day, CreatedAt: c.Add(time.Hour)},
	}
	if g, _ := ResolveGoal(goals, MetricStepsDaily, "", day); g.ID != 3 {
		t.Errorf("got goal %d, want 3 (latest created, then highest id)", g.ID)
	}
}

func TestEffectiveSteps(t *testing.T) {
	counts := []SourceSteps{{"apple_health", 8000}, {"garmin", 9500}, {"fitbit", 9500}}
	tests := []struct {
		name       string
		counts     []SourceSteps
		priority   []string
		wantSteps  int64
		wantSource string
	}{
		{"no data", nil, nil, 0, ""},
		{"max across sources, tie to first name", counts, nil, 9500, "fitbit"},
		{"priority wins even if lower", counts, []string{"apple_health"}, 8000, "apple_health"},
		{"first available priority", counts, []string{"oura", "garmin", "apple_health"}, 9500, "garmin"},
		{"priority sources missing falls back to max", counts, []string{"oura"}, 9500, "fitbit"},
		{"zero count from priority source still counts", []SourceSteps{{"a", 0}, {"b", 50}}, []string{"a"}, 0, "a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			steps, src := EffectiveSteps(tt.counts, tt.priority)
			if steps != tt.wantSteps || src != tt.wantSource {
				t.Errorf("got %d from %q, want %d from %q", steps, src, tt.wantSteps, tt.wantSource)
			}
		})
	}
}

func TestSettingsRoundTrip(t *testing.T) {
	berlin := mustLoc(t, "Europe/Berlin")
	s := Settings{Location: berlin, WeekStart: time.Sunday, DayEndHour: 21, SecondaryMuscleCredit: 0.25, StepsSourcePriority: []string{"garmin", "apple_health"}}
	got, err := DecodeSettings(s.Encode(), DefaultSettings(time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if got.Location.String() != "Europe/Berlin" || got.WeekStart != time.Sunday || got.DayEndHour != 21 ||
		got.SecondaryMuscleCredit != 0.25 || strings.Join(got.StepsSourcePriority, ",") != "garmin,apple_health" {
		t.Fatalf("round trip = %+v", got)
	}

	def, err := DecodeSettings(map[string]string{}, DefaultSettings(berlin))
	if err != nil || def.DayEndHour != 22 || def.WeekStart != time.Monday || def.SecondaryMuscleCredit != 0.5 || len(def.StepsSourcePriority) != 0 {
		t.Fatalf("defaults = %+v, %v", def, err)
	}
}

func TestDecodeSettingsErrors(t *testing.T) {
	tests := map[string]string{
		SettingTimezone:              "Mars/Base",
		SettingWeekStart:             "funday",
		SettingDayEndHour:            "25",
		SettingSecondaryMuscleCredit: "1.5",
		SettingStepsSourcePriority:   "garmin,Bad Name",
	}
	for key, value := range tests {
		_, err := DecodeSettings(map[string]string{key: value}, DefaultSettings(time.UTC))
		var ve *ValidationError
		if !errors.As(err, &ve) || ve.Fields[0].Field != key {
			t.Errorf("%s=%q: err = %v", key, value, err)
		}
	}
	if _, err := NormalizeSourceList([]string{"a", "A"}); err == nil {
		t.Error("duplicate source accepted")
	}
	if s, err := NormalizeSource(" Apple_Health "); err != nil || s != "apple_health" {
		t.Errorf("NormalizeSource = %q, %v", s, err)
	}
}

func TestResolveGoalWithRemovals(t *testing.T) {
	c := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	goals := []Goal{
		{ID: 1, Metric: MetricStepsDaily, Kind: KindMin, Target: 8000, EffectiveFrom: d("2026-01-01"), CreatedAt: c},
		{ID: 2, Metric: MetricStepsDaily, Kind: KindNone, EffectiveFrom: d("2026-03-01"), CreatedAt: c},
		{ID: 3, Metric: MetricStepsDaily, Kind: KindMin, Target: 9000, EffectiveFrom: d("2026-05-01"), CreatedAt: c},
		{ID: 10, Metric: MetricLiftingVolumeWeekly, Kind: KindBeatPrevious, EffectiveFrom: d("2026-01-01"), CreatedAt: c},
		{ID: 11, Metric: MetricLiftingVolumeWeekly, Kind: KindMin, Target: 30000, Muscle: MuscleQuads, EffectiveFrom: d("2026-02-01"), CreatedAt: c},
		{ID: 12, Metric: MetricLiftingVolumeWeekly, Kind: KindNone, Muscle: MuscleQuads, EffectiveFrom: d("2026-04-01"), CreatedAt: c},
		{ID: 13, Metric: MetricLiftingVolumeWeekly, Kind: KindMin, Target: 20000, Muscle: MuscleChest, EffectiveFrom: d("2026-02-01"), CreatedAt: c},
		{ID: 14, Metric: MetricLiftingVolumeWeekly, Kind: KindNone, EffectiveFrom: d("2026-06-01"), CreatedAt: c},
	}
	tests := []struct {
		name   string
		metric Metric
		muscle Muscle
		day    string
		wantID int64
	}{
		{"before removal", MetricStepsDaily, "", "2026-02-28", 1},
		{"removed", MetricStepsDaily, "", "2026-03-01", 0},
		{"still removed", MetricStepsDaily, "", "2026-04-30", 0},
		{"set again after removal", MetricStepsDaily, "", "2026-05-01", 3},
		{"muscle override in force", MetricLiftingVolumeWeekly, MuscleQuads, "2026-03-15", 11},
		{"removed override falls back to all-muscle goal", MetricLiftingVolumeWeekly, MuscleQuads, "2026-04-01", 10},
		{"all-muscle goal removed, removed override has nothing to fall back to", MetricLiftingVolumeWeekly, MuscleQuads, "2026-06-01", 0},
		{"all-muscle goal removed, other override still applies", MetricLiftingVolumeWeekly, MuscleChest, "2026-06-01", 13},
		{"all-muscle goal removed", MetricLiftingVolumeWeekly, "", "2026-06-01", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, ok := ResolveGoal(goals, tt.metric, tt.muscle, d(tt.day))
			var got int64
			if ok {
				got = g.ID
			}
			if got != tt.wantID {
				t.Errorf("resolved goal %d, want %d", got, tt.wantID)
			}
		})
	}

	// LatestGoal sees the removal marker itself and never falls back.
	if g, ok := LatestGoal(goals, MetricLiftingVolumeWeekly, MuscleQuads, d("2026-04-01")); !ok || g.ID != 12 {
		t.Errorf("LatestGoal = %d, %v; want 12", g.ID, ok)
	}
	if _, ok := LatestGoal(goals, MetricLiftingVolumeWeekly, MuscleBack, d("2026-04-01")); ok {
		t.Error("LatestGoal fell back to the all-muscle goal")
	}
}

func TestValidateGoalClear(t *testing.T) {
	day := d("2026-12-03")
	if g, err := ValidateGoalClear("lifting_volume_weekly", " Quads ", day); err != nil || g.Kind != KindNone || g.Muscle != MuscleQuads {
		t.Fatalf("valid clear = %+v, %v", g, err)
	}
	tests := []struct {
		metric, muscle string
		day            Date
		field          string
	}{
		{"sleep", "", day, "metric"},
		{"steps_daily", "quads", day, "muscle"},
		{"lifting_volume_weekly", "neck", day, "muscle"},
		{"steps_daily", "", Date{}, "effective_from"},
	}
	for _, tt := range tests {
		_, err := ValidateGoalClear(tt.metric, tt.muscle, tt.day)
		var ve *ValidationError
		if !errors.As(err, &ve) || ve.Fields[0].Field != tt.field {
			t.Errorf("ValidateGoalClear(%q, %q) = %v, want error on %s", tt.metric, tt.muscle, err, tt.field)
		}
	}
	// "none" can't be set directly.
	if _, err := ValidateGoal(GoalSpec{Metric: "steps_daily", Kind: "none", EffectiveFrom: day}); err == nil || !strings.Contains(err.Error(), "clear it") {
		t.Errorf("kind none accepted or unhelpful: %v", err)
	}
}

func TestLogicalDate(t *testing.T) {
	chicago := mustLoc(t, "America/Chicago")
	at := func(y int, m time.Month, d, h, mi int) time.Time { return time.Date(y, m, d, h, mi, 0, 0, chicago) }
	tests := []struct {
		name   string
		t      time.Time
		offset int
		want   string
	}{
		{"midnight boundary", at(2026, 5, 14, 0, 30), 0, "2026-05-14"},
		{"before a 04:00 start", at(2026, 5, 14, 3, 59), 240, "2026-05-13"},
		{"at a 04:00 start", at(2026, 5, 14, 4, 0), 240, "2026-05-14"},
		{"before a 01:30 start", at(2026, 5, 14, 1, 29), 90, "2026-05-13"},
		{"first of the month", at(2026, 6, 1, 2, 0), 240, "2026-05-31"},
		// 2026-03-08 springs forward at 02:00; 03:30 is wall-clock 03:30
		// even though only 2.5 hours have passed since midnight.
		{"spring forward", at(2026, 3, 8, 3, 30), 210, "2026-03-08"},
		{"fall back", at(2026, 11, 1, 1, 30), 120, "2026-10-31"},
		// 09:00 UTC is 04:00 in Chicago (CDT, UTC-5).
		{"other zone instant", time.Date(2026, 5, 14, 9, 0, 0, 0, time.UTC), 240, "2026-05-14"},
		{"other zone instant before start", time.Date(2026, 5, 14, 8, 59, 0, 0, time.UTC), 240, "2026-05-13"},
	}
	for _, tt := range tests {
		if got := LogicalDate(tt.t, chicago, tt.offset).String(); got != tt.want {
			t.Errorf("%s: LogicalDate(%v, %d) = %s, want %s", tt.name, tt.t, tt.offset, got, tt.want)
		}
	}
}

func TestNutrientsValidateAndTotals(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	tests := []struct {
		name       string
		n          Nutrients
		requireOne bool
		wantFields []string
	}{
		{"ok", Nutrients{Calories: f(250), ProteinG: f(0)}, true, nil},
		{"empty allowed", Nutrients{}, false, nil},
		{"empty required", Nutrients{}, true, []string{"e.calories"}},
		{"negative", Nutrients{ProteinG: f(-1)}, true, []string{"e.protein_g"}},
		{"too much", Nutrients{Calories: f(20001), FatG: f(2001)}, true, []string{"e.calories", "e.fat_g"}},
		{"NaN", Nutrients{CarbsG: f(math.NaN())}, true, []string{"e.carbs_g"}},
	}
	for _, tt := range tests {
		var v Validator
		tt.n.Validate(&v, "e.", tt.requireOne)
		var got []string
		var ve *ValidationError
		if errors.As(v.Err(), &ve) {
			for _, fe := range ve.Fields {
				got = append(got, fe.Field)
			}
		}
		if strings.Join(got, ",") != strings.Join(tt.wantFields, ",") {
			t.Errorf("%s: fields %v, want %v", tt.name, got, tt.wantFields)
		}
	}

	var tot NutritionTotals
	tot.Add(Nutrients{Calories: f(100), ProteinG: f(10)})
	tot.Add(Nutrients{Calories: f(50.5), FatG: f(3)})
	tot.Add(Nutrients{})
	if tot != (NutritionTotals{Calories: 150.5, ProteinG: 10, FatG: 3, Entries: 3}) {
		t.Errorf("totals = %+v", tot)
	}
}
