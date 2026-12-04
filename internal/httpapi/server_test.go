// SPDX-License-Identifier: AGPL-3.0-or-later

package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"github.com/sidelkins/healthbase/internal/auth"
)

const (
	readSecret   = "read-read-read-read-read-read-read-read"
	ingestSecret = "ingest-ingest-ingest-ingest-ingest-ingest"
	adminSecret  = "admin-admin-admin-admin-admin-admin-admin"
	multiSecret  = "multi-multi-multi-multi-multi-multi-multi"
)

type fakeHealth struct{ err error }

func (f fakeHealth) Ping(context.Context) error { return f.err }

type testServer struct {
	handler http.Handler
	logs    *bytes.Buffer
}

// newTestServer builds the real handler plus one probe operation per scope,
// standing in for the endpoints later phases add.
func newTestServer(t *testing.T, health HealthChecker) testServer {
	t.Helper()
	tokens, err := auth.ParseTokens(strings.Join([]string{
		"reader:read:" + readSecret,
		"ingester:ingest:" + ingestSecret,
		"boss:admin:" + adminSecret,
		"multi:read,ingest:" + multiSecret,
	}, ";"))
	if err != nil {
		t.Fatal(err)
	}
	logs := &bytes.Buffer{}
	d := Deps{
		Logger:    slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Tokens:    tokens,
		Health:    health,
		Version:   "test",
		SourceURL: "https://example.com/healthbase",
	}
	r := newRouter(d)
	api := newAPI(r, d)
	registerSystem(api, d)

	type probeOut struct {
		Body struct {
			Token string `json:"token"`
		}
	}
	for _, s := range auth.AllScopes {
		huma.Register(api, huma.Operation{
			OperationID: "probe-" + string(s),
			Method:      http.MethodGet,
			Path:        "/v1/probe/" + string(s),
			Security:    requireScope(s),
		}, func(ctx context.Context, _ *struct{}) (*probeOut, error) {
			p, ok := auth.PrincipalFrom(ctx)
			if !ok {
				return nil, errors.New("no principal in context")
			}
			out := &probeOut{}
			out.Body.Token = p.Name
			return out, nil
		})
	}
	return testServer{handler: r, logs: logs}
}

func (s testServer) do(t *testing.T, method, path, authz string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	if authz != "" {
		req.Header.Set("Authorization", authz)
	}
	rec := httptest.NewRecorder()
	s.handler.ServeHTTP(rec, req)
	return rec
}

func TestScopes(t *testing.T) {
	srv := newTestServer(t, fakeHealth{})
	tests := []struct {
		name       string
		path       string
		authz      string
		wantStatus int
		wantToken  string
	}{
		{"no header", "/v1/probe/read", "", 401, ""},
		{"wrong scheme", "/v1/probe/read", "Basic " + readSecret, 401, ""},
		{"unknown token", "/v1/probe/read", "Bearer not-a-real-token-not-a-real-token", 401, ""},
		{"read ok", "/v1/probe/read", "Bearer " + readSecret, 200, "reader"},
		{"read token on ingest", "/v1/probe/ingest", "Bearer " + readSecret, 403, ""},
		{"read token on admin", "/v1/probe/admin", "Bearer " + readSecret, 403, ""},
		{"ingest ok", "/v1/probe/ingest", "Bearer " + ingestSecret, 200, "ingester"},
		{"ingest token on read", "/v1/probe/read", "Bearer " + ingestSecret, 403, ""},
		{"admin ok", "/v1/probe/admin", "Bearer " + adminSecret, 200, "boss"},
		{"admin does not imply read", "/v1/probe/read", "Bearer " + adminSecret, 403, ""},
		{"multi read", "/v1/probe/read", "Bearer " + multiSecret, 200, "multi"},
		{"multi ingest", "/v1/probe/ingest", "Bearer " + multiSecret, 200, "multi"},
		{"multi admin", "/v1/probe/admin", "Bearer " + multiSecret, 403, ""},
		{"lowercase scheme", "/v1/probe/read", "bearer " + readSecret, 200, "reader"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := srv.do(t, http.MethodGet, tt.path, tt.authz)
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", rec.Code, tt.wantStatus, rec.Body)
			}
			if tt.wantStatus == 401 && !strings.HasPrefix(rec.Header().Get("WWW-Authenticate"), "Bearer") {
				t.Errorf("401 without WWW-Authenticate: Bearer")
			}
			if tt.wantStatus >= 400 && !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/problem+json") {
				t.Errorf("error Content-Type = %q", rec.Header().Get("Content-Type"))
			}
			if tt.wantToken != "" {
				var body struct{ Token string }
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Token != tt.wantToken {
					t.Errorf("principal = %q (%v), want %q", body.Token, err, tt.wantToken)
				}
			}
		})
	}

	for _, secret := range []string{readSecret, ingestSecret, adminSecret, multiSecret} {
		if strings.Contains(srv.logs.String(), secret) {
			t.Fatalf("log output contains a token secret")
		}
	}
}

func TestHealthz(t *testing.T) {
	rec := newTestServer(t, fakeHealth{}).do(t, http.MethodGet, "/healthz", "")
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"status":"ok"}` {
		t.Fatalf("healthy: %d %s", rec.Code, rec.Body)
	}

	rec = newTestServer(t, fakeHealth{err: errors.New("disk on fire")}).do(t, http.MethodGet, "/healthz", "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unhealthy: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "disk on fire") {
		t.Fatalf("internal error leaked to client: %s", rec.Body)
	}
}

func TestAbout(t *testing.T) {
	rec := newTestServer(t, fakeHealth{}).do(t, http.MethodGet, "/v1/about", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"name": "healthbase", "version": "test", "license": "AGPL-3.0-or-later", "source_code": "https://example.com/healthbase"}
	for k, v := range want {
		if body[k] != v {
			t.Errorf("%s = %q, want %q", k, body[k], v)
		}
	}
	if len(body) != len(want) {
		t.Errorf("unexpected fields in %v", body)
	}
}

func TestOpenAPISpec(t *testing.T) {
	srv := newTestServer(t, fakeHealth{})

	rec := srv.do(t, http.MethodGet, "/openapi.json", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("openapi.json status %d", rec.Code)
	}
	var spec struct {
		OpenAPI    string                    `json:"openapi"`
		Paths      map[string]map[string]any `json:"paths"`
		Components struct {
			SecuritySchemes map[string]struct {
				Type, Scheme string
			} `json:"securitySchemes"`
		} `json:"components"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &spec); err != nil {
		t.Fatal(err)
	}
	if spec.OpenAPI != "3.1.0" {
		t.Errorf("openapi = %q, want 3.1.0", spec.OpenAPI)
	}
	for _, p := range []string{"/healthz", "/v1/about"} {
		if _, ok := spec.Paths[p]; !ok {
			t.Errorf("spec missing path %s", p)
		}
	}
	if s := spec.Components.SecuritySchemes["bearer"]; s.Type != "http" || s.Scheme != "bearer" {
		t.Errorf("bearer security scheme = %+v", s)
	}
	if strings.Contains(rec.Body.String(), `"$schema"`) {
		t.Errorf("spec still injects $schema into response bodies")
	}

	rec = srv.do(t, http.MethodGet, "/openapi.yaml", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "openapi: 3.1.0") {
		t.Fatalf("openapi.yaml: %d %.200s", rec.Code, rec.Body)
	}

	if rec := srv.do(t, http.MethodGet, "/docs", ""); rec.Code != http.StatusNotFound {
		t.Errorf("/docs status %d, want 404 (no CDN-backed docs page)", rec.Code)
	}
}

func TestRecovererReturns500(t *testing.T) {
	logs := &bytes.Buffer{}
	h := recoverer(slog.New(slog.NewJSONHandler(logs, nil)))(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusInternalServerError || !strings.Contains(logs.String(), "boom") {
		t.Fatalf("status %d, logs %s", rec.Code, logs)
	}
}
