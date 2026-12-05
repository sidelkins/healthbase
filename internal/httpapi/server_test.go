// SPDX-License-Identifier: AGPL-3.0-or-later

package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/sidelkins/healthbase/internal/auth"
	"github.com/sidelkins/healthbase/internal/clock"
	"github.com/sidelkins/healthbase/internal/db"
	"github.com/sidelkins/healthbase/internal/service"
)

const (
	readSecret   = "read-read-read-read-read-read-read-read"
	ingestSecret = "ingest-ingest-ingest-ingest-ingest-ingest"
	adminSecret  = "admin-admin-admin-admin-admin-admin-admin"
	multiSecret  = "multi-multi-multi-multi-multi-multi-multi"

	bearerRead   = "Bearer " + readSecret
	bearerIngest = "Bearer " + ingestSecret
	bearerAdmin  = "Bearer " + adminSecret
)

type fakeHealth struct{ err error }

func (f fakeHealth) Ping(context.Context) error { return f.err }

type testServer struct {
	handler http.Handler
	logs    *bytes.Buffer
	db      *sql.DB
	clock   *clock.Fake
	spec    *specValidator
}

// newTestServer builds the real handler on an in-memory database, plus one
// probe operation per scope. Every response it serves is validated against
// the generated OpenAPI document.
func newTestServer(t *testing.T, health HealthChecker) *testServer {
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
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	sqlDB, err := db.Open(context.Background(), db.MemoryPath, logger)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	chicago, _ := time.LoadLocation("America/Chicago")
	clk := clock.NewFake(time.Date(2026, 12, 3, 18, 0, 0, 0, chicago))
	svc := service.New(sqlDB, clk, logger)
	if err := svc.EnsureDefaultSettings(context.Background(), chicago); err != nil {
		t.Fatal(err)
	}
	if err := svc.EnsureSeedExercises(context.Background()); err != nil {
		t.Fatal(err)
	}

	d := Deps{
		Logger:    logger,
		Tokens:    tokens,
		Service:   svc,
		Health:    health,
		Version:   "test",
		SourceURL: "https://example.com/healthbase",
	}
	r := newRouter(d)
	api := newAPI(r, d)
	registerAll(api, d)

	type probeOut struct {
		Body struct {
			Token string `json:"token"`
		}
	}
	for _, s := range auth.AllScopes {
		huma.Register(api, protect(s, huma.Operation{
			OperationID: "probe-" + string(s),
			Method:      http.MethodGet,
			Path:        "/v1/probe/" + string(s),
		}), func(ctx context.Context, _ *struct{}) (*probeOut, error) {
			p, ok := auth.PrincipalFrom(ctx)
			if !ok {
				return nil, errors.New("no principal in context")
			}
			out := &probeOut{}
			out.Body.Token = p.Name
			return out, nil
		})
	}
	srv := &testServer{handler: r, logs: logs, db: sqlDB, clock: clk}
	srv.spec = newSpecValidator(t, r)
	return srv
}

// do sends a request and validates the response against the OpenAPI spec.
func (s *testServer) do(t *testing.T, method, target, authz string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		reader = strings.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, target, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if authz != "" {
		req.Header.Set("Authorization", authz)
	}
	rec := httptest.NewRecorder()
	s.handler.ServeHTTP(rec, req)
	s.spec.validate(t, method, req.URL.Path, rec)
	return rec
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %s: %v", rec.Body, err)
	}
	return v
}

// specValidator checks responses against the served OpenAPI 3.1 document.
type specValidator struct {
	doc      map[string]any
	compiler *jsonschema.Compiler
}

const specURL = "https://healthbase.test/openapi.json"

func newSpecValidator(t *testing.T, h http.Handler) *specValidator {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/openapi.json", nil))
	doc, err := jsonschema.UnmarshalJSON(rec.Body)
	if err != nil {
		t.Fatalf("parse spec: %v", err)
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.AssertFormat()
	if err := c.AddResource(specURL, doc); err != nil {
		t.Fatal(err)
	}
	return &specValidator{doc: doc.(map[string]any), compiler: c}
}

func (v *specValidator) validate(t *testing.T, method, path string, rec *httptest.ResponseRecorder) {
	t.Helper()
	switch path {
	case "/openapi.json", "/openapi.yaml", "/openapi-3.0.json", "/openapi-3.0.yaml", "/docs":
		return
	}
	paths, _ := v.doc["paths"].(map[string]any)
	template := specPath(paths, path)
	pathItem, ok := paths[template].(map[string]any)
	if !ok {
		if rec.Code == http.StatusNotFound || rec.Code == http.StatusMethodNotAllowed {
			return
		}
		t.Fatalf("%s %s is not in the OpenAPI spec", method, path)
	}
	m := strings.ToLower(method)
	op, ok := pathItem[m].(map[string]any)
	if !ok {
		t.Fatalf("%s %s is not in the OpenAPI spec", method, path)
	}
	responses := op["responses"].(map[string]any)
	key := strconv.Itoa(rec.Code)
	if _, ok := responses[key]; !ok {
		key = "default"
	}
	resp, ok := responses[key].(map[string]any)
	if !ok {
		t.Fatalf("%s %s: status %d is not documented", method, path, rec.Code)
	}
	if rec.Code == http.StatusNoContent {
		if rec.Body.Len() > 0 {
			t.Fatalf("%s %s: 204 with a body: %s", method, path, rec.Body)
		}
		return
	}
	ct, _, _ := mime.ParseMediaType(rec.Header().Get("Content-Type"))
	content, _ := resp["content"].(map[string]any)
	if _, ok := content[ct]; !ok {
		t.Fatalf("%s %s: status %d content type %q is not documented", method, path, rec.Code, ct)
	}
	esc := strings.NewReplacer("~", "~0", "/", "~1").Replace
	ref := specURL + "#/paths/" + esc(template) + "/" + m + "/responses/" + key + "/content/" + esc(ct) + "/schema"
	schema, err := v.compiler.Compile(ref)
	if err != nil {
		t.Fatalf("compile %s: %v", ref, err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("%s %s: response is not JSON: %v", method, path, err)
	}
	if err := schema.Validate(inst); err != nil {
		t.Fatalf("%s %s: %d response does not match the spec: %v\nbody: %s", method, path, rec.Code, err, rec.Body)
	}
}

// specPath returns the spec's path template matching path, such as
// /v1/nutrition/{id} for /v1/nutrition/7, or path itself.
func specPath(paths map[string]any, path string) string {
	if _, ok := paths[path]; ok {
		return path
	}
	segs := strings.Split(path, "/")
	for tmpl := range paths {
		tsegs := strings.Split(tmpl, "/")
		if len(tsegs) != len(segs) {
			continue
		}
		match := true
		for i, ts := range tsegs {
			if ts != segs[i] && !strings.HasPrefix(ts, "{") {
				match = false
				break
			}
		}
		if match {
			return tmpl
		}
	}
	return path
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
		{"read ok", "/v1/probe/read", bearerRead, 200, "reader"},
		{"read token on ingest", "/v1/probe/ingest", bearerRead, 403, ""},
		{"read token on admin", "/v1/probe/admin", bearerRead, 403, ""},
		{"ingest ok", "/v1/probe/ingest", bearerIngest, 200, "ingester"},
		{"ingest token on read", "/v1/probe/read", bearerIngest, 403, ""},
		{"admin ok", "/v1/probe/admin", bearerAdmin, 200, "boss"},
		{"admin does not imply read", "/v1/probe/read", bearerAdmin, 403, ""},
		{"multi read", "/v1/probe/read", "Bearer " + multiSecret, 200, "multi"},
		{"multi ingest", "/v1/probe/ingest", "Bearer " + multiSecret, 200, "multi"},
		{"multi admin", "/v1/probe/admin", "Bearer " + multiSecret, 403, ""},
		{"lowercase scheme", "/v1/probe/read", "bearer " + readSecret, 200, "reader"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := srv.do(t, http.MethodGet, tt.path, tt.authz, nil)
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
				if body := decode[struct{ Token string }](t, rec); body.Token != tt.wantToken {
					t.Errorf("principal = %q, want %q", body.Token, tt.wantToken)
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

func TestEndpointScopes(t *testing.T) {
	srv := newTestServer(t, fakeHealth{})
	steps := map[string]any{"steps": 100, "source": "x"}
	goal := map[string]any{"metric": "steps_daily", "kind": "min", "target": 10000}
	settings := map[string]any{"day_end_hour": 21}
	nutrition := map[string]any{"source": "x", "entries": []any{map[string]any{"calories": 100}}}
	quick := map[string]any{"protein_g": 20}
	sets := map[string]any{"source": "x", "sets": []any{map[string]any{"exercise": "squat", "reps": 5, "weight": 225}}}
	muscles := map[string]any{"primary": []string{"chest"}}
	alias := map[string]any{"alias": "flat bench"}
	tests := []struct {
		method, path string
		body         any
		allowed      string
		forbidden    []string
	}{
		{http.MethodPost, "/v1/ingest/steps", steps, bearerIngest, []string{bearerRead, bearerAdmin}},
		{http.MethodGet, "/v1/status/today", nil, bearerRead, []string{bearerIngest, bearerAdmin}},
		{http.MethodGet, "/v1/steps", nil, bearerRead, []string{bearerIngest, bearerAdmin}},
		{http.MethodGet, "/v1/goals", nil, bearerRead, []string{bearerIngest, bearerAdmin}},
		{http.MethodPut, "/v1/goals", goal, bearerAdmin, []string{bearerRead, bearerIngest}},
		{http.MethodDelete, "/v1/goals?metric=steps_daily", nil, bearerAdmin, []string{bearerRead, bearerIngest}},
		{http.MethodGet, "/v1/settings", nil, bearerAdmin, []string{bearerRead, bearerIngest}},
		{http.MethodPut, "/v1/settings", settings, bearerAdmin, []string{bearerRead, bearerIngest}},
		{http.MethodPost, "/v1/ingest/nutrition", nutrition, bearerIngest, []string{bearerRead, bearerAdmin}},
		{http.MethodPost, "/v1/nutrition/quick", quick, bearerIngest, []string{bearerRead, bearerAdmin}},
		{http.MethodGet, "/v1/nutrition", nil, bearerRead, []string{bearerIngest, bearerAdmin}},
		{http.MethodPost, "/v1/ingest/sets", sets, bearerIngest, []string{bearerRead, bearerAdmin}},
		{http.MethodGet, "/v1/lifting/week-delta", nil, bearerRead, []string{bearerIngest, bearerAdmin}},
		{http.MethodGet, "/v1/sets", nil, bearerRead, []string{bearerIngest, bearerAdmin}},
		{http.MethodGet, "/v1/exercises", nil, bearerRead, []string{bearerIngest, bearerAdmin}},
		{http.MethodGet, "/v1/exercises/unmapped", nil, bearerRead, []string{bearerIngest, bearerAdmin}},
		{http.MethodPut, "/v1/exercises/1/muscles", muscles, bearerAdmin, []string{bearerRead, bearerIngest}},
		{http.MethodPost, "/v1/exercises/1/aliases", alias, bearerAdmin, []string{bearerRead, bearerIngest}},
		{http.MethodDelete, "/v1/exercises/1/aliases?alias=flat%20bench", nil, bearerAdmin, []string{bearerRead, bearerIngest}},
		{http.MethodGet, "/v1/exercises/1", nil, bearerRead, []string{bearerIngest, bearerAdmin}},
		{http.MethodGet, "/v1/changes", nil, bearerRead, []string{bearerIngest, bearerAdmin}},
		{http.MethodGet, "/v1/sync", nil, bearerRead, []string{bearerIngest, bearerAdmin}},
	}
	for _, tt := range tests {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			if rec := srv.do(t, tt.method, tt.path, "", tt.body); rec.Code != http.StatusUnauthorized {
				t.Errorf("no token: %d", rec.Code)
			}
			for _, tok := range tt.forbidden {
				if rec := srv.do(t, tt.method, tt.path, tok, tt.body); rec.Code != http.StatusForbidden {
					t.Errorf("wrong scope: %d %s", rec.Code, rec.Body)
				}
			}
			if rec := srv.do(t, tt.method, tt.path, tt.allowed, tt.body); rec.Code != http.StatusOK {
				t.Errorf("right scope: %d %s", rec.Code, rec.Body)
			}
		})
	}
}

func TestStepsGoalAndStatus(t *testing.T) {
	srv := newTestServer(t, fakeHealth{})

	rec := srv.do(t, http.MethodPut, "/v1/goals", bearerAdmin, map[string]any{"metric": "steps_daily", "kind": "min", "target": 10000})
	if rec.Code != http.StatusOK {
		t.Fatalf("set goal: %d %s", rec.Code, rec.Body)
	}
	for range 2 { // idempotent
		rec = srv.do(t, http.MethodPost, "/v1/ingest/steps", bearerIngest, `{"date":"2026-12-03","steps":8000,"mode":"total","source":"apple_health"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("ingest: %d %s", rec.Code, rec.Body)
		}
	}
	res := decode[service.StepsIngestResult](t, rec)
	if res.DaySteps != 8000 || res.SourceSteps != 8000 {
		t.Fatalf("ingest result %+v", res)
	}

	rec = srv.do(t, http.MethodGet, "/v1/status/today", bearerRead, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status: %d %s", rec.Code, rec.Body)
	}
	st := decode[map[string]any](t, rec)
	steps := st["steps"].(map[string]any)
	if st["date"] != "2026-12-03" || st["time_left_hours"] != 4.0 || st["steps_per_hour_needed"] != 500.0 ||
		steps["current"] != 8000.0 || steps["remaining"] != 2000.0 || steps["met"] != false || steps["headroom"] != nil {
		t.Fatalf("status = %s", rec.Body)
	}

	rec = srv.do(t, http.MethodGet, "/v1/steps?from=2026-12-01&to=2026-12-03", bearerRead, nil)
	if r := decode[service.StepsRange](t, rec); rec.Code != 200 || len(r.Days) != 3 || r.Total != 8000 {
		t.Fatalf("steps range: %d %s", rec.Code, rec.Body)
	}

	rec = srv.do(t, http.MethodGet, "/v1/goals?history=true", bearerRead, nil)
	if g := decode[service.GoalsView](t, rec); len(g.Current) != 1 || len(g.History) != 1 {
		t.Fatalf("goals: %s", rec.Body)
	}

	var actor string
	if err := srv.db.QueryRow(`SELECT actor FROM change_log`).Scan(&actor); err != nil || actor != "api:boss" {
		t.Fatalf("change log actor = %q, %v", actor, err)
	}
}

func TestClearGoalNotFound(t *testing.T) {
	srv := newTestServer(t, fakeHealth{})
	rec := srv.do(t, http.MethodDelete, "/v1/goals?metric=calories_daily", bearerAdmin, nil)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "no calories_daily goal is in force on 2026-12-03") {
		t.Fatalf("clear missing goal: %d %s", rec.Code, rec.Body)
	}
}

// TestStepsAsShortcutsSendsThem covers the body an iOS Shortcuts "Get
// Contents of URL" action produces: numbers may arrive with a decimal part.
func TestStepsAsShortcutsSendsThem(t *testing.T) {
	srv := newTestServer(t, fakeHealth{})
	rec := srv.do(t, http.MethodPost, "/v1/ingest/steps", bearerIngest, `{"date":"2026-12-03","steps":7350.0,"source":"apple_health","mode":"total"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if res := decode[service.StepsIngestResult](t, rec); res.SourceSteps != 7350 || res.Date != "2026-12-03" {
		t.Fatalf("result %+v", res)
	}
}

func TestValidationErrors(t *testing.T) {
	srv := newTestServer(t, fakeHealth{})
	tests := []struct {
		name         string
		method, path string
		authz        string
		body         any
		wantLocation string
	}{
		// Caught by the schema before the handler runs.
		{"schema minimum", http.MethodPost, "/v1/ingest/steps", bearerIngest, `{"steps":-5,"source":"x"}`, "body.steps"},
		{"unknown field", http.MethodPost, "/v1/ingest/steps", bearerIngest, `{"step":5,"source":"x"}`, "body"},
		{"bad query date", http.MethodGet, "/v1/steps?from=yesterday", bearerRead, nil, "query.from"},
		// Caught by the service.
		{"bad source", http.MethodPost, "/v1/ingest/steps", bearerIngest, `{"steps":5,"source":"apple health"}`, "body.source"},
		{"range inverted", http.MethodPut, "/v1/goals", bearerAdmin, `{"metric":"protein_g_daily","kind":"range","target":180,"target_max":140}`, "body.target_max"},
		{"beat_previous on steps", http.MethodPut, "/v1/goals", bearerAdmin, `{"metric":"steps_daily","kind":"beat_previous"}`, "body.kind"},
		{"bad timezone", http.MethodPut, "/v1/settings", bearerAdmin, `{"timezone":"Mars/Base"}`, "body.timezone"},
		{"set kind none", http.MethodPut, "/v1/goals", bearerAdmin, `{"metric":"steps_daily","kind":"none"}`, "body.kind"},
		{"clear without metric", http.MethodDelete, "/v1/goals", bearerAdmin, nil, "query.metric"},
		{"clear muscle on steps", http.MethodDelete, "/v1/goals?metric=steps_daily&muscle=quads", bearerAdmin, nil, "query.muscle"},
		{"to before from", http.MethodGet, "/v1/steps?from=2026-12-03&to=2026-12-01", bearerRead, nil, "query.to"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := srv.do(t, tt.method, tt.path, tt.authz, tt.body)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status %d: %s", rec.Code, rec.Body)
			}
			var problem struct {
				Errors []struct{ Location, Message string }
			}
			_ = json.Unmarshal(rec.Body.Bytes(), &problem)
			for _, e := range problem.Errors {
				if strings.HasPrefix(e.Location, tt.wantLocation) {
					return
				}
			}
			t.Fatalf("no error at %s: %s", tt.wantLocation, rec.Body)
		})
	}
}

func TestIngestLog(t *testing.T) {
	srv := newTestServer(t, fakeHealth{})
	type row struct {
		Source, Endpoint, ContentType, Payload, Result string
	}
	rows := func() []row {
		t.Helper()
		r, err := srv.db.Query(`SELECT source, endpoint, content_type, payload, result FROM ingest_log ORDER BY id`)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = r.Close() }()
		var out []row
		for r.Next() {
			var x row
			if err := r.Scan(&x.Source, &x.Endpoint, &x.ContentType, &x.Payload, &x.Result); err != nil {
				t.Fatal(err)
			}
			out = append(out, x)
		}
		return out
	}

	valid := `{"steps":1234,"source":"Apple_Health"}`
	unknownFormat := `{"data":{"metrics":[{"name":"step_count","units":"count","data":[{"qty":1234}]}]}}`
	srv.do(t, http.MethodPost, "/v1/ingest/steps", bearerIngest, valid)
	srv.do(t, http.MethodPost, "/v1/ingest/steps", bearerIngest, unknownFormat)
	srv.do(t, http.MethodPost, "/v1/ingest/steps", "", valid)         // unauthenticated: not logged
	srv.do(t, http.MethodPost, "/v1/ingest/steps", bearerRead, valid) // wrong scope: not logged
	srv.do(t, http.MethodGet, "/v1/status/today", bearerRead, nil)    // not an ingest path
	srv.do(t, http.MethodPut, "/v1/goals", bearerAdmin, `{"metric":"steps_daily","kind":"min","target":1}`)

	got := rows()
	if len(got) != 2 {
		t.Fatalf("logged %d rows, want 2: %+v", len(got), got)
	}
	if got[0].Payload != valid || got[0].Source != "apple_health" || !strings.HasPrefix(got[0].Result, `200 {"date":"2026-12-03"`) ||
		got[0].Endpoint != "/v1/ingest/steps" || got[0].ContentType != "application/json" {
		t.Errorf("valid request logged as %+v", got[0])
	}
	if got[1].Payload != unknownFormat || got[1].Source != "unknown" || !strings.HasPrefix(got[1].Result, "422 ") {
		t.Errorf("rejected request logged as %+v", got[1])
	}
}

func TestSniffSource(t *testing.T) {
	tests := []struct{ path, payload, want string }{
		{"/v1/ingest/steps", `{"source":" Garmin "}`, "garmin"},
		{"/v1/ingest/steps", `[{"source":"x"}]`, "unknown"},
		{"/v1/ingest/steps", `not json`, "unknown"},
		{"/v1/import/opennutritracker", `PK\x03\x04`, "opennutritracker"},
	}
	for _, tt := range tests {
		if got := sniffSource(tt.path, []byte(tt.payload)); got != tt.want {
			t.Errorf("sniffSource(%s, %s) = %q, want %q", tt.path, tt.payload, got, tt.want)
		}
	}
}

func TestCapBuffer(t *testing.T) {
	c := &capBuffer{max: 5}
	for _, s := range []string{"abc", "defg", "hij"} {
		if n, err := c.Write([]byte(s)); n != len(s) || err != nil {
			t.Fatalf("Write(%q) = %d, %v", s, n, err)
		}
	}
	if c.buf.String() != "abcde" {
		t.Fatalf("kept %q", c.buf.String())
	}
}

func TestHealthz(t *testing.T) {
	rec := newTestServer(t, fakeHealth{}).do(t, http.MethodGet, "/healthz", "", nil)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"status":"ok"}` {
		t.Fatalf("healthy: %d %s", rec.Code, rec.Body)
	}

	rec = newTestServer(t, fakeHealth{err: errors.New("disk on fire")}).do(t, http.MethodGet, "/healthz", "", nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unhealthy: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "disk on fire") {
		t.Fatalf("internal error leaked to client: %s", rec.Body)
	}
}

func TestAbout(t *testing.T) {
	rec := newTestServer(t, fakeHealth{}).do(t, http.MethodGet, "/v1/about", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	body := decode[map[string]string](t, rec)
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

	rec := srv.do(t, http.MethodGet, "/openapi.json", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("openapi.json status %d", rec.Code)
	}
	var spec struct {
		OpenAPI    string                               `json:"openapi"`
		Paths      map[string]map[string]map[string]any `json:"paths"`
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
	for path, method := range map[string]string{
		"/healthz": "get", "/v1/about": "get", "/v1/ingest/steps": "post", "/v1/steps": "get",
		"/v1/status/today": "get", "/v1/goals": "delete", "/v1/settings": "put",
		"/v1/ingest/sets": "post", "/v1/lifting/week-delta": "get", "/v1/exercises/{id}/muscles": "put",
		"/v1/exercises/{id}/aliases": "post", "/v1/exercises/unmapped": "get", "/v1/sets": "get",
	} {
		op, ok := spec.Paths[path][method]
		if !ok {
			t.Errorf("spec missing %s %s", method, path)
			continue
		}
		if path == "/healthz" || path == "/v1/about" {
			continue
		}
		if op["security"] == nil {
			t.Errorf("%s %s has no security requirement", method, path)
		}
		responses, _ := op["responses"].(map[string]any)
		for _, code := range []string{"401", "403"} {
			if _, ok := responses[code]; !ok {
				t.Errorf("%s %s does not document %s", method, path, code)
			}
		}
	}
	if s := spec.Components.SecuritySchemes["bearer"]; s.Type != "http" || s.Scheme != "bearer" {
		t.Errorf("bearer security scheme = %+v", s)
	}
	if strings.Contains(rec.Body.String(), `"$schema"`) {
		t.Errorf("spec still injects $schema into response bodies")
	}

	rec = srv.do(t, http.MethodGet, "/openapi.yaml", "", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "openapi: 3.1.0") {
		t.Fatalf("openapi.yaml: %d %.200s", rec.Code, rec.Body)
	}

	if rec := srv.do(t, http.MethodGet, "/docs", "", nil); rec.Code != http.StatusNotFound {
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
