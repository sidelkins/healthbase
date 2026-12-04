// SPDX-License-Identifier: AGPL-3.0-or-later

package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/sidelkins/healthbase/internal/auth"
	"github.com/sidelkins/healthbase/internal/service"
)

const (
	tagIngest = "ingest"
	tagRead   = "read"
	tagAdmin  = "admin"
)

type ingestStepsInput struct {
	Body service.StepsIngest
}

type ingestStepsOutput struct {
	Body service.StepsIngestResult
}

type queryStepsInput struct {
	From string `query:"from" format:"date" doc:"First local day (YYYY-MM-DD), inclusive. Defaults to 6 days before to."`
	To   string `query:"to" format:"date" doc:"Last local day (YYYY-MM-DD), inclusive. Defaults to today, or 6 days after from."`
}

type queryStepsOutput struct {
	Body service.StepsRange
}

func registerSteps(api huma.API, d Deps) {
	huma.Register(api, huma.Operation{
		OperationID: "ingestSteps",
		Method:      http.MethodPost,
		Path:        "/v1/ingest/steps",
		Summary:     "Report steps for a day",
		Description: "Stores a step count for one local day from one source. Use mode total (the default) to send the " +
			"source's running total for the day; re-sending it is harmless. Use mode delta to add steps; a re-sent delta " +
			"is ignored. The raw request is kept in the ingest log for 30 days.",
		Tags:     []string{tagIngest},
		Security: requireScope(auth.ScopeIngest),
	}, func(ctx context.Context, in *ingestStepsInput) (*ingestStepsOutput, error) {
		res, err := d.Service.IngestSteps(ctx, in.Body)
		if err != nil {
			return nil, apiError(ctx, d.Logger, err, inBody)
		}
		return &ingestStepsOutput{Body: res}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "querySteps",
		Method:      http.MethodGet,
		Path:        "/v1/steps",
		Summary:     "Daily steps for a date range",
		Description: "Returns the effective step count for every local day in the range (default: the last 7 days " +
			"including today; at most 366 days), the count from each source, and the total and daily average. " +
			"Use it for questions about past days; for today's progress towards the goal use getStatusToday.",
		Tags:     []string{tagRead},
		Security: requireScope(auth.ScopeRead),
	}, func(ctx context.Context, in *queryStepsInput) (*queryStepsOutput, error) {
		res, err := d.Service.QuerySteps(ctx, service.StepsQuery{From: in.From, To: in.To})
		if err != nil {
			return nil, apiError(ctx, d.Logger, err, inQuery)
		}
		return &queryStepsOutput{Body: res}, nil
	})
}
