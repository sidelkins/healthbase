// SPDX-License-Identifier: AGPL-3.0-or-later

package domain

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// Metric is a quantity that can have a goal.
type Metric string

// Metrics.
const (
	MetricStepsDaily          Metric = "steps_daily"
	MetricCaloriesDaily       Metric = "calories_daily"
	MetricProteinDaily        Metric = "protein_g_daily"
	MetricLiftingVolumeWeekly Metric = "lifting_volume_weekly"
)

// AllMetrics lists every metric.
var AllMetrics = []Metric{MetricStepsDaily, MetricCaloriesDaily, MetricProteinDaily, MetricLiftingVolumeWeekly}

// Unit returns the canonical unit of the metric's values.
func (m Metric) Unit() string {
	switch m {
	case MetricStepsDaily:
		return "steps"
	case MetricCaloriesDaily:
		return "kcal"
	case MetricProteinDaily:
		return "g"
	case MetricLiftingVolumeWeekly:
		return "lb"
	}
	return ""
}

// GoalKind says how a target is compared with the actual value.
type GoalKind string

// Goal kinds.
const (
	KindMin          GoalKind = "min"           // reach at least target
	KindMax          GoalKind = "max"           // stay at or below target
	KindRange        GoalKind = "range"         // stay within [target, target_max]
	KindBeatPrevious GoalKind = "beat_previous" // exceed the previous period (lifting only)
)

// AllGoalKinds lists every kind.
var AllGoalKinds = []GoalKind{KindMin, KindMax, KindRange, KindBeatPrevious}

// Muscle is a muscle group.
type Muscle string

// Muscle groups.
const (
	MuscleChest      Muscle = "chest"
	MuscleBack       Muscle = "back"
	MuscleShoulders  Muscle = "shoulders"
	MuscleBiceps     Muscle = "biceps"
	MuscleTriceps    Muscle = "triceps"
	MuscleForearms   Muscle = "forearms"
	MuscleQuads      Muscle = "quads"
	MuscleHamstrings Muscle = "hamstrings"
	MuscleGlutes     Muscle = "glutes"
	MuscleCalves     Muscle = "calves"
	MuscleAbs        Muscle = "abs"
	MuscleTraps      Muscle = "traps"
)

// AllMuscles lists every muscle group.
var AllMuscles = []Muscle{
	MuscleChest, MuscleBack, MuscleShoulders, MuscleBiceps, MuscleTriceps, MuscleForearms,
	MuscleQuads, MuscleHamstrings, MuscleGlutes, MuscleCalves, MuscleAbs, MuscleTraps,
}

// Goal is a target that applies from EffectiveFrom until superseded.
type Goal struct {
	ID            int64
	Metric        Metric
	Kind          GoalKind
	Target        float64 // unused for beat_previous
	TargetMax     float64 // range only
	Muscle        Muscle  // "" applies to all muscles; lifting only
	EffectiveFrom Date
	CreatedAt     time.Time
}

// GoalSpec is a requested goal before validation.
type GoalSpec struct {
	Metric        string
	Kind          string
	Target        *float64
	TargetMax     *float64
	Muscle        string
	EffectiveFrom Date
}

// maxTarget guards against absurd values (and keeps them exact as float64).
const maxTarget = 1e9

// ValidateGoal checks spec and returns the goal it describes. Field names in
// errors match the API's JSON names.
func ValidateGoal(spec GoalSpec) (Goal, error) {
	var v Validator
	metric := Metric(spec.Metric)
	kind := GoalKind(spec.Kind)
	lifting := metric == MetricLiftingVolumeWeekly

	if !slices.Contains(AllMetrics, metric) {
		v.Add("metric", fmt.Sprintf("must be one of %s", joinEnum(AllMetrics)))
	}
	if !slices.Contains(AllGoalKinds, kind) {
		v.Add("kind", fmt.Sprintf("must be one of %s", joinEnum(AllGoalKinds)))
	}
	if kind == KindBeatPrevious && !lifting && slices.Contains(AllMetrics, metric) {
		v.Add("kind", "beat_previous is only available for lifting_volume_weekly")
	}

	validTarget := func(field string, p *float64) {
		switch {
		case p == nil:
			v.Add(field, "is required for kind "+string(kind))
		case math.IsNaN(*p) || math.IsInf(*p, 0) || *p <= 0:
			v.Add(field, "must be a positive number")
		case *p > maxTarget:
			v.Add(field, "is unrealistically large")
		}
	}
	switch kind {
	case KindMin, KindMax:
		validTarget("target", spec.Target)
		v.Check(spec.TargetMax == nil, "target_max", "is only allowed for kind range")
	case KindRange:
		validTarget("target", spec.Target)
		validTarget("target_max", spec.TargetMax)
		if spec.Target != nil && spec.TargetMax != nil && *spec.TargetMax < *spec.Target {
			v.Add("target_max", "must be greater than or equal to target")
		}
	case KindBeatPrevious:
		v.Check(spec.Target == nil, "target", "must be omitted for kind beat_previous")
		v.Check(spec.TargetMax == nil, "target_max", "must be omitted for kind beat_previous")
	}

	muscle := Muscle(strings.ToLower(strings.TrimSpace(spec.Muscle)))
	if muscle != "" {
		switch {
		case !lifting:
			v.Add("muscle", "is only allowed for lifting_volume_weekly")
		case !slices.Contains(AllMuscles, muscle):
			v.Add("muscle", fmt.Sprintf("must be one of %s", joinEnum(AllMuscles)))
		}
	}
	v.Check(!spec.EffectiveFrom.IsZero(), "effective_from", "is required")

	if err := v.Err(); err != nil {
		return Goal{}, err
	}
	g := Goal{Metric: metric, Kind: kind, Muscle: muscle, EffectiveFrom: spec.EffectiveFrom}
	if spec.Target != nil {
		g.Target = *spec.Target
	}
	if spec.TargetMax != nil {
		g.TargetMax = *spec.TargetMax
	}
	return g, nil
}

// ResolveGoal returns the goal for metric (and muscle, for lifting) in force
// on day. A muscle-specific goal takes precedence over the all-muscle goal.
// Among goals for the same metric and muscle, the latest effective_from on or
// before day wins.
func ResolveGoal(goals []Goal, metric Metric, muscle Muscle, day Date) (Goal, bool) {
	var best Goal
	found := false
	for _, g := range goals {
		if g.Metric != metric || g.Muscle != muscle || g.EffectiveFrom.After(day) {
			continue
		}
		if !found || newerGoal(g, best) {
			best, found = g, true
		}
	}
	if !found && muscle != "" {
		return ResolveGoal(goals, metric, "", day)
	}
	return best, found
}

func newerGoal(a, b Goal) bool {
	if c := a.EffectiveFrom.Compare(b.EffectiveFrom); c != 0 {
		return c > 0
	}
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.After(b.CreatedAt)
	}
	return a.ID > b.ID
}

func joinEnum[T ~string](values []T) string {
	s := make([]string, len(values))
	for i, v := range values {
		s[i] = string(v)
	}
	return strings.Join(s, ", ")
}
