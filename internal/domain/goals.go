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

	// KindNone marks a goal removed from EffectiveFrom onwards. It is stored
	// as a row so earlier days keep their goal; it is never set directly.
	KindNone GoalKind = "none"
)

// AllGoalKinds lists every kind that can be set.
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
	switch {
	case kind == KindNone:
		v.Add("kind", "to remove a goal, clear it instead of setting kind none")
	case !slices.Contains(AllGoalKinds, kind):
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

	muscle := validateMuscle(&v, metric, spec.Muscle)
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

// ValidateGoalClear checks a request to remove the goal for metric (and
// muscle) from day onwards, and returns the removal marker to store.
func ValidateGoalClear(metric, muscle string, day Date) (Goal, error) {
	var v Validator
	m := Metric(metric)
	if !slices.Contains(AllMetrics, m) {
		v.Add("metric", fmt.Sprintf("must be one of %s", joinEnum(AllMetrics)))
	}
	mu := validateMuscle(&v, m, muscle)
	v.Check(!day.IsZero(), "effective_from", "is required")
	if err := v.Err(); err != nil {
		return Goal{}, err
	}
	return Goal{Metric: m, Kind: KindNone, Muscle: mu, EffectiveFrom: day}, nil
}

func validateMuscle(v *Validator, metric Metric, raw string) Muscle {
	muscle := Muscle(strings.ToLower(strings.TrimSpace(raw)))
	if muscle != "" {
		switch {
		case metric != MetricLiftingVolumeWeekly:
			v.Add("muscle", "is only allowed for lifting_volume_weekly")
		case !slices.Contains(AllMuscles, muscle):
			v.Add("muscle", fmt.Sprintf("must be one of %s", joinEnum(AllMuscles)))
		}
	}
	return muscle
}

// ResolveGoal returns the goal for metric (and muscle, for lifting) in force
// on day. Among goals for the same metric and muscle, the latest
// effective_from on or before day wins. A muscle-specific goal takes
// precedence over the all-muscle goal; when it is missing or has been
// removed, the all-muscle goal applies.
func ResolveGoal(goals []Goal, metric Metric, muscle Muscle, day Date) (Goal, bool) {
	g, ok := LatestGoal(goals, metric, muscle, day)
	if ok && g.Kind != KindNone {
		return g, true
	}
	if muscle != "" {
		return ResolveGoal(goals, metric, "", day)
	}
	return Goal{}, false
}

// LatestGoal returns the newest row for exactly this metric and muscle with
// effective_from on or before day, including removal markers and without
// falling back to the all-muscle goal.
func LatestGoal(goals []Goal, metric Metric, muscle Muscle, day Date) (Goal, bool) {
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
