// SPDX-License-Identifier: AGPL-3.0-or-later

package domain

import (
	"math"
	"strconv"
	"testing"
	"time"
)

func TestExerciseKeyAndToLb(t *testing.T) {
	if got := ExerciseKey("  Barbell   BENCH\tPress "); got != "barbell bench press" {
		t.Errorf("ExerciseKey = %q", got)
	}
	if got := ToLb(100, UnitKg); got != 220.4623 {
		t.Errorf("100 kg = %v lb", got)
	}
	if got := ToLb(135, UnitLb); got != 135 {
		t.Errorf("135 lb = %v lb", got)
	}
}

func TestWeekStartDate(t *testing.T) {
	tests := []struct {
		day       string
		weekStart time.Weekday
		want      string
	}{
		{"2026-12-03", time.Monday, "2026-11-30"}, // Thursday
		{"2026-12-03", time.Sunday, "2026-11-29"},
		{"2026-11-30", time.Monday, "2026-11-30"}, // the start day itself
		{"2026-11-30", time.Sunday, "2026-11-29"},
		{"2026-12-06", time.Monday, "2026-11-30"}, // Sunday ends a Monday week...
		{"2026-12-06", time.Sunday, "2026-12-06"}, // ...and starts a Sunday one
		{"2027-01-01", time.Monday, "2026-12-28"}, // across a year
		{"2026-12-05", time.Saturday, "2026-12-05"},
	}
	for _, tt := range tests {
		d, _ := ParseDate(tt.day)
		if got := WeekStartDate(d, tt.weekStart).String(); got != tt.want {
			t.Errorf("WeekStartDate(%s, %s) = %s, want %s", tt.day, tt.weekStart, got, tt.want)
		}
	}
}

func TestWeekBoundsFor(t *testing.T) {
	chicago := mustLoc(t, "America/Chicago")
	at := func(y int, m time.Month, d, h int) time.Time { return time.Date(y, m, d, h, 0, 0, 0, chicago) }
	day := func(s string) Date { d, _ := ParseDate(s); return d }

	t.Run("monday start, mid-week", func(t *testing.T) {
		b := WeekBoundsFor(day("2026-12-03"), time.Monday, chicago, at(2026, 12, 3, 18))
		want := WeekBounds{
			Start: at(2026, 11, 30, 0), End: at(2026, 12, 7, 0), Point: at(2026, 12, 3, 18),
			LastStart: at(2026, 11, 23, 0), LastPoint: at(2026, 11, 26, 18), HistoryStart: at(2026, 11, 2, 0),
		}
		checkBounds(t, b, want)
	})
	t.Run("sunday start, mid-week", func(t *testing.T) {
		b := WeekBoundsFor(day("2026-12-03"), time.Sunday, chicago, at(2026, 12, 3, 18))
		want := WeekBounds{
			Start: at(2026, 11, 29, 0), End: at(2026, 12, 6, 0), Point: at(2026, 12, 3, 18),
			LastStart: at(2026, 11, 22, 0), LastPoint: at(2026, 11, 26, 18), HistoryStart: at(2026, 11, 1, 0),
		}
		checkBounds(t, b, want)
	})
	t.Run("a past week is compared whole", func(t *testing.T) {
		b := WeekBoundsFor(day("2026-11-25"), time.Monday, chicago, at(2026, 12, 3, 18))
		if !b.Point.Equal(at(2026, 11, 30, 0)) || !b.LastPoint.Equal(at(2026, 11, 23, 0)) {
			t.Errorf("point %v, last point %v", b.Point, b.LastPoint)
		}
	})
	t.Run("first instant of the week", func(t *testing.T) {
		b := WeekBoundsFor(day("2026-11-30"), time.Monday, chicago, at(2026, 11, 30, 0))
		if !b.Point.Equal(b.Start) || !b.LastPoint.Equal(b.LastStart) {
			t.Errorf("point %v, last point %v", b.Point, b.LastPoint)
		}
	})
	t.Run("last week held the spring-forward Sunday", func(t *testing.T) {
		// DST began Sunday 2026-03-08. Last week (Mar 2-8) was 167 hours long;
		// the same point is the same weekday and wall-clock time, not 168 h ago.
		b := WeekBoundsFor(day("2026-03-11"), time.Monday, chicago, at(2026, 3, 11, 10))
		if !b.LastPoint.Equal(at(2026, 3, 4, 10)) {
			t.Errorf("last point = %v, want Wed Mar 4 10:00 CST", b.LastPoint)
		}
		if got := b.Start.Sub(b.LastStart); got != 167*time.Hour {
			t.Errorf("last week lasted %v", got)
		}
	})
	t.Run("sunday start, this week holds the spring-forward Sunday", func(t *testing.T) {
		b := WeekBoundsFor(day("2026-03-08"), time.Sunday, chicago, at(2026, 3, 8, 12))
		if !b.Start.Equal(at(2026, 3, 8, 0)) || !b.LastPoint.Equal(at(2026, 3, 1, 12)) {
			t.Errorf("start %v, last point %v", b.Start, b.LastPoint)
		}
	})
}

func checkBounds(t *testing.T, got, want WeekBounds) {
	t.Helper()
	for _, f := range []struct {
		name      string
		got, want time.Time
	}{
		{"Start", got.Start, want.Start}, {"End", got.End, want.End}, {"Point", got.Point, want.Point},
		{"LastStart", got.LastStart, want.LastStart}, {"LastPoint", got.LastPoint, want.LastPoint},
		{"HistoryStart", got.HistoryStart, want.HistoryStart},
	} {
		if !f.got.Equal(f.want) {
			t.Errorf("%s = %v, want %v", f.name, f.got, f.want)
		}
	}
}

var (
	bench = []MuscleRole{{"chest", RolePrimary}, {"triceps", RoleSecondary}, {"shoulders", RoleSecondary}}
	squat = []MuscleRole{{"quads", RolePrimary}, {"glutes", RoleSecondary}}
)

func utc(m time.Month, d, h int) time.Time { return time.Date(2026, m, d, h, 0, 0, 0, time.UTC) }

func lift(at time.Time, reps int64, lb float64, muscles []MuscleRole) LiftSet {
	return LiftSet{At: at, Reps: reps, WeightLb: lb, Muscles: muscles}
}

func row(t *testing.T, rows []MuscleDelta, m Muscle) MuscleDelta {
	t.Helper()
	for _, r := range rows {
		if r.Muscle == m {
			return r
		}
	}
	t.Fatalf("no row for %q", m)
	return MuscleDelta{}
}

func sets(n *int) string {
	if n == nil {
		return "nil"
	}
	return strconv.Itoa(*n)
}

// The week of Monday 2026-11-30, at Thursday noon.
func TestWeekDelta(t *testing.T) {
	d, _ := ParseDate("2026-12-03")
	b := WeekBoundsFor(d, time.Monday, time.UTC, utc(12, 3, 12))
	warmup := lift(utc(11, 30, 9), 10, 45, bench)
	warmup.Warmup = true
	in := []LiftSet{
		lift(utc(10, 1, 12), 10, 1000, bench), // before the 4-week history: ignored
		lift(utc(11, 10, 12), 10, 80, bench),  // history only
		lift(utc(11, 10, 12), 10, 80, bench),
		lift(utc(11, 23, 10), 10, 100, bench), // last week, before the same point
		lift(utc(11, 25, 10), 10, 100, bench),
		lift(utc(11, 27, 10), 5, 200, squat),                         // last week, after the same point
		lift(utc(11, 29, 23), 10, 50, nil),                           // unmapped: only in the all row
		warmup,                                                       // no volume
		lift(utc(11, 30, 10), 10, 100, bench),                        // this week
		lift(utc(12, 3, 8), 5, 200, squat),                           //
		lift(utc(12, 3, 9), 10, 50, nil),                             //
		lift(utc(12, 3, 14), 10, 100, bench),                         // after now: not yet counted
		lift(utc(12, 8, 10), 10, 100, bench),                         // next week
		{At: utc(12, 1, 10), Reps: 0, WeightLb: 100, Muscles: bench}, // no reps
	}
	rows := WeekDelta(in, b, 0.5)
	if len(rows) != len(AllMuscles)+1 || rows[0].Muscle != "" {
		t.Fatalf("got %d rows, first %q", len(rows), rows[0].Muscle)
	}
	tests := []struct {
		muscle                   Muscle
		this, last, same, needed float64
		avg                      float64
		approx                   string
	}{
		// all: every set once in full, unmapped included.
		{"", 2500, 3500, 2000, 1001, (1600 + 3500) / 6.0, sets(ptr(2))},
		// chest: primary of bench. History: 2x800 + 2x1000.
		{"chest", 1000, 2000, 2000, 1001, 900, sets(ptr(2))},
		// triceps: secondary of bench at 0.5; no primary sets, so no average.
		{"triceps", 500, 1000, 1000, 501, 0, "nil"},
		// quads: a tie with last week still needs 1 more; one history set is too few.
		{"quads", 1000, 1000, 0, 1, 0, "nil"},
		{"glutes", 500, 500, 0, 1, 0, "nil"},
		// biceps: no data either week, so 1 beats last week's 0.
		{"biceps", 0, 0, 0, 1, 0, "nil"},
	}
	for _, tt := range tests {
		r := row(t, rows, tt.muscle)
		if r.ThisWeek != tt.this || r.LastWeekTotal != tt.last || r.LastWeekSamePoint != tt.same ||
			r.NeededToBeat != tt.needed || math.Abs(r.AvgSetVolume-tt.avg) > 1e-9 || sets(r.ApproxSetsNeeded) != tt.approx {
			t.Errorf("%q: this %v last %v same %v needed %v avg %v approx %s; want %v %v %v %v %v %s", tt.muscle,
				r.ThisWeek, r.LastWeekTotal, r.LastWeekSamePoint, r.NeededToBeat, r.AvgSetVolume, sets(r.ApproxSetsNeeded),
				tt.this, tt.last, tt.same, tt.needed, tt.avg, tt.approx)
		}
	}
}

func TestWeekDeltaAlreadyBeatenAndCredit(t *testing.T) {
	d, _ := ParseDate("2026-12-03")
	b := WeekBoundsFor(d, time.Monday, time.UTC, utc(12, 3, 12))
	in := []LiftSet{
		lift(utc(11, 24, 10), 10, 100, bench),
		lift(utc(11, 25, 10), 10, 100, bench),
		lift(utc(11, 26, 10), 10, 100, bench),
		lift(utc(12, 1, 10), 10, 200, bench),
		lift(utc(12, 2, 10), 10, 200, bench),
	}
	rows := WeekDelta(in, b, 0.25)
	chest := row(t, rows, "chest")
	if chest.ThisWeek != 4000 || chest.LastWeekTotal != 3000 || chest.NeededToBeat != 0 {
		t.Errorf("chest = %+v", chest)
	}
	if chest.ApproxSetsNeeded == nil || *chest.ApproxSetsNeeded != 0 {
		t.Errorf("already beaten: approx sets = %s, want 0", sets(chest.ApproxSetsNeeded))
	}
	if tri := row(t, rows, "triceps"); tri.ThisWeek != 1000 || tri.LastWeekTotal != 750 {
		t.Errorf("triceps at 0.25 credit = %+v", tri)
	}
	if none := WeekDelta(nil, b, 0.5); none[0].NeededToBeat != 1 || none[0].ApproxSetsNeeded != nil {
		t.Errorf("no data at all: %+v", none[0])
	}
}

func TestCreditPrimaryWins(t *testing.T) {
	s := lift(utc(1, 1, 0), 1, 1, []MuscleRole{{"back", RoleSecondary}, {"back", RolePrimary}})
	if got := s.credit("back", 0.5); got != 1 {
		t.Errorf("credit = %v", got)
	}
	if got := s.credit("chest", 0.5); got != 0 {
		t.Errorf("credit for an untrained muscle = %v", got)
	}
}

func TestEvaluateWeekly(t *testing.T) {
	bp := &Goal{Metric: MetricLiftingVolumeWeekly, Kind: KindBeatPrevious}
	tests := []struct {
		this, last float64
		met        bool
		remaining  float64
	}{
		{1000, 1000, false, 1}, // a tie doesn't beat it
		{1001, 1000, true, 0},
		{0, 0, false, 1},
		{400, 1000, false, 601},
	}
	for _, tt := range tests {
		s := EvaluateWeekly(bp, tt.this, tt.last)
		if !s.HasGoal || s.Kind != KindBeatPrevious || s.Goal != tt.last || s.Met != tt.met || s.Remaining != tt.remaining {
			t.Errorf("beat_previous %v vs %v = %+v", tt.this, tt.last, s)
		}
	}
	minGoal := &Goal{Metric: MetricLiftingVolumeWeekly, Kind: KindMin, Target: 5000}
	if s := EvaluateWeekly(minGoal, 4000, 9999); s.Remaining != 1000 || s.Met {
		t.Errorf("min goal = %+v", s)
	}
	if s := EvaluateWeekly(nil, 4000, 9999); s.HasGoal || s.Current != 4000 {
		t.Errorf("no goal = %+v", s)
	}
}
