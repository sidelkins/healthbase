// SPDX-License-Identifier: AGPL-3.0-or-later

package service

import (
	"context"
	"math"
	"time"

	"github.com/sidelkins/healthbase/internal/domain"
)

// MetricStatus compares today's value of one metric with its goal.
type MetricStatus struct {
	Unit      string   `json:"unit" doc:"Unit of every number in this object: steps, kcal, g or lb."`
	Kind      *string  `json:"kind" doc:"Goal kind: min, max, range, or beat_previous (weekly lifting only). null when no goal is set."`
	Goal      *float64 `json:"goal" doc:"Goal target (lower bound for range). null when no goal is set."`
	GoalMax   *float64 `json:"goal_max" doc:"Upper bound of a range goal; otherwise null."`
	Current   float64  `json:"current" doc:"Today's value so far."`
	Remaining *float64 `json:"remaining" doc:"How much more is needed to reach a min goal or a range's lower bound, or to exceed last week for beat_previous; 0 when met. null for max goals or no goal."`
	Headroom  *float64 `json:"headroom" doc:"How much more is allowed before exceeding a max goal or a range's upper bound; 0 when over. null for min goals or no goal."`
	Met       *bool    `json:"met" doc:"Whether the goal is currently met. null when no goal is set."`
	Over      *bool    `json:"over" doc:"Whether current exceeds a max goal or a range's upper bound (exceeding a min goal is not over). null when no goal is set."`
}

// StatusToday is today's progress towards the daily goals.
type StatusToday struct {
	Date               string       `json:"date" format:"date" doc:"Today's local date."`
	Timezone           string       `json:"timezone" example:"America/Chicago" doc:"IANA time zone every date and time here is in."`
	Now                time.Time    `json:"now" doc:"Current local time."`
	DayEndHour         int          `json:"day_end_hour" doc:"Local hour at which the day counts as over."`
	TimeLeftHours      float64      `json:"time_left_hours" doc:"Hours left until day_end_hour today, rounded to 2 decimals; 0 once it has passed."`
	Steps              MetricStatus `json:"steps"`
	StepsSource        *string      `json:"steps_source" doc:"Source whose count is used for today; null when there are no steps yet."`
	StepsPerHourNeeded *float64     `json:"steps_per_hour_needed" doc:"Steps per hour needed for the rest of the day to reach the steps goal, rounded up; 0 when already met. null when there is no min or range goal, or the day is over with steps still remaining."`
	Calories           MetricStatus `json:"calories" doc:"Energy eaten today in kcal, against the calories_daily goal."`
	Protein            MetricStatus `json:"protein" doc:"Protein eaten today in grams, against the protein_g_daily goal."`
	// ProteinPerHourNeeded mirrors StepsPerHourNeeded.
	ProteinPerHourNeeded *float64   `json:"protein_g_per_hour_needed" doc:"Grams of protein per hour needed for the rest of the day to reach the protein goal, rounded up to 1 decimal; 0 when already met. null when there is no min or range goal, or the day is over with protein still remaining."`
	NutritionEntries     int        `json:"nutrition_entries" doc:"Nutrition entries counted towards today."`
	LastNutritionAt      *time.Time `json:"last_nutrition_logged_at" doc:"When the latest entry counted towards today was eaten; null when nothing is logged yet. A long gap may mean meals haven't been logged or synced yet, so calories and protein may be low for that reason."`
}

// StatusToday computes today's status. It is the main input for nudges.
func (s *Service) StatusToday(ctx context.Context) (StatusToday, error) {
	set, err := loadSettings(ctx, s.q)
	if err != nil {
		return StatusToday{}, err
	}
	goals, err := loadGoals(ctx, s.q)
	if err != nil {
		return StatusToday{}, err
	}
	now := s.clock.Now().In(set.Location)
	today := domain.DateOf(now, set.Location)
	left := domain.TimeLeft(now, set.Location, set.DayEndHour)

	counts, err := stepsByDay(ctx, s.q, today, today)
	if err != nil {
		return StatusToday{}, err
	}
	steps, source := domain.EffectiveSteps(counts[today.String()], set.StepsSourcePriority)

	out := StatusToday{
		Date:          today.String(),
		Timezone:      set.Location.String(),
		Now:           now,
		DayEndHour:    set.DayEndHour,
		TimeLeftHours: round(left.Hours(), 2),
	}
	if source != "" {
		out.StepsSource = &source
	}

	st := evaluate(goals, domain.MetricStepsDaily, today, float64(steps))
	out.Steps = metricStatus(domain.MetricStepsDaily, st)
	out.StepsPerHourNeeded = perHourNeeded(st, left, 0)

	days, err := nutritionDays(ctx, s.q, today, today, set.Location, true)
	if err != nil {
		return StatusToday{}, err
	}
	day := days[0]
	out.NutritionEntries = day.EntryCount
	for _, e := range day.Entries {
		if out.LastNutritionAt == nil || e.LoggedAt.After(*out.LastNutritionAt) {
			out.LastNutritionAt = &e.LoggedAt
		}
	}
	out.Calories = metricStatus(domain.MetricCaloriesDaily, evaluate(goals, domain.MetricCaloriesDaily, today, day.Calories))
	protein := evaluate(goals, domain.MetricProteinDaily, today, day.ProteinG)
	out.Protein = metricStatus(domain.MetricProteinDaily, protein)
	out.ProteinPerHourNeeded = perHourNeeded(protein, left, 1)
	return out, nil
}

func evaluate(goals []domain.Goal, m domain.Metric, day domain.Date, current float64) domain.DailyStatus {
	if g, ok := domain.ResolveGoal(goals, m, "", day); ok {
		return domain.EvaluateDaily(&g, current)
	}
	return domain.EvaluateDaily(nil, current)
}

// perHourNeeded is the pace needed to meet a min or range goal in the time
// left, rounded up to places decimals; nil when it can't be given.
func perHourNeeded(st domain.DailyStatus, left time.Duration, places int) *float64 {
	if !st.HasGoal || (st.Kind != domain.KindMin && st.Kind != domain.KindRange) {
		return nil
	}
	rate, ok := domain.PerHourNeeded(st.Remaining, left)
	if !ok {
		return nil
	}
	p := math.Pow(10, float64(places))
	rate = math.Ceil(rate*p) / p
	return &rate
}

func metricStatus(m domain.Metric, st domain.DailyStatus) MetricStatus {
	out := MetricStatus{Unit: m.Unit(), Current: st.Current}
	if !st.HasGoal {
		return out
	}
	kind := string(st.Kind)
	out.Kind, out.Goal, out.Met, out.Over = &kind, &st.Goal, &st.Met, &st.Over
	switch st.Kind {
	case domain.KindMin, domain.KindBeatPrevious:
		out.Remaining = &st.Remaining
	case domain.KindMax:
		out.Headroom = &st.Headroom
	case domain.KindRange:
		out.GoalMax, out.Remaining, out.Headroom = &st.GoalMax, &st.Remaining, &st.Headroom
	}
	return out
}
