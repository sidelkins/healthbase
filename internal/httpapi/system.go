// SPDX-License-Identifier: AGPL-3.0-or-later

package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
)

const tagSystem = "system"

type healthOutput struct {
	Body struct {
		Status string `json:"status" enum:"ok" doc:"Always \"ok\"; failures return 503."`
	}
}

type aboutOutput struct {
	Body struct {
		Name       string `json:"name" example:"healthbase"`
		Version    string `json:"version" example:"v0.1.0"`
		License    string `json:"license" example:"AGPL-3.0-or-later"`
		SourceCode string `json:"source_code" format:"uri" doc:"Where to get the source code of this running version (AGPL-3.0 section 13)."`
	}
}

func registerSystem(api huma.API, d Deps) {
	huma.Register(api, huma.Operation{
		OperationID: "healthz",
		Method:      http.MethodGet,
		Path:        "/healthz",
		Summary:     "Health check",
		Description: "Unauthenticated. Returns 200 when the service and its database are usable, 503 otherwise.",
		Tags:        []string{tagSystem},
		Errors:      []int{http.StatusServiceUnavailable},
	}, func(ctx context.Context, _ *struct{}) (*healthOutput, error) {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if err := d.Health.Ping(ctx); err != nil {
			d.Logger.ErrorContext(ctx, "health check failed", "error", err)
			return nil, huma.Error503ServiceUnavailable("database unavailable")
		}
		out := &healthOutput{}
		out.Body.Status = "ok"
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "getAbout",
		Method:      http.MethodGet,
		Path:        "/v1/about",
		Summary:     "Service name, version, license and source code location",
		Description: "Unauthenticated, so anyone using this service over the network can find its source code.",
		Tags:        []string{tagSystem},
	}, func(context.Context, *struct{}) (*aboutOutput, error) {
		out := &aboutOutput{}
		out.Body.Name = "healthbase"
		out.Body.Version = d.Version
		out.Body.License = "AGPL-3.0-or-later"
		out.Body.SourceCode = d.SourceURL
		return out, nil
	})
}
