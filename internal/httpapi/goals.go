// SPDX-License-Identifier: AGPL-3.0-or-later

package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/sidelkins/healthbase/internal/auth"
	"github.com/sidelkins/healthbase/internal/service"
)

type statusTodayOutput struct {
	Body service.StatusToday
}

type getGoalsInput struct {
	History bool `query:"history" doc:"Also return every goal ever set, including past and scheduled ones."`
}

type getGoalsOutput struct {
	Body service.GoalsView
}

type setGoalInput struct {
	Body service.GoalInput
}

type setGoalOutput struct {
	Body service.GoalView
}

type getSettingsOutput struct {
	Body service.SettingsView
}

type updateSettingsInput struct {
	Body service.SettingsUpdate
}

func registerGoals(api huma.API, d Deps) {
	huma.Register(api, huma.Operation{
		OperationID: "getStatusToday",
		Method:      http.MethodGet,
		Path:        "/v1/status/today",
		Summary:     "Today's progress towards the daily goals",
		Description: "The main endpoint for nudges. For each daily metric it returns the goal, today's value so far, " +
			"what remains (min and range goals) or how much headroom is left (max goals), and whether the goal is met. " +
			"time_left_hours counts down to the configured day end, and steps_per_hour_needed is the pace needed to " +
			"reach the steps goal in that time. All math is done here; quote the numbers rather than recomputing them.",
		Tags:     []string{tagRead},
		Security: requireScope(auth.ScopeRead),
	}, func(ctx context.Context, _ *struct{}) (*statusTodayOutput, error) {
		res, err := d.Service.StatusToday(ctx)
		if err != nil {
			return nil, apiError(ctx, d.Logger, err, inQuery)
		}
		return &statusTodayOutput{Body: res}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "getGoals",
		Method:      http.MethodGet,
		Path:        "/v1/goals",
		Summary:     "Goals in force today",
		Description: "Returns the goal in force today for each metric (and each muscle with its own lifting goal). " +
			"With history=true, also every goal row so you can see what changed and when.",
		Tags:     []string{tagRead},
		Security: requireScope(auth.ScopeRead),
	}, func(ctx context.Context, in *getGoalsInput) (*getGoalsOutput, error) {
		res, err := d.Service.Goals(ctx, in.History)
		if err != nil {
			return nil, apiError(ctx, d.Logger, err, inQuery)
		}
		return &getGoalsOutput{Body: res}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "setGoal",
		Method:      http.MethodPut,
		Path:        "/v1/goals",
		Summary:     "Set a goal",
		Description: "Sets the goal for a metric (and optionally a muscle) from effective_from onwards, default today. " +
			"Days before effective_from keep their previous goal. Setting a goal for the same metric, muscle and " +
			"effective_from again replaces it. Every change is recorded in the change log.",
		Tags:     []string{tagAdmin},
		Security: requireScope(auth.ScopeAdmin),
	}, func(ctx context.Context, in *setGoalInput) (*setGoalOutput, error) {
		res, err := d.Service.SetGoal(ctx, actor(ctx), in.Body)
		if err != nil {
			return nil, apiError(ctx, d.Logger, err, inBody)
		}
		return &setGoalOutput{Body: res}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "getSettings",
		Method:      http.MethodGet,
		Path:        "/v1/settings",
		Summary:     "Current settings",
		Tags:        []string{tagAdmin},
		Security:    requireScope(auth.ScopeAdmin),
	}, func(ctx context.Context, _ *struct{}) (*getSettingsOutput, error) {
		res, err := d.Service.Settings(ctx)
		if err != nil {
			return nil, apiError(ctx, d.Logger, err, inQuery)
		}
		return &getSettingsOutput{Body: res}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "updateSettings",
		Method:      http.MethodPut,
		Path:        "/v1/settings",
		Summary:     "Change settings",
		Description: "Changes the settings present in the body and keeps the others. Returns all settings. " +
			"Every changed setting is recorded in the change log.",
		Tags:     []string{tagAdmin},
		Security: requireScope(auth.ScopeAdmin),
	}, func(ctx context.Context, in *updateSettingsInput) (*getSettingsOutput, error) {
		res, err := d.Service.UpdateSettings(ctx, actor(ctx), in.Body)
		if err != nil {
			return nil, apiError(ctx, d.Logger, err, inBody)
		}
		return &getSettingsOutput{Body: res}, nil
	})
}
