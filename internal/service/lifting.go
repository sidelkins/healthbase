// SPDX-License-Identifier: AGPL-3.0-or-later

package service

import (
	"context"
	"fmt"
	"time"

	"github.com/sidelkins/healthbase/internal/db"
	"github.com/sidelkins/healthbase/internal/domain"
)

// Week selectors for WeekDelta.
const (
	WeekCurrent  = "current"
	WeekPrevious = "previous"
)

// MuscleWeekDelta is one row of week-delta. Volumes are in lb, rounded to 1
// decimal.
type MuscleWeekDelta struct {
	Muscle               string   `json:"muscle" doc:"A muscle group, or all for every working set counted once in full (including sets of exercises without muscles)."`
	ThisWeekSoFar        float64  `json:"this_week_so_far" doc:"Volume this week up to now (the whole week once it is over). Primary muscles get a set's full volume, secondary muscles secondary_muscle_credit of it."`
	LastWeekTotal        float64  `json:"last_week_total" doc:"Volume over the whole previous week."`
	LastWeekSamePoint    float64  `json:"last_week_same_point" doc:"Volume of the previous week up to the same day and time of the week as now, for fair pacing."`
	AheadOfLastWeek      float64  `json:"ahead_of_last_week" doc:"this_week_so_far - last_week_same_point: positive when ahead of last week's pace."`
	NeededToBeatLastWeek float64  `json:"needed_to_beat_last_week" doc:"max(0, last_week_total - this_week_so_far + 1): volume still needed to exceed last week."`
	AvgVolumePerSet      *float64 `json:"avg_volume_per_set" doc:"Average volume of a working set over the 4 weeks before this one, counting sets where this muscle is primary (any set for all). null with fewer than 3 such sets."`
	ApproxSetsNeeded     *int     `json:"approx_sets_needed" doc:"needed_to_beat_last_week / avg_volume_per_set, rounded up: about how many typical sets would beat last week. null when avg_volume_per_set is null."`
	// Goal is the lifting_volume_weekly goal for this muscle (or the all-muscle
	// goal it falls back to).
	Goal MetricStatus `json:"goal" doc:"This week's volume against the lifting_volume_weekly goal for this muscle, falling back to the all-muscle goal. For beat_previous, goal is last_week_total and remaining equals needed_to_beat_last_week."`
}

// WeekDeltaView compares a week's lifting volume with the week before.
type WeekDeltaView struct {
	WeekStart             string            `json:"week_start" format:"date" doc:"First day of the week."`
	WeekEnd               string            `json:"week_end" format:"date" doc:"Last day of the week."`
	Timezone              string            `json:"timezone" doc:"IANA time zone the week boundaries are in."`
	ComparedAt            time.Time         `json:"compared_at" doc:"The moment this_week_so_far runs to: now, or the end of the week once it is over."`
	LastWeekComparedAt    time.Time         `json:"last_week_compared_at" doc:"The same point in the previous week, which last_week_same_point runs to."`
	Complete              bool              `json:"complete" doc:"Whether the week is over."`
	Unit                  string            `json:"unit" example:"lb" doc:"Unit of every volume: lb (reps x weight)."`
	SecondaryMuscleCredit float64           `json:"secondary_muscle_credit" doc:"Share (0-1) of a set's volume credited to its secondary muscles."`
	Rows                  []MuscleWeekDelta `json:"rows" nullable:"false" doc:"The all row first, then each muscle group in a fixed order."`
	UnmappedExercises     []string          `json:"unmapped_exercises" nullable:"false" doc:"Exercises done this week or last that have no muscles. Their volume is only in the all row until they are mapped."`
}

// WeekDelta compares the volume of a week, per muscle group, with the week
// before. week is current (the default), previous, or a date in the week.
func (s *Service) WeekDelta(ctx context.Context, week string) (WeekDeltaView, error) {
	set, err := loadSettings(ctx, s.q)
	if err != nil {
		return WeekDeltaView{}, err
	}
	now := s.clock.Now().In(set.Location)
	today := domain.DateOf(now, set.Location)
	day := today
	switch week {
	case "", WeekCurrent:
	case WeekPrevious:
		day = today.AddDays(-7)
	default:
		if day, err = domain.ParseDate(week); err != nil {
			return WeekDeltaView{}, domain.NewValidationError("week", "must be current, previous or a date (YYYY-MM-DD)")
		}
	}
	thisWeek := domain.WeekStartDate(today, set.WeekStart)
	if domain.WeekStartDate(day, set.WeekStart).After(thisWeek) {
		return WeekDeltaView{}, domain.NewValidationError("week", fmt.Sprintf("%s is in a future week", day))
	}
	b := domain.WeekBoundsFor(day, set.WeekStart, set.Location, now)

	idx, err := loadExerciseIndex(ctx, s.q)
	if err != nil {
		return WeekDeltaView{}, err
	}
	rows, err := s.q.ListSetsPerformedRange(ctx, db.ListSetsPerformedRangeParams{FromTime: db.FormatTime(b.HistoryStart), ToTime: db.FormatTime(b.End)})
	if err != nil {
		return WeekDeltaView{}, fmt.Errorf("load sets: %w", err)
	}
	sets := make([]domain.LiftSet, len(rows))
	out := WeekDeltaView{
		WeekStart: b.Start.Format(domain.DateLayout), WeekEnd: b.End.AddDate(0, 0, -1).Format(domain.DateLayout),
		Timezone: set.Location.String(), ComparedAt: b.Point, LastWeekComparedAt: b.LastPoint,
		Complete: b.Point.Equal(b.End), Unit: domain.MetricLiftingVolumeWeekly.Unit(),
		SecondaryMuscleCredit: set.SecondaryMuscleCredit, UnmappedExercises: []string{},
	}
	for i, r := range rows {
		at, err := db.ParseTime(r.PerformedAt)
		if err != nil {
			return WeekDeltaView{}, err
		}
		muscles := idx.muscles[r.ExerciseID]
		sets[i] = domain.LiftSet{At: at, Reps: r.Reps, WeightLb: r.WeightLb, Warmup: r.IsWarmup == 1, Muscles: muscles}
		if len(muscles) == 0 && !at.Before(b.LastStart) && sets[i].Volume() > 0 {
			if name := idx.byID[r.ExerciseID].Name; !containsString(out.UnmappedExercises, name) {
				out.UnmappedExercises = append(out.UnmappedExercises, name)
			}
		}
	}

	goals, err := loadGoals(ctx, s.q)
	if err != nil {
		return WeekDeltaView{}, err
	}
	// The goal in force on the last day the comparison covers.
	goalDay := domain.DateOf(b.Point, set.Location)
	if out.Complete {
		goalDay = domain.DateOf(b.End, set.Location).AddDays(-1)
	}
	for _, d := range domain.WeekDelta(sets, b, set.SecondaryMuscleCredit) {
		row := MuscleWeekDelta{
			Muscle: string(d.Muscle), ThisWeekSoFar: round(d.ThisWeek, 1), LastWeekTotal: round(d.LastWeekTotal, 1),
			LastWeekSamePoint: round(d.LastWeekSamePoint, 1), AheadOfLastWeek: round(d.ThisWeek-d.LastWeekSamePoint, 1),
			NeededToBeatLastWeek: round(d.NeededToBeat, 1), ApproxSetsNeeded: d.ApproxSetsNeeded,
		}
		if d.Muscle == "" {
			row.Muscle = "all"
		}
		if d.AvgSetVolume > 0 {
			avg := round(d.AvgSetVolume, 1)
			row.AvgVolumePerSet = &avg
		}
		var st domain.DailyStatus
		if g, ok := domain.ResolveGoal(goals, domain.MetricLiftingVolumeWeekly, d.Muscle, goalDay); ok {
			st = domain.EvaluateWeekly(&g, row.ThisWeekSoFar, row.LastWeekTotal)
		} else {
			st = domain.EvaluateWeekly(nil, row.ThisWeekSoFar, row.LastWeekTotal)
		}
		row.Goal = metricStatus(domain.MetricLiftingVolumeWeekly, st)
		out.Rows = append(out.Rows, row)
	}
	return out, nil
}
