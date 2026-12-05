// SPDX-License-Identifier: AGPL-3.0-or-later

package domain

import (
	"math"
	"slices"
	"strings"
	"time"
)

// Valid reports whether m is a known muscle group.
func (m Muscle) Valid() bool { return slices.Contains(AllMuscles, m) }

// Role says how much of a set's volume an exercise credits to a muscle.
type Role string

// Roles.
const (
	RolePrimary   Role = "primary"   // credited the set's full volume
	RoleSecondary Role = "secondary" // credited secondary_muscle_credit of it
)

// MuscleRole is one muscle an exercise trains.
type MuscleRole struct {
	Muscle Muscle
	Role   Role
}

// ExerciseKey is the form exercise names and aliases are matched in:
// lowercase, with runs of whitespace collapsed to one space.
func ExerciseKey(name string) string {
	return strings.Join(strings.Fields(strings.ToLower(name)), " ")
}

// Weight units accepted on ingest. Weights are stored in pounds.
const (
	UnitLb = "lb"
	UnitKg = "kg"
)

// KgPerLb is the exact definition of the pound.
const KgPerLb = 0.45359237

// ToLb converts weight in unit (lb or kg) to pounds, rounded to 4 decimals so
// a value converted from kg compares equal across repeated imports.
func ToLb(weight float64, unit string) float64 {
	if unit == UnitKg {
		weight /= KgPerLb
	}
	return math.Round(weight*1e4) / 1e4
}

// LiftSet is one set, with the muscles its exercise trains.
type LiftSet struct {
	At       time.Time
	Reps     int64
	WeightLb float64
	Warmup   bool
	Muscles  []MuscleRole
}

// Volume is reps * weight in lb; 0 for a warm-up.
func (s LiftSet) Volume() float64 {
	if s.Warmup {
		return 0
	}
	return float64(s.Reps) * s.WeightLb
}

// credit returns the share of the set's volume a muscle receives: 1 for a
// primary muscle, secondaryCredit for a secondary one, 0 otherwise.
func (s LiftSet) credit(m Muscle, secondaryCredit float64) float64 {
	share := 0.0
	for _, mr := range s.Muscles {
		if mr.Muscle != m {
			continue
		}
		if mr.Role == RolePrimary {
			return 1
		}
		share = secondaryCredit
	}
	return share
}

// WeekBounds are the instants week-delta compares, all in one time zone.
type WeekBounds struct {
	Start     time.Time // first instant of the week
	End       time.Time // first instant of the next week
	Point     time.Time // "so far": now, or End for a week that is over
	LastStart time.Time // first instant of the previous week
	LastPoint time.Time // the same wall-clock moment one week before Point
	// HistoryStart begins the 4 complete weeks before Start, used for the
	// average volume per set.
	HistoryStart time.Time
}

// WeekStartDate returns the first day of the week containing day.
func WeekStartDate(day Date, weekStart time.Weekday) Date {
	back := (int(day.Weekday()) - int(weekStart) + 7) % 7
	return day.AddDays(-back)
}

// WeekBoundsFor returns the bounds of the week containing day. Weeks begin at
// midnight on weekStart in loc; comparisons with last week use wall-clock
// time, so a week containing a DST change is still compared fairly.
func WeekBoundsFor(day Date, weekStart time.Weekday, loc *time.Location, now time.Time) WeekBounds {
	first := WeekStartDate(day, weekStart)
	b := WeekBounds{
		Start:        first.At(0, loc),
		End:          first.AddDays(7).At(0, loc),
		LastStart:    first.AddDays(-7).At(0, loc),
		HistoryStart: first.AddDays(-28).At(0, loc),
	}
	switch point := now.In(loc); {
	case point.After(b.End):
		b.Point = b.End
	case point.Before(b.Start):
		b.Point = b.Start
	default:
		b.Point = point
	}
	if b.Point.Equal(b.End) {
		b.LastPoint = b.Start
	} else {
		p := b.Point
		b.LastPoint = time.Date(p.Year(), p.Month(), p.Day()-7, p.Hour(), p.Minute(), p.Second(), p.Nanosecond(), loc)
	}
	return b
}

// minSetsForAverage is how many sets of a muscle the last 4 weeks need before
// an average volume per set (and so approx_sets_needed) is given.
const minSetsForAverage = 3

// MuscleDelta compares one muscle's weekly volume (in lb) with last week's.
// Muscle is "" for the total across all sets, each counted once in full.
type MuscleDelta struct {
	Muscle            Muscle
	ThisWeek          float64
	LastWeekTotal     float64
	LastWeekSamePoint float64
	// NeededToBeat is max(0, LastWeekTotal - ThisWeek + 1): beating last week
	// means exceeding it, so a tie still needs 1, and so does a week with no
	// volume after a week with none.
	NeededToBeat float64
	// AvgSetVolume is the average volume of a working set with this muscle as
	// primary over the 4 weeks before this one; 0 with too few sets.
	AvgSetVolume float64
	// ApproxSetsNeeded is NeededToBeat / AvgSetVolume, rounded up; nil when
	// there is no average.
	ApproxSetsNeeded *int
}

// WeekDelta computes the total row (Muscle "") and one row per muscle group,
// in AllMuscles order. sets may include sets outside the bounds; they are
// ignored.
func WeekDelta(sets []LiftSet, b WeekBounds, secondaryCredit float64) []MuscleDelta {
	rows := make([]MuscleDelta, 0, len(AllMuscles)+1)
	for _, m := range append([]Muscle{""}, AllMuscles...) {
		d := MuscleDelta{Muscle: m}
		var histVolume float64
		var histSets int
		for _, s := range sets {
			vol := s.Volume()
			share := 1.0
			if m != "" {
				share = s.credit(m, secondaryCredit)
			}
			if vol == 0 || share == 0 {
				continue
			}
			credited := vol * share
			switch at := s.At; {
			case !at.Before(b.Start) && at.Before(b.End):
				if !at.After(b.Point) {
					d.ThisWeek += credited
				}
			case !at.Before(b.LastStart) && at.Before(b.Start):
				d.LastWeekTotal += credited
				if !at.After(b.LastPoint) {
					d.LastWeekSamePoint += credited
				}
				fallthrough
			case !at.Before(b.HistoryStart) && at.Before(b.Start):
				if m == "" || share == 1 {
					histVolume += vol
					histSets++
				}
			}
		}
		d.NeededToBeat = math.Max(0, d.LastWeekTotal-d.ThisWeek+1)
		if histSets >= minSetsForAverage {
			d.AvgSetVolume = histVolume / float64(histSets)
			n := int(math.Ceil(d.NeededToBeat / d.AvgSetVolume))
			d.ApproxSetsNeeded = &n
		}
		rows = append(rows, d)
	}
	return rows
}

// EvaluateWeekly compares a week's volume with a lifting goal. A
// beat_previous goal's target is last week's total, met once this week
// exceeds it; other kinds behave as in EvaluateDaily.
func EvaluateWeekly(g *Goal, thisWeek, lastWeekTotal float64) DailyStatus {
	if g == nil || g.Kind != KindBeatPrevious {
		return EvaluateDaily(g, thisWeek)
	}
	s := DailyStatus{HasGoal: true, Kind: KindBeatPrevious, Goal: lastWeekTotal, Current: thisWeek}
	s.Met = thisWeek > lastWeekTotal
	if !s.Met {
		s.Remaining = lastWeekTotal - thisWeek + 1
	}
	return s
}
