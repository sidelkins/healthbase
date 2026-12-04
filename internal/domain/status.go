// SPDX-License-Identifier: AGPL-3.0-or-later

package domain

import (
	"math"
	"time"
)

// DailyStatus compares a day's value with its goal.
type DailyStatus struct {
	HasGoal bool
	Kind    GoalKind
	Goal    float64 // target; lower bound for range
	GoalMax float64 // range only
	Current float64
	// Remaining is how much more is needed to meet a min goal or the lower
	// bound of a range; 0 when met. Only meaningful for min and range.
	Remaining float64
	// Headroom is how much more is allowed before exceeding a max goal or the
	// upper bound of a range; 0 when over. Only meaningful for max and range.
	Headroom float64
	Met      bool
	// Over is true when current exceeds a max goal or the range's upper bound.
	// Exceeding a min goal is not "over".
	Over bool
}

// EvaluateDaily compares current with goal g. With g nil, only Current is set.
func EvaluateDaily(g *Goal, current float64) DailyStatus {
	s := DailyStatus{Current: current}
	if g == nil {
		return s
	}
	s.HasGoal, s.Kind, s.Goal = true, g.Kind, g.Target
	switch g.Kind {
	case KindMin:
		s.Remaining = math.Max(0, g.Target-current)
		s.Met = current >= g.Target
	case KindMax:
		s.Headroom = math.Max(0, g.Target-current)
		s.Over = current > g.Target
		s.Met = !s.Over
	case KindRange:
		s.GoalMax = g.TargetMax
		s.Remaining = math.Max(0, g.Target-current)
		s.Headroom = math.Max(0, g.TargetMax-current)
		s.Over = current > g.TargetMax
		s.Met = current >= g.Target && !s.Over
	}
	return s
}

// TimeLeft returns the time from now until dayEndHour:00 on now's local day
// in loc, or 0 if that moment has passed. It is DST-aware: on a 23-hour day
// the hour that was skipped is not counted.
func TimeLeft(now time.Time, loc *time.Location, dayEndHour int) time.Duration {
	end := DateOf(now, loc).At(dayEndHour, loc)
	return max(0, end.Sub(now))
}

// PerHourNeeded returns the rate needed to cover remaining within left: 0 when
// nothing remains. It reports false when something remains but no time is
// left, since no rate can make it up.
func PerHourNeeded(remaining float64, left time.Duration) (float64, bool) {
	switch {
	case remaining <= 0:
		return 0, true
	case left <= 0:
		return 0, false
	}
	return remaining / left.Hours(), true
}
