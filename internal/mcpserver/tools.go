// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpserver

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/sidelkins/healthbase/internal/auth"
	"github.com/sidelkins/healthbase/internal/domain"
	"github.com/sidelkins/healthbase/internal/service"
)

type tools struct {
	svc     *service.Service
	logger  *slog.Logger
	granted map[auth.Scope]bool
}

// Tool arguments. Descriptions are written for the model calling the tool.

type noArgs struct{}

type weekArgs struct {
	Week string `json:"week,omitempty" jsonschema:"Which week: current (default), previous, or any date (YYYY-MM-DD) inside the week."`
}

type goalsArgs struct {
	History bool `json:"history,omitempty" jsonschema:"Also return every goal ever set, including scheduled and removed ones. Default false."`
}

type setGoalArgs struct {
	Metric        string   `json:"metric" jsonschema:"What the goal measures: steps_daily (steps), calories_daily (kcal), protein_g_daily (grams of protein) or lifting_volume_weekly (lb of reps x weight per week)."`
	Kind          string   `json:"kind" jsonschema:"min: reach at least target. max: stay at or below target. range: stay between target and target_max. beat_previous: exceed last week's volume (lifting_volume_weekly only; no target)."`
	Target        *float64 `json:"target,omitempty" jsonschema:"Positive number in the metric's unit; the lower bound for range. Omit for beat_previous."`
	TargetMax     *float64 `json:"target_max,omitempty" jsonschema:"Upper bound for range goals only; must be at least target."`
	Muscle        string   `json:"muscle,omitempty" jsonschema:"lifting_volume_weekly only: set a goal for one muscle group, overriding the all-muscle goal for it. Omit for the all-muscle goal."`
	EffectiveFrom string   `json:"effective_from,omitempty" jsonschema:"First local day (YYYY-MM-DD) the goal applies. Default today. Earlier days keep their previous goal."`
}

type clearGoalArgs struct {
	Metric        string `json:"metric" jsonschema:"The metric whose goal to remove: steps_daily, calories_daily, protein_g_daily or lifting_volume_weekly."`
	Muscle        string `json:"muscle,omitempty" jsonschema:"lifting_volume_weekly only: remove that muscle's own goal, so the all-muscle goal applies to it again."`
	EffectiveFrom string `json:"effective_from,omitempty" jsonschema:"First local day (YYYY-MM-DD) without the goal. Default today."`
}

type quickAddArgs struct {
	Name       string   `json:"name,omitempty" jsonschema:"What was eaten, for example 'Protein shake'."`
	Meal       string   `json:"meal,omitempty" jsonschema:"Optional meal slot."`
	Calories   *float64 `json:"calories,omitempty" jsonschema:"Energy in kcal."`
	ProteinG   *float64 `json:"protein_g,omitempty" jsonschema:"Protein in grams."`
	CarbsG     *float64 `json:"carbs_g,omitempty" jsonschema:"Carbohydrates in grams."`
	FatG       *float64 `json:"fat_g,omitempty" jsonschema:"Fat in grams."`
	ExternalID string   `json:"external_id,omitempty" jsonschema:"Optional unique id for this food; repeating a call with the same id does not log it twice."`
}

type mapMusclesArgs struct {
	ExerciseID int64    `json:"exercise_id" jsonschema:"The exercise's id, from list_unmapped_exercises."`
	Primary    []string `json:"primary" jsonschema:"Muscle groups the exercise mainly trains; credited with each set's full volume. At least one."`
	Secondary  []string `json:"secondary,omitempty" jsonschema:"Muscle groups it trains less; credited with secondary_muscle_credit (default 0.5) of the volume."`
}

type rangeArgs struct {
	From string `json:"from,omitempty" jsonschema:"First local day (YYYY-MM-DD), inclusive. Default: 6 days before to."`
	To   string `json:"to,omitempty" jsonschema:"Last local day (YYYY-MM-DD), inclusive. Default: today, or 6 days after from. At most 366 days in all."`
}

type nutritionArgs struct {
	From  string `json:"from,omitempty" jsonschema:"First local day (YYYY-MM-DD), inclusive. Default: 6 days before to."`
	To    string `json:"to,omitempty" jsonschema:"Last local day (YYYY-MM-DD), inclusive. Default: today, or 6 days after from. At most 366 days in all."`
	Group string `json:"group,omitempty" jsonschema:"day (default): totals per day. entry: each day's foods too."`
}

type setsArgs struct {
	From     string `json:"from,omitempty" jsonschema:"First local day (YYYY-MM-DD), inclusive. Default: 6 days before to."`
	To       string `json:"to,omitempty" jsonschema:"Last local day (YYYY-MM-DD), inclusive. Default: today, or 6 days after from. At most 366 days in all."`
	Exercise string `json:"exercise,omitempty" jsonschema:"Only sets of this exercise, by name or alias (any case). Omit for all exercises."`
}

// Tool results that are lists are wrapped in an object.

type unmappedResult struct {
	Exercises []service.UnmappedExercise `json:"exercises"`
}

func enumOf[T ~string](vs []T) []any {
	out := make([]any, len(vs))
	for i, v := range vs {
		out[i] = string(v)
	}
	return out
}

var (
	metricEnum = enumOf(domain.AllMetrics)
	kindEnum   = enumOf(domain.AllGoalKinds)
	muscleEnum = enumOf(domain.AllMuscles)
	mealEnum   = enumOf(domain.AllMeals)
)

func readOnly(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{Title: title, ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: new(false)}
}

func writes(title string, idempotent bool) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{Title: title, IdempotentHint: idempotent, DestructiveHint: new(false), OpenWorldHint: new(false)}
}

func (t tools) register(s *mcp.Server) {
	add(t, s, auth.ScopeRead, &mcp.Tool{
		Name:        "get_status_today",
		Annotations: readOnly("Today's progress"),
		Description: "Returns today's progress towards the daily goals, already computed: steps, calories (kcal) and protein (g), " +
			"each with current value, goal, remaining (to reach a min goal) or headroom (before exceeding a max goal), and whether it is met. " +
			"Also the hours left until the day's end hour, steps_per_hour_needed and protein_g_per_hour_needed to finish on time, " +
			"and when food was last logged (a long gap may mean meals aren't logged yet). Use this for daily nudges such as " +
			"\"2,000 more steps to hit 10k\". Lifting is weekly: use get_lifting_week_delta for it.",
	}, nil, func(ctx context.Context, _ service.Actor, _ noArgs) (service.StatusToday, error) {
		return t.svc.StatusToday(ctx)
	})

	add(t, s, auth.ScopeRead, &mcp.Tool{
		Name:        "get_lifting_week_delta",
		Annotations: readOnly("Lifting volume vs last week"),
		Description: "Returns lifting volume (reps x weight in lb, warm-ups excluded) per muscle group for a week against the week " +
			"before, plus an \"all\" row first. Per row: this_week_so_far, last_week_total, last_week_same_point (last week up to " +
			"the same weekday and time, for fair pacing), ahead_of_last_week, needed_to_beat_last_week (lb still needed to " +
			"exceed last week; 0 once beaten), approx_sets_needed (about how many typical sets that is; null without enough " +
			"history) and the lifting goal status. A set counts fully for its exercise's primary muscles and partly for " +
			"secondary ones. Use it for nudges like \"1,400 lb more quad volume beats last week\". unmapped_exercises lists " +
			"exercises whose volume only counts in the all row.",
	}, nil, func(ctx context.Context, _ service.Actor, in weekArgs) (service.WeekDeltaView, error) {
		return t.svc.WeekDelta(ctx, in.Week)
	})

	add(t, s, auth.ScopeRead, &mcp.Tool{
		Name:        "get_goals",
		Annotations: readOnly("Current goals"),
		Description: "Returns the goals in force today: one per metric (steps_daily in steps, calories_daily in kcal, " +
			"protein_g_daily in grams, lifting_volume_weekly in lb) plus per-muscle lifting goals, each with kind (min, max, " +
			"range, beat_previous), target and the day it took effect. With history=true, also every goal ever set, " +
			"including scheduled ones and removals (kind none).",
	}, nil, func(ctx context.Context, _ service.Actor, in goalsArgs) (service.GoalsView, error) {
		return t.svc.Goals(ctx, in.History)
	})

	add(t, s, auth.ScopeAdmin, &mcp.Tool{
		Name:        "set_goal",
		Annotations: writes("Set a goal", true),
		Description: "Sets the goal for a metric from effective_from (default today) onwards; earlier days keep their old goal, " +
			"so history stays correct. Setting the same metric, muscle and day again replaces that goal. Only use it when " +
			"the user asks to change a goal. Returns the stored goal. The change is recorded in the change log.",
	}, map[string][]any{"metric": metricEnum, "kind": kindEnum, "muscle": muscleEnum},
		func(ctx context.Context, actor service.Actor, in setGoalArgs) (service.GoalView, error) {
			return t.svc.SetGoal(ctx, actor, service.GoalInput{
				Metric: in.Metric, Kind: in.Kind, Target: in.Target, TargetMax: in.TargetMax,
				Muscle: in.Muscle, EffectiveFrom: in.EffectiveFrom,
			})
		})

	add(t, s, auth.ScopeAdmin, &mcp.Tool{
		Name:        "clear_goal",
		Annotations: writes("Remove a goal", true),
		Description: "Removes the goal for a metric (and optionally one muscle) from effective_from (default today) onwards. " +
			"Earlier days keep their goal. Removing a per-muscle lifting goal makes that muscle follow the all-muscle goal " +
			"again. Only use it when the user asks to drop a goal. Fails with not found when no goal is in force that day.",
	}, map[string][]any{"metric": metricEnum, "muscle": muscleEnum},
		func(ctx context.Context, actor service.Actor, in clearGoalArgs) (service.GoalView, error) {
			return t.svc.ClearGoal(ctx, actor, service.GoalClear{Metric: in.Metric, Muscle: in.Muscle, EffectiveFrom: in.EffectiveFrom})
		})

	add(t, s, auth.ScopeIngest, &mcp.Tool{
		Name:        "quick_add_nutrition",
		Annotations: writes("Log food", false),
		Description: "Logs something the user ate just now, with at least one of calories (kcal), protein_g, carbs_g or fat_g. " +
			"Use it when the user tells you what they ate; estimate values only if they ask you to. Returns the stored entry " +
			"and today's new totals. An identical entry in the same minute is ignored, so retrying is safe.",
	}, map[string][]any{"meal": mealEnum},
		func(ctx context.Context, _ service.Actor, in quickAddArgs) (service.NutritionQuickAddResult, error) {
			return t.svc.QuickAddNutrition(ctx, service.NutritionQuickAdd{
				Name: in.Name, Meal: in.Meal, Calories: in.Calories, ProteinG: in.ProteinG, CarbsG: in.CarbsG,
				FatG: in.FatG, ExternalID: in.ExternalID,
			})
		})

	add(t, s, auth.ScopeRead, &mcp.Tool{
		Name:        "list_unmapped_exercises",
		Annotations: readOnly("Exercises without muscles"),
		Description: "Returns exercises that have no muscle groups yet (created when sets arrived under an unknown name), " +
			"most-used first, with their id, how many sets use them and when they were last done. Their volume counts only " +
			"in the all row of get_lifting_week_delta until mapped with map_exercise_muscles.",
	}, nil, func(ctx context.Context, _ service.Actor, _ noArgs) (unmappedResult, error) {
		ex, err := t.svc.UnmappedExercises(ctx)
		return unmappedResult{Exercises: ex}, err
	})

	add(t, s, auth.ScopeAdmin, &mcp.Tool{
		Name:        "map_exercise_muscles",
		Annotations: writes("Map an exercise to muscles", true),
		Description: "Sets the primary and secondary muscle groups an exercise trains, replacing any it had. Weekly volume per " +
			"muscle then counts every set of the exercise, past ones included. Get the id from list_unmapped_exercises. " +
			"Confirm the mapping with the user if the exercise is unfamiliar. Returns the exercise.",
	}, map[string][]any{"primary": muscleEnum, "secondary": muscleEnum},
		func(ctx context.Context, actor service.Actor, in mapMusclesArgs) (service.ExerciseView, error) {
			return t.svc.SetExerciseMuscles(ctx, actor, in.ExerciseID, service.ExerciseMusclesInput{Primary: in.Primary, Secondary: in.Secondary})
		})

	add(t, s, auth.ScopeRead, &mcp.Tool{
		Name:        "query_steps",
		Annotations: readOnly("Steps by day"),
		Description: "Returns the step count of each day in a date range (default: the last 7 days including today), with the " +
			"source used for each day. Use it for questions about past days; for today's progress use get_status_today.",
	}, nil, func(ctx context.Context, _ service.Actor, in rangeArgs) (service.StepsRange, error) {
		return t.svc.QuerySteps(ctx, service.StepsQuery{From: in.From, To: in.To})
	})

	add(t, s, auth.ScopeRead, &mcp.Tool{
		Name:        "query_nutrition",
		Annotations: readOnly("Nutrition by day"),
		Description: "Returns calories (kcal), protein, carbs and fat (g) for each day in a date range (default: the last 7 " +
			"days including today), with totals and a daily average over days that have entries. With group=entry, each day " +
			"also lists the foods logged. For today's progress against goals use get_status_today.",
	}, map[string][]any{"group": {"day", "entry"}},
		func(ctx context.Context, _ service.Actor, in nutritionArgs) (service.NutritionRange, error) {
			return t.svc.QueryNutrition(ctx, service.NutritionQuery{From: in.From, To: in.To, Group: in.Group})
		})

	add(t, s, auth.ScopeRead, &mcp.Tool{
		Name:        "query_sets",
		Annotations: readOnly("Lifting sets"),
		Description: "Returns every lifting set in a date range (default: the last 7 days including today), oldest first: " +
			"exercise, reps, weight_lb, whether it was a warm-up, and its volume (reps x weight_lb), with totals. Optionally " +
			"for one exercise by name or alias. Use it for questions about specific lifts; for weekly volume per muscle use " +
			"get_lifting_week_delta.",
	}, nil, func(ctx context.Context, _ service.Actor, in setsArgs) (service.SetsRange, error) {
		return t.svc.QuerySets(ctx, service.SetsQuery{From: in.From, To: in.To, Exercise: in.Exercise})
	})
}

// add registers a tool if the server's token holds scope. enums restricts
// string properties (or the items of string arrays) to the given values.
func add[In, Out any](t tools, s *mcp.Server, scope auth.Scope, tool *mcp.Tool, enums map[string][]any,
	h func(context.Context, service.Actor, In) (Out, error)) {
	if !t.granted[scope] {
		return
	}
	schema, err := jsonschema.For[In](nil)
	if err != nil {
		panic(fmt.Sprintf("tool %s: input schema: %v", tool.Name, err))
	}
	for name, values := range enums {
		p, ok := schema.Properties[name]
		if !ok {
			panic(fmt.Sprintf("tool %s: no property %q to restrict", tool.Name, name))
		}
		if p.Items != nil {
			p.Items.Enum = values
		} else {
			p.Enum = values
		}
	}
	tool.InputSchema = schema
	mcp.AddTool(s, tool, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		var zero Out
		actor, err := principal(req, scope)
		if err != nil {
			return nil, zero, err
		}
		out, err := h(ctx, actor, in)
		if err != nil {
			return nil, zero, toolError(ctx, t.logger, tool.Name, err)
		}
		return nil, out, nil
	})
}
