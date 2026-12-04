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
	Unit      string   `json:"unit" doc:"Unit of every number in this object: steps, kcal or g."`
	Kind      *string  `json:"kind" doc:"Goal kind: min, max or range. null when no goal is set."`
	Goal      *float64 `json:"goal" doc:"Goal target (lower bound for range). null when no goal is set."`
	GoalMax   *float64 `json:"goal_max" doc:"Upper bound of a range goal; otherwise null."`
	Current   float64  `json:"current" doc:"Today's value so far."`
	Remaining *float64 `json:"remaining" doc:"How much more is needed to reach a min goal or a range's lower bound; 0 when met. null for max goals or no goal."`
	Headroom  *float64 `json:"headroom" doc:"How much more is allowed before exceeding a max goal or a range's upper bound; 0 when over. null for min goals or no goal."`
	Met       *bool    `json:"met" doc:"Whether the goal is currently met. null when no goal is set."`
	Over      *bool    `json:"over" doc:"Whether current exceeds a max goal or a range's upper bound (exceeding a min goal is not over). null when no goal is set."`
}

// StatusToday is today's progress towards the daily goals.
type StatusToday struct {
	Date               string       `json:"date" format:"date" doc:"Today's local date."`
	Timezone           string       `json:"timezone" example:"America/Chicago"`
	Now                time.Time    `json:"now" doc:"Current local time."`
	DayEndHour         int          `json:"day_end_hour" doc:"Local hour at which the day counts as over."`
	TimeLeftHours      float64      `json:"time_left_hours" doc:"Hours left until day_end_hour today, rounded to 2 decimals; 0 once it has passed."`
	Steps              MetricStatus `json:"steps"`
	StepsSource        *string      `json:"steps_source" doc:"Source whose count is used for today; null when there are no steps yet."`
	StepsPerHourNeeded *float64     `json:"steps_per_hour_needed" doc:"Steps per hour needed for the rest of the day to reach the steps goal, rounded up; 0 when already met. null when there is no min or range goal, or the day is over with steps still remaining."`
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

	var stepsGoal *domain.Goal
	if g, ok := domain.ResolveGoal(goals, domain.MetricStepsDaily, "", today); ok {
		stepsGoal = &g
	}
	st := domain.EvaluateDaily(stepsGoal, float64(steps))
	out.Steps = metricStatus(domain.MetricStepsDaily, st)
	if st.HasGoal && (st.Kind == domain.KindMin || st.Kind == domain.KindRange) {
		if rate, ok := domain.PerHourNeeded(st.Remaining, left); ok {
			rate = math.Ceil(rate)
			out.StepsPerHourNeeded = &rate
		}
	}
	return out, nil
}

func metricStatus(m domain.Metric, st domain.DailyStatus) MetricStatus {
	out := MetricStatus{Unit: m.Unit(), Current: st.Current}
	if !st.HasGoal {
		return out
	}
	kind := string(st.Kind)
	out.Kind, out.Goal, out.Met, out.Over = &kind, &st.Goal, &st.Met, &st.Over
	switch st.Kind {
	case domain.KindMin:
		out.Remaining = &st.Remaining
	case domain.KindMax:
		out.Headroom = &st.Headroom
	case domain.KindRange:
		out.GoalMax, out.Remaining, out.Headroom = &st.GoalMax, &st.Remaining, &st.Headroom
	}
	return out
}
