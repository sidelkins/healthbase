// SPDX-License-Identifier: AGPL-3.0-or-later

// Package httpapi wires the REST API: chi routing, huma operations (which
// generate the OpenAPI document) and bearer-token authentication.
package httpapi

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/sidelkins/healthbase/internal/auth"
	"github.com/sidelkins/healthbase/internal/service"
)

// HealthChecker reports whether the service's dependencies are usable.
type HealthChecker interface {
	Ping(ctx context.Context) error
}

// Deps are the collaborators of the HTTP layer.
type Deps struct {
	Logger    *slog.Logger
	Tokens    *auth.TokenSet
	Service   *service.Service
	Health    HealthChecker
	Version   string
	SourceURL string
	// MCP serves /mcp when set. It does its own bearer-token auth.
	MCP http.Handler
	// UI serves /ui when set, and / redirects to it. It does its own auth.
	UI http.Handler
}

// New returns the root HTTP handler.
func New(d Deps) http.Handler {
	r := newRouter(d)
	registerAll(newAPI(r, d), d)
	if d.MCP != nil {
		r.Handle("/mcp", d.MCP)
	}
	if d.UI != nil {
		r.Mount("/ui", d.UI)
		r.Get("/", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/ui/", http.StatusFound)
		})
	}
	return r
}

// registerAll registers every REST operation.
func registerAll(api huma.API, d Deps) {
	registerSystem(api, d)
	registerSteps(api, d)
	registerGoals(api, d)
	registerNutrition(api, d)
	registerLifting(api, d)
	registerChangeLog(api, d)
}

func newRouter(d Deps) chi.Router {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(requestLogger(d.Logger))
	r.Use(recoverer(d.Logger))
	r.Use(ingestLog(d.Service, d.Logger))
	return r
}

// newAPI creates the huma API on r. Operations must be registered after this
// returns so that they pass through the auth middleware.
func newAPI(r chi.Router, d Deps) huma.API {
	cfg := huma.DefaultConfig("Healthbase API", d.Version)
	cfg.Info.Description = "Self-hosted health data aggregator. Ingests steps, nutrition and lifting data, " +
		"holds goals, and answers \"how far am I from my goals\" questions. " +
		"The same capabilities are available to AI agents as MCP tools over Streamable HTTP at /mcp, with the same " +
		"bearer tokens. Licensed AGPL-3.0-or-later; source code: " + d.SourceURL
	cfg.Info.License = &huma.License{Name: "AGPL-3.0-or-later", Identifier: "AGPL-3.0-or-later"}
	cfg.Tags = []*huma.Tag{
		{Name: tagIngest, Description: "Send data in. Needs a token with the ingest scope. Every ingest path is idempotent."},
		{Name: tagRead, Description: "Computed progress and raw data. Needs the read scope."},
		{Name: tagAdmin, Description: "Goals, settings and exercise mappings. Needs the admin scope; changes are recorded in the change log."},
		{Name: tagSystem, Description: "Health and service information. No token needed."},
	}
	cfg.Components.SecuritySchemes = map[string]*huma.SecurityScheme{
		securityScheme: {
			Type:        "http",
			Scheme:      "bearer",
			Description: "Static API token from HEALTHBASE_TOKENS. Each operation lists the scope it needs: ingest, read or admin.",
		},
	}
	// The docs page loads its UI from a CDN, and the schema-link hook adds a
	// `$schema` member to every response body; neither is wanted here.
	cfg.DocsPath = ""
	cfg.SchemasPath = ""
	cfg.CreateHooks = nil

	api := humachi.New(r, cfg)
	api.UseMiddleware(authMiddleware(api, d.Tokens))
	return api
}
