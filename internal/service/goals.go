// SPDX-License-Identifier: AGPL-3.0-or-later

package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/sidelkins/healthbase/internal/db"
	"github.com/sidelkins/healthbase/internal/domain"
)

// GoalInput creates or replaces a goal.
type GoalInput struct {
	Metric        string   `json:"metric" enum:"steps_daily,calories_daily,protein_g_daily,lifting_volume_weekly" doc:"What the goal measures. Units: steps, kcal, grams of protein, lb of weekly lifting volume (reps x weight)."`
	Kind          string   `json:"kind" enum:"min,max,range,beat_previous" doc:"min: reach at least target. max: stay at or below target. range: stay between target and target_max. beat_previous: exceed last week (lifting only, no target)."`
	Target        *float64 `json:"target,omitempty" exclusiveMinimum:"0" doc:"Positive target; the lower bound for range. Omit for beat_previous."`
	TargetMax     *float64 `json:"target_max,omitempty" exclusiveMinimum:"0" doc:"Upper bound, range only; must be >= target."`
	Muscle        string   `json:"muscle,omitempty" enum:"chest,back,shoulders,biceps,triceps,forearms,quads,hamstrings,glutes,calves,abs,traps" doc:"lifting_volume_weekly only: makes this a per-muscle goal that overrides the all-muscle goal for that muscle."`
	EffectiveFrom string   `json:"effective_from,omitempty" format:"date" doc:"First local day the goal applies (YYYY-MM-DD). Defaults to today. Earlier days keep their previous goal. Setting a goal for the same metric, muscle and day again replaces it."`
}

// GoalView is a stored goal.
type GoalView struct {
	ID            int64     `json:"id"`
	Metric        string    `json:"metric" doc:"steps_daily, calories_daily, protein_g_daily or lifting_volume_weekly."`
	Kind          string    `json:"kind" doc:"min, max, range or beat_previous. In history, none marks a goal removed from effective_from."`
	Unit          string    `json:"unit" doc:"Unit of target and target_max: steps, kcal, g or lb."`
	Target        *float64  `json:"target" doc:"null for beat_previous and none."`
	TargetMax     *float64  `json:"target_max" doc:"Upper bound for range goals, otherwise null."`
	Muscle        *string   `json:"muscle" doc:"Muscle group for per-muscle lifting goals; null when the goal applies to all muscles."`
	EffectiveFrom string    `json:"effective_from" format:"date" doc:"First local day the goal applies."`
	CreatedAt     time.Time `json:"created_at" doc:"When this goal was last set, in the configured time zone."`
}

// GoalsView lists goals.
type GoalsView struct {
	Date    string     `json:"date" format:"date" doc:"Local day the current goals are resolved for (today)."`
	Current []GoalView `json:"current" nullable:"false" doc:"Goals in force today: one per metric, plus one per muscle that has a per-muscle lifting goal."`
	History []GoalView `json:"history,omitempty" doc:"Every goal ever set, including scheduled future ones, ordered by metric, muscle and effective_from. Only with history=true."`
}

func goalFromRow(r db.Goal) (domain.Goal, error) {
	eff, err := domain.ParseDate(r.EffectiveFrom)
	if err != nil {
		return domain.Goal{}, fmt.Errorf("goal %d: %w", r.ID, err)
	}
	created, err := db.ParseTime(r.CreatedAt)
	if err != nil {
		return domain.Goal{}, fmt.Errorf("goal %d: %w", r.ID, err)
	}
	return domain.Goal{
		ID:            r.ID,
		Metric:        domain.Metric(r.Metric),
		Kind:          domain.GoalKind(r.Kind),
		Target:        r.Target.Float64,
		TargetMax:     r.TargetMax.Float64,
		Muscle:        domain.Muscle(r.Muscle.String),
		EffectiveFrom: eff,
		CreatedAt:     created,
	}, nil
}

func goalView(g domain.Goal, loc *time.Location) GoalView {
	v := GoalView{
		ID:            g.ID,
		Metric:        string(g.Metric),
		Kind:          string(g.Kind),
		Unit:          g.Metric.Unit(),
		EffectiveFrom: g.EffectiveFrom.String(),
		CreatedAt:     g.CreatedAt.In(loc),
	}
	if g.Kind != domain.KindBeatPrevious && g.Kind != domain.KindNone {
		v.Target = &g.Target
	}
	if g.Kind == domain.KindRange {
		v.TargetMax = &g.TargetMax
	}
	if g.Muscle != "" {
		m := string(g.Muscle)
		v.Muscle = &m
	}
	return v
}

func loadGoals(ctx context.Context, q *db.Queries) ([]domain.Goal, error) {
	rows, err := q.ListGoals(ctx)
	if err != nil {
		return nil, fmt.Errorf("load goals: %w", err)
	}
	goals := make([]domain.Goal, 0, len(rows))
	for _, r := range rows {
		g, err := goalFromRow(r)
		if err != nil {
			return nil, err
		}
		goals = append(goals, g)
	}
	return goals, nil
}

// goalInForce is the goal set for exactly this metric and muscle on day,
// without falling back from a muscle to the all-muscle goal. A removed goal
// is not in force.
func goalInForce(goals []domain.Goal, metric domain.Metric, muscle domain.Muscle, day domain.Date) (domain.Goal, bool) {
	g, ok := domain.LatestGoal(goals, metric, muscle, day)
	return g, ok && g.Kind != domain.KindNone
}

// SetGoal validates in and stores it. A goal for the same metric, muscle and
// effective_from replaces the existing one; otherwise a new row starts a new
// period. The change is recorded in the change log.
func (s *Service) SetGoal(ctx context.Context, actor Actor, in GoalInput) (GoalView, error) {
	set, err := loadSettings(ctx, s.q)
	if err != nil {
		return GoalView{}, err
	}
	now := s.clock.Now()

	spec := domain.GoalSpec{Metric: in.Metric, Kind: in.Kind, Target: in.Target, TargetMax: in.TargetMax, Muscle: in.Muscle,
		EffectiveFrom: domain.DateOf(now, set.Location)}
	var dateErr *domain.ValidationError
	if in.EffectiveFrom != "" {
		d, err := domain.ParseDate(in.EffectiveFrom)
		if err != nil {
			dateErr = &domain.ValidationError{Fields: []domain.FieldError{{Field: "effective_from", Message: err.Error()}}}
		} else {
			spec.EffectiveFrom = d
		}
	}
	g, err := domain.ValidateGoal(spec)
	if dateErr != nil {
		var ve *domain.ValidationError
		if errors.As(err, &ve) {
			dateErr.Fields = append(dateErr.Fields, ve.Fields...)
		}
		return GoalView{}, dateErr
	}
	if err != nil {
		return GoalView{}, err
	}

	return s.saveGoal(ctx, actor, g, now, set.Location)
}

// GoalClear removes a goal from a day onwards.
type GoalClear struct {
	Metric        string
	Muscle        string
	EffectiveFrom string
}

// ClearGoal removes the goal for a metric (and muscle) from effective_from
// onwards, default today. Earlier days keep their goal, and goals scheduled
// after effective_from still take effect. Removing a per-muscle lifting goal
// makes that muscle fall back to the all-muscle goal. It returns ErrNotFound
// when no goal is in force on that day.
func (s *Service) ClearGoal(ctx context.Context, actor Actor, in GoalClear) (GoalView, error) {
	set, err := loadSettings(ctx, s.q)
	if err != nil {
		return GoalView{}, err
	}
	now := s.clock.Now()
	day := domain.DateOf(now, set.Location)
	var dateErr error
	if in.EffectiveFrom != "" {
		if day, err = domain.ParseDate(in.EffectiveFrom); err != nil {
			dateErr = err
		}
	}
	g, err := domain.ValidateGoalClear(in.Metric, in.Muscle, day)
	if dateErr != nil {
		fields := []domain.FieldError{{Field: "effective_from", Message: dateErr.Error()}}
		var ve *domain.ValidationError
		if errors.As(err, &ve) {
			fields = append(fields, ve.Fields...)
		}
		return GoalView{}, &domain.ValidationError{Fields: fields}
	}
	if err != nil {
		return GoalView{}, err
	}

	goals, err := loadGoals(ctx, s.q)
	if err != nil {
		return GoalView{}, err
	}
	if _, ok := goalInForce(goals, g.Metric, g.Muscle, g.EffectiveFrom); !ok {
		return GoalView{}, fmt.Errorf("%w: no %s goal is in force on %s", ErrNotFound, goalKey(g), g.EffectiveFrom)
	}
	return s.saveGoal(ctx, actor, g, now, set.Location)
}

// saveGoal stores g, replacing a row for the same metric, muscle and
// effective_from, and records the change. Setting and clearing goals both go
// through here.
func (s *Service) saveGoal(ctx context.Context, actor Actor, g domain.Goal, now time.Time, loc *time.Location) (GoalView, error) {
	var out GoalView
	err := s.inTx(ctx, func(q *db.Queries) error {
		goals, err := loadGoals(ctx, q)
		if err != nil {
			return err
		}
		var before any
		if prev, ok := goalInForce(goals, g.Metric, g.Muscle, g.EffectiveFrom); ok {
			before = goalView(prev, loc)
		}

		muscle := sql.NullString{String: string(g.Muscle), Valid: g.Muscle != ""}
		target := sql.NullFloat64{Float64: g.Target, Valid: g.Kind != domain.KindBeatPrevious && g.Kind != domain.KindNone}
		targetMax := sql.NullFloat64{Float64: g.TargetMax, Valid: g.Kind == domain.KindRange}
		stamp := db.FormatTime(now)

		existing, err := q.GetGoalAt(ctx, db.GetGoalAtParams{Metric: string(g.Metric), Muscle: muscle, EffectiveFrom: g.EffectiveFrom.String()})
		var row db.Goal
		switch {
		case err == nil:
			row, err = q.ReplaceGoal(ctx, db.ReplaceGoalParams{Kind: string(g.Kind), Target: target, TargetMax: targetMax, CreatedAt: stamp, ID: existing.ID})
		case errors.Is(err, sql.ErrNoRows):
			row, err = q.InsertGoal(ctx, db.InsertGoalParams{
				Metric: string(g.Metric), Kind: string(g.Kind), Target: target, TargetMax: targetMax,
				Muscle: muscle, EffectiveFrom: g.EffectiveFrom.String(), CreatedAt: stamp,
			})
		}
		if err != nil {
			return fmt.Errorf("save goal: %w", err)
		}
		saved, err := goalFromRow(row)
		if err != nil {
			return err
		}
		out = goalView(saved, loc)
		return recordChange(ctx, q, now, actor, "goal", goalKey(g), before, out)
	})
	return out, err
}

func goalKey(g domain.Goal) string {
	if g.Muscle != "" {
		return string(g.Metric) + ":" + string(g.Muscle)
	}
	return string(g.Metric)
}

// Goals returns the goals in force today, and optionally every goal row.
func (s *Service) Goals(ctx context.Context, history bool) (GoalsView, error) {
	set, err := loadSettings(ctx, s.q)
	if err != nil {
		return GoalsView{}, err
	}
	goals, err := loadGoals(ctx, s.q)
	if err != nil {
		return GoalsView{}, err
	}
	today := domain.DateOf(s.clock.Now(), set.Location)
	out := GoalsView{Date: today.String(), Current: []GoalView{}}

	type key struct {
		metric domain.Metric
		muscle domain.Muscle
	}
	var keys []key
	for _, g := range goals {
		if k := (key{g.Metric, g.Muscle}); !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	slices.SortFunc(keys, func(a, b key) int {
		if c := slices.Index(domain.AllMetrics, a.metric) - slices.Index(domain.AllMetrics, b.metric); c != 0 {
			return c
		}
		return slices.Index(domain.AllMuscles, a.muscle) - slices.Index(domain.AllMuscles, b.muscle)
	})
	for _, k := range keys {
		if g, ok := goalInForce(goals, k.metric, k.muscle, today); ok {
			out.Current = append(out.Current, goalView(g, set.Location))
		}
	}
	if history {
		out.History = make([]GoalView, len(goals))
		for i, g := range goals {
			out.History[i] = goalView(g, set.Location)
		}
	}
	return out, nil
}
