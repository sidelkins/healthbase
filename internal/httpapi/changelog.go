// SPDX-License-Identifier: AGPL-3.0-or-later

package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/sidelkins/healthbase/internal/auth"
	"github.com/sidelkins/healthbase/internal/service"
)

type changesInput struct {
	Limit int `query:"limit" minimum:"1" maximum:"500" default:"50" doc:"How many entries to return, newest first."`
}

type changesOutput struct {
	Body struct {
		Changes []service.ChangeEntry `json:"changes" nullable:"false" doc:"Newest first."`
	}
}

func registerChangeLog(api huma.API, d Deps) {
	huma.Register(api, protect(auth.ScopeRead, huma.Operation{
		OperationID: "getChangeLog",
		Method:      http.MethodGet,
		Path:        "/v1/changes",
		Summary:     "Recent changes to goals, settings and exercises",
		Description: "Every change to goals, settings, exercise muscles and aliases, newest first, with who made it " +
			"(ui, api:<token name> or mcp:<token name>) and the value before and after.",
		Tags: []string{tagRead},
	}), func(ctx context.Context, in *changesInput) (*changesOutput, error) {
		res, err := d.Service.ChangeLog(ctx, in.Limit)
		if err != nil {
			return nil, apiError(ctx, d.Logger, err, inQuery)
		}
		out := &changesOutput{}
		out.Body.Changes = res
		return out, nil
	})
}
