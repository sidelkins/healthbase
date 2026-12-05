// SPDX-License-Identifier: AGPL-3.0-or-later

package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/sidelkins/healthbase/internal/auth"
	"github.com/sidelkins/healthbase/internal/service"
)

type ingestSetsInput struct {
	Body service.SetsIngest
}

type ingestSetsOutput struct {
	Body service.SetsIngestResult
}

type weekDeltaInput struct {
	Week string `query:"week" default:"current" example:"current" doc:"current, previous, or any date (YYYY-MM-DD) in the week to show."`
}

type weekDeltaOutput struct {
	Body service.WeekDeltaView
}

type querySetsInput struct {
	From     string `query:"from" format:"date" doc:"First local day (YYYY-MM-DD), inclusive. Defaults to 6 days before to."`
	To       string `query:"to" format:"date" doc:"Last local day (YYYY-MM-DD), inclusive. Defaults to today, or 6 days after from."`
	Exercise string `query:"exercise" maxLength:"100" doc:"Only sets of this exercise (name or alias, any case). 404 if no exercise has that name."`
}

type querySetsOutput struct {
	Body service.SetsRange
}

type exercisesOutput struct {
	Body struct {
		Exercises []service.ExerciseView `json:"exercises" nullable:"false" doc:"Alphabetical."`
	}
}

type unmappedOutput struct {
	Body struct {
		Exercises []service.UnmappedExercise `json:"exercises" nullable:"false" doc:"Most-used first."`
	}
}

type setMusclesInput struct {
	ID   int64 `path:"id" minimum:"1" doc:"Exercise id, from listExercises or listUnmappedExercises."`
	Body service.ExerciseMusclesInput
}

type addAliasInput struct {
	ID   int64 `path:"id" minimum:"1" doc:"Exercise id, from listExercises or listUnmappedExercises."`
	Body struct {
		Alias string `json:"alias" minLength:"1" maxLength:"100" example:"flat bench" doc:"Another name for the exercise, matched ignoring case and extra spaces."`
	}
}

type removeAliasInput struct {
	ID    int64  `path:"id" minimum:"1" doc:"Exercise id, from listExercises or listUnmappedExercises."`
	Alias string `query:"alias" required:"true" minLength:"1" maxLength:"100" example:"flat bench" doc:"The alias to remove, matched ignoring case and extra spaces."`
}

type exerciseIDInput struct {
	ID int64 `path:"id" minimum:"1" doc:"Exercise id, from listExercises or listUnmappedExercises."`
}

type exerciseOutput struct {
	Body service.ExerciseView
}

type syncStatusOutput struct {
	Body struct {
		Adapters []service.SyncStatus `json:"adapters" nullable:"false" doc:"Every pull adapter that has run."`
	}
}

func registerLifting(api huma.API, d Deps) {
	huma.Register(api, protect(auth.ScopeIngest, huma.Operation{
		OperationID: "ingestSets",
		Method:      http.MethodPost,
		Path:        "/v1/ingest/sets",
		Summary:     "Store lifting sets",
		Description: "Stores a batch of sets from one source. Exercise names resolve through exercise names and " +
			"aliases; an unknown name creates an exercise without muscles, listed by listUnmappedExercises and in " +
			"unmapped_exercises here. Weights are in the batch's unit (lb by default, or kg) and stored in lb. " +
			"Re-sending is safe: a set with an external_id updates the stored one, and a batch without ids is " +
			"recognized by content. The raw request is kept in the ingest log for 30 days.",
		Tags: []string{tagIngest},
	}), func(ctx context.Context, in *ingestSetsInput) (*ingestSetsOutput, error) {
		res, err := d.Service.IngestSets(ctx, in.Body)
		if err != nil {
			return nil, apiError(ctx, d.Logger, err, inBody)
		}
		return &ingestSetsOutput{Body: res}, nil
	})

	huma.Register(api, protect(auth.ScopeRead, huma.Operation{
		OperationID: "getLiftingWeekDelta",
		Method:      http.MethodGet,
		Path:        "/v1/lifting/week-delta",
		Summary:     "This week's lifting volume against last week",
		Description: "For each muscle group, and an all row, returns volume (reps x weight in lb, warm-ups excluded) " +
			"this week so far, last week's total, last week's volume at the same point in the week (for fair " +
			"pacing), the volume still needed to beat last week, and roughly how many typical sets that is. A set " +
			"counts fully towards its exercise's primary muscles and secondary_muscle_credit of it towards " +
			"secondary ones. Use it for nudges like \"1,400 lb more quad volume beats last week\". Weeks start on " +
			"the configured week_start in the configured time zone.",
		Tags: []string{tagRead},
	}), func(ctx context.Context, in *weekDeltaInput) (*weekDeltaOutput, error) {
		res, err := d.Service.WeekDelta(ctx, in.Week)
		if err != nil {
			return nil, apiError(ctx, d.Logger, err, inQuery)
		}
		return &weekDeltaOutput{Body: res}, nil
	})

	huma.Register(api, protect(auth.ScopeRead, huma.Operation{
		OperationID: "querySets",
		Method:      http.MethodGet,
		Path:        "/v1/sets",
		Summary:     "Lifting sets for a date range",
		Description: "Returns every stored set in the range (default: the last 7 days including today; at most 366 " +
			"days), oldest first, with weights in lb and each set's volume, optionally for one exercise. For weekly " +
			"volume per muscle use getLiftingWeekDelta.",
		Tags:   []string{tagRead},
		Errors: []int{http.StatusNotFound},
	}), func(ctx context.Context, in *querySetsInput) (*querySetsOutput, error) {
		res, err := d.Service.QuerySets(ctx, service.SetsQuery{From: in.From, To: in.To, Exercise: in.Exercise})
		if err != nil {
			return nil, apiError(ctx, d.Logger, err, inQuery)
		}
		return &querySetsOutput{Body: res}, nil
	})

	huma.Register(api, protect(auth.ScopeRead, huma.Operation{
		OperationID: "listExercises",
		Method:      http.MethodGet,
		Path:        "/v1/exercises",
		Summary:     "All exercises",
		Description: "Every exercise with its aliases and the muscle groups it trains.",
		Tags:        []string{tagRead},
	}), func(ctx context.Context, _ *struct{}) (*exercisesOutput, error) {
		res, err := d.Service.ListExercises(ctx)
		if err != nil {
			return nil, apiError(ctx, d.Logger, err, inQuery)
		}
		out := &exercisesOutput{}
		out.Body.Exercises = res
		return out, nil
	})

	huma.Register(api, protect(auth.ScopeRead, huma.Operation{
		OperationID: "listUnmappedExercises",
		Method:      http.MethodGet,
		Path:        "/v1/exercises/unmapped",
		Summary:     "Exercises without muscles",
		Description: "Exercises created from unknown names that have no muscle groups yet, most-used first. Their " +
			"volume counts only towards the all row of getLiftingWeekDelta until they are mapped with " +
			"setExerciseMuscles.",
		Tags: []string{tagRead},
	}), func(ctx context.Context, _ *struct{}) (*unmappedOutput, error) {
		res, err := d.Service.UnmappedExercises(ctx)
		if err != nil {
			return nil, apiError(ctx, d.Logger, err, inQuery)
		}
		out := &unmappedOutput{}
		out.Body.Exercises = res
		return out, nil
	})

	huma.Register(api, protect(auth.ScopeAdmin, huma.Operation{
		OperationID: "setExerciseMuscles",
		Method:      http.MethodPut,
		Path:        "/v1/exercises/{id}/muscles",
		Summary:     "Set the muscles an exercise trains",
		Description: "Replaces the exercise's primary and secondary muscle groups. Week-delta uses the new mapping for " +
			"every set of the exercise, past ones included. Recorded in the change log.",
		Tags:   []string{tagAdmin},
		Errors: []int{http.StatusNotFound},
	}), func(ctx context.Context, in *setMusclesInput) (*exerciseOutput, error) {
		res, err := d.Service.SetExerciseMuscles(ctx, actor(ctx), in.ID, in.Body)
		if err != nil {
			return nil, apiError(ctx, d.Logger, err, inBody)
		}
		return &exerciseOutput{Body: res}, nil
	})

	huma.Register(api, protect(auth.ScopeAdmin, huma.Operation{
		OperationID: "addExerciseAlias",
		Method:      http.MethodPost,
		Path:        "/v1/exercises/{id}/aliases",
		Summary:     "Add another name for an exercise",
		Description: "Sets ingested later under this name count for the exercise. Refused with 422 when the name " +
			"already belongs to another exercise; adding an alias the exercise already has changes nothing. " +
			"Recorded in the change log.",
		Tags:   []string{tagAdmin},
		Errors: []int{http.StatusNotFound},
	}), func(ctx context.Context, in *addAliasInput) (*exerciseOutput, error) {
		res, err := d.Service.AddExerciseAlias(ctx, actor(ctx), in.ID, in.Body.Alias)
		if err != nil {
			return nil, apiError(ctx, d.Logger, err, inBody)
		}
		return &exerciseOutput{Body: res}, nil
	})

	huma.Register(api, protect(auth.ScopeAdmin, huma.Operation{
		OperationID: "removeExerciseAlias",
		Method:      http.MethodDelete,
		Path:        "/v1/exercises/{id}/aliases",
		Summary:     "Remove one of an exercise's names",
		Description: "Sets already stored keep their exercise; sets sent later under that name create a new, unmapped " +
			"exercise. 404 when the exercise doesn't have the alias. Recorded in the change log.",
		Tags:   []string{tagAdmin},
		Errors: []int{http.StatusNotFound},
	}), func(ctx context.Context, in *removeAliasInput) (*exerciseOutput, error) {
		res, err := d.Service.RemoveExerciseAlias(ctx, actor(ctx), in.ID, in.Alias)
		if err != nil {
			return nil, apiError(ctx, d.Logger, err, inQuery)
		}
		return &exerciseOutput{Body: res}, nil
	})

	huma.Register(api, protect(auth.ScopeRead, huma.Operation{
		OperationID: "getExercise",
		Method:      http.MethodGet,
		Path:        "/v1/exercises/{id}",
		Summary:     "One exercise",
		Description: "The exercise's name, aliases and primary and secondary muscle groups.",
		Tags:        []string{tagRead},
		Errors:      []int{http.StatusNotFound},
	}), func(ctx context.Context, in *exerciseIDInput) (*exerciseOutput, error) {
		res, err := d.Service.Exercise(ctx, in.ID)
		if err != nil {
			return nil, apiError(ctx, d.Logger, err, inQuery)
		}
		return &exerciseOutput{Body: res}, nil
	})

	huma.Register(api, protect(auth.ScopeRead, huma.Operation{
		OperationID: "getSyncStatus",
		Method:      http.MethodGet,
		Path:        "/v1/sync",
		Summary:     "Pull adapter status",
		Description: "When each pull adapter (such as opengym) last ran, last succeeded and last failed, with the error.",
		Tags:        []string{tagRead},
	}), func(ctx context.Context, _ *struct{}) (*syncStatusOutput, error) {
		res, err := d.Service.SyncStatuses(ctx)
		if err != nil {
			return nil, apiError(ctx, d.Logger, err, inQuery)
		}
		out := &syncStatusOutput{}
		out.Body.Adapters = res
		return out, nil
	})
}
