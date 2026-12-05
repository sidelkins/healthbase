// SPDX-License-Identifier: AGPL-3.0-or-later

package webui_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/sidelkins/healthbase/internal/auth"
	"github.com/sidelkins/healthbase/internal/clock"
	"github.com/sidelkins/healthbase/internal/db"
	"github.com/sidelkins/healthbase/internal/httpapi"
	"github.com/sidelkins/healthbase/internal/mcpserver"
	"github.com/sidelkins/healthbase/internal/service"
	"github.com/sidelkins/healthbase/internal/webui"
)

const (
	password    = "correct horse battery staple"
	adminSecret = "admin-secret-admin-secret-admin-secret"
	readSecret  = "read-secret-read-secret-read-secret-read"
)

type env struct {
	h     http.Handler
	svc   *service.Service
	db    *sql.DB
	clock *clock.Fake
}

func newEnv(t *testing.T, withPassword bool) *env {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	sqlDB, err := db.Open(context.Background(), db.MemoryPath, logger)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	chicago, _ := time.LoadLocation("America/Chicago")
	clk := clock.NewFake(time.Date(2026, 12, 3, 18, 0, 0, 0, chicago))
	svc := service.New(sqlDB, clk, logger)
	ctx := context.Background()
	if err := svc.EnsureDefaultSettings(ctx, chicago); err != nil {
		t.Fatal(err)
	}
	if err := svc.EnsureSeedExercises(ctx); err != nil {
		t.Fatal(err)
	}
	tokens, err := auth.ParseTokens("boss:read,admin:" + adminSecret + ";reader:read:" + readSecret)
	if err != nil {
		t.Fatal(err)
	}
	hash := ""
	if withPassword {
		b, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
		if err != nil {
			t.Fatal(err)
		}
		hash = string(b)
	}
	h := httpapi.New(httpapi.Deps{
		Logger: logger, Tokens: tokens, Service: svc, Health: svc, Version: "test", SourceURL: "https://example.com/src",
		MCP: mcpserver.Handler(mcpserver.Deps{Service: svc, Tokens: tokens, Logger: logger, Version: "test"}),
		UI: webui.Handler(webui.Deps{
			Service: svc, Tokens: tokens, PasswordHash: hash, SessionSecret: []byte(strings.Repeat("s", 32)),
			Clock: clk, Logger: logger, Version: "test", SourceURL: "https://example.com/src",
		}),
	})
	return &env{h: h, svc: svc, db: sqlDB, clock: clk}
}

// browser keeps cookies across requests, like a browser with JavaScript off.
type browser struct {
	t       *testing.T
	e       *env
	cookies map[string]string
	header  http.Header
}

func (e *env) browser(t *testing.T) *browser {
	return &browser{t: t, e: e, cookies: map[string]string{}, header: http.Header{}}
}

type response struct {
	*http.Response
	body string
}

func (b *browser) do(method, path string, form url.Values) response {
	b.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range b.header {
		req.Header[k] = v
	}
	for name, value := range b.cookies {
		req.AddCookie(&http.Cookie{Name: name, Value: value})
	}
	rec := httptest.NewRecorder()
	b.e.h.ServeHTTP(rec, req)
	res := rec.Result()
	for _, c := range res.Cookies() {
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c.Value
		}
	}
	return response{res, rec.Body.String()}
}

func (b *browser) get(path string) response { b.t.Helper(); return b.do(http.MethodGet, path, nil) }

var csrfRE = regexp.MustCompile(`name="csrf_token" value="([^"]+)"`)

// csrf returns the CSRF token from the page at path.
func (b *browser) csrf(path string) string {
	b.t.Helper()
	res := b.get(path)
	m := csrfRE.FindStringSubmatch(res.body)
	if m == nil {
		b.t.Fatalf("no csrf token on %s (%d)", path, res.StatusCode)
	}
	return m[1]
}

// post submits a form from page, with that page's CSRF token.
func (b *browser) post(page, action string, form url.Values) response {
	b.t.Helper()
	form.Set("csrf_token", b.csrf(page))
	return b.do(http.MethodPost, action, form)
}

func (b *browser) login() {
	b.t.Helper()
	res := b.post("/ui/login", "/ui/login", url.Values{"password": {password}})
	if res.StatusCode != http.StatusSeeOther {
		b.t.Fatalf("login: %d %s", res.StatusCode, res.body)
	}
}

func expect(t *testing.T, res response, status int, contains ...string) {
	t.Helper()
	if res.StatusCode != status {
		t.Fatalf("status %d, want %d; body:\n%s", res.StatusCode, status, res.body)
	}
	for _, s := range contains {
		if !strings.Contains(res.body, s) {
			t.Errorf("body lacks %q:\n%s", s, res.body)
		}
	}
}

func expectRedirect(t *testing.T, res response, to string) {
	t.Helper()
	if res.StatusCode != http.StatusSeeOther && res.StatusCode != http.StatusFound {
		t.Fatalf("status %d, want a redirect to %s; body:\n%s", res.StatusCode, to, res.body)
	}
	if got := res.Header.Get("Location"); got != to {
		t.Fatalf("redirect to %q, want %q", got, to)
	}
}

func TestLoginAndLogout(t *testing.T) {
	e := newEnv(t, true)
	b := e.browser(t)
	expectRedirect(t, b.get("/"), "/ui/")
	expectRedirect(t, b.get("/ui/"), "/ui/login")
	expectRedirect(t, b.get("/ui/goals"), "/ui/login?next=/ui/goals")

	expect(t, b.get("/ui/login"), http.StatusOK, "Admin password")
	res := e.browser(t).get("/ui/login")
	c := res.Cookies()[0]
	if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Secure || c.Path != "/ui" {
		t.Errorf("cookie = %+v", c)
	}

	res = b.post("/ui/login", "/ui/login", url.Values{"password": {"wrong"}})
	expect(t, res, http.StatusUnauthorized, "Wrong password")
	expectRedirect(t, b.get("/ui/"), "/ui/login")

	res = b.post("/ui/login?next=/ui/goals", "/ui/login", url.Values{"password": {password}, "next": {"/ui/goals"}})
	expectRedirect(t, res, "/ui/goals")
	expect(t, b.get("/ui/"), http.StatusOK, "Today", "This week", "Log out")

	// A copy of the cookie stops working after logout.
	stolen := b.cookies["healthbase_session"]
	expectRedirect(t, b.post("/ui/", "/ui/logout", url.Values{}), "/ui/login")
	expectRedirect(t, b.get("/ui/"), "/ui/login")
	b.cookies["healthbase_session"] = stolen
	expectRedirect(t, b.get("/ui/"), "/ui/login")

	// Behind an HTTPS proxy the cookie is Secure; next can't leave the UI.
	h := e.browser(t)
	h.header.Set("X-Forwarded-Proto", "https")
	if c := h.get("/ui/login").Cookies()[0]; !c.Secure {
		t.Error("cookie not Secure behind HTTPS")
	}
	expectRedirect(t, h.post("/ui/login", "/ui/login", url.Values{"password": {password}, "next": {"//evil.example/ui/"}}), "/ui/")

	// A forged cookie is ignored.
	f := e.browser(t)
	f.cookies["healthbase_session"] = "eyJzaWQiOiJ4IiwiYXV0aCI6dHJ1ZSwiZXhwIjo5OTk5OTk5OTk5fQ.AAAA"
	expectRedirect(t, f.get("/ui/"), "/ui/login")

	// Sessions expire.
	b.login()
	e.clock.Advance(8 * 24 * time.Hour)
	expectRedirect(t, b.get("/ui/"), "/ui/login")
}

func TestLoginRateLimit(t *testing.T) {
	e := newEnv(t, true)
	b := e.browser(t)
	for range 5 {
		expect(t, b.post("/ui/login", "/ui/login", url.Values{"password": {"guess"}}), http.StatusUnauthorized)
	}
	// Even the right password is refused now.
	res := b.post("/ui/login", "/ui/login", url.Values{"password": {password}})
	expect(t, res, http.StatusTooManyRequests, "Too many failed attempts")
	if res.Header.Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}

	// Other clients behind the same reverse proxy are not affected.
	other := e.browser(t)
	other.header.Set("X-Forwarded-For", "203.0.113.9")
	b.header.Set("X-Forwarded-For", "203.0.113.7")
	proxied := func(br *browser) response {
		form := url.Values{"password": {password}, "csrf_token": {br.csrf("/ui/login")}}
		req := httptest.NewRequest(http.MethodPost, "/ui/login", strings.NewReader(form.Encode()))
		req.RemoteAddr = "172.18.0.5:41000"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Forwarded-For", br.header.Get("X-Forwarded-For"))
		for n, v := range br.cookies {
			req.AddCookie(&http.Cookie{Name: n, Value: v})
		}
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		return response{rec.Result(), rec.Body.String()}
	}
	if res := proxied(other); res.StatusCode != http.StatusSeeOther {
		t.Errorf("another client was blocked: %d", res.StatusCode)
	}

	e.clock.Advance(16 * time.Minute)
	b.header.Del("X-Forwarded-For")
	b.login()
}

func TestCSRF(t *testing.T) {
	e := newEnv(t, true)
	b := e.browser(t)
	b.login()
	goal := func() url.Values {
		return url.Values{"metric": {"steps_daily"}, "kind": {"min"}, "target": {"9000"}, "effective_from": {"2026-12-03"}}
	}

	expect(t, b.do(http.MethodPost, "/ui/goals", goal()), http.StatusForbidden, "expired")
	f := goal()
	f.Set("csrf_token", "nope")
	expect(t, b.do(http.MethodPost, "/ui/goals", f), http.StatusForbidden)

	// Another session's token doesn't work.
	other := e.browser(t)
	other.login()
	f = goal()
	f.Set("csrf_token", other.csrf("/ui/goals"))
	expect(t, b.do(http.MethodPost, "/ui/goals", f), http.StatusForbidden)

	// A cross-site request is refused even with a valid token.
	f = goal()
	f.Set("csrf_token", b.csrf("/ui/goals"))
	b.header.Set("Sec-Fetch-Site", "cross-site")
	if res := b.do(http.MethodPost, "/ui/goals", f); res.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site post: %d", res.StatusCode)
	}
	b.header.Del("Sec-Fetch-Site")

	// The login form needs a token too.
	anon := e.browser(t)
	expect(t, anon.do(http.MethodPost, "/ui/login", url.Values{"password": {password}}), http.StatusForbidden)

	var n int
	if err := e.db.QueryRow("SELECT COUNT(*) FROM goals").Scan(&n); err != nil || n != 0 {
		t.Errorf("%d goals stored (%v)", n, err)
	}
	expectRedirect(t, b.post("/ui/goals", "/ui/goals", goal()), "/ui/goals?ok=goal")
}

func TestGoalFormValidation(t *testing.T) {
	e := newEnv(t, true)
	b := e.browser(t)
	b.login()
	tests := []struct {
		form url.Values
		want []string
	}{
		{url.Values{"metric": {"steps_daily"}, "kind": {"range"}, "target": {"9000"}, "target_max": {"100"}},
			[]string{"must be greater than or equal to target", `value="9000"`, `value="100"`}},
		{url.Values{"metric": {"steps_daily"}, "kind": {"min"}, "target": {"lots"}}, []string{"must be a number", `value="lots"`}},
		{url.Values{"metric": {"steps_daily"}, "kind": {"min"}, "target": {"-5"}}, []string{"must be a positive number"}},
		{url.Values{"metric": {"calories_daily"}, "kind": {"beat_previous"}}, []string{"only available for lifting_volume_weekly"}},
		{url.Values{"metric": {"steps_daily"}, "kind": {"min"}, "target": {"10000"}, "effective_from": {"someday"}},
			[]string{`id="effective_from"`, `aria-invalid="true"`}},
	}
	for _, tt := range tests {
		res := b.post("/ui/goals", "/ui/goals", tt.form)
		expect(t, res, http.StatusUnprocessableEntity, append(tt.want, "The goal was not saved")...)
	}
	var n int
	if err := e.db.QueryRow("SELECT COUNT(*) FROM goals").Scan(&n); err != nil || n != 0 {
		t.Errorf("%d goals stored (%v)", n, err)
	}
	// Fields the kind doesn't use are ignored, and thousands separators work.
	res := b.post("/ui/goals", "/ui/goals", url.Values{
		"metric": {"lifting_volume_weekly"}, "kind": {"beat_previous"}, "target": {"5"}, "target_max": {"9"}, "muscle": {"quads"},
	})
	expectRedirect(t, res, "/ui/goals?ok=goal")
	expectRedirect(t, b.post("/ui/goals", "/ui/goals", url.Values{
		"metric": {"steps_daily"}, "kind": {"min"}, "target": {"10,000"}, "muscle": {"quads"},
	}), "/ui/goals?ok=goal")
	expect(t, b.get("/ui/goals?ok=goal"), http.StatusOK, "Goal saved.", "at least 10,000 steps", "beat last week")
}

type goalRow struct {
	Metric, Kind, EffectiveFrom, CreatedAt string
	Target, TargetMax                      sql.NullFloat64
	Muscle                                 sql.NullString
}

type changeRow struct {
	ChangedAt, Actor, Entity, Key string
	Before, After                 sql.NullString
}

func (e *env) rows(t *testing.T) ([]goalRow, []changeRow) {
	t.Helper()
	return e.goalRows(t), e.changeRows(t)
}

func (e *env) goalRows(t *testing.T) []goalRow {
	t.Helper()
	rs, err := e.db.Query("SELECT metric, kind, target, target_max, muscle, effective_from, created_at FROM goals ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rs.Close() }()
	var out []goalRow
	for rs.Next() {
		var g goalRow
		if err := rs.Scan(&g.Metric, &g.Kind, &g.Target, &g.TargetMax, &g.Muscle, &g.EffectiveFrom, &g.CreatedAt); err != nil {
			t.Fatal(err)
		}
		out = append(out, g)
	}
	if err := rs.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func (e *env) changeRows(t *testing.T) []changeRow {
	t.Helper()
	rs, err := e.db.Query("SELECT changed_at, actor, entity, entity_key, before_json, after_json FROM change_log ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rs.Close() }()
	var out []changeRow
	for rs.Next() {
		var c changeRow
		if err := rs.Scan(&c.ChangedAt, &c.Actor, &c.Entity, &c.Key, &c.Before, &c.After); err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	if err := rs.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func (e *env) rest(t *testing.T, method, path, secret, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

func (e *env) mcp(t *testing.T, tool string, args map[string]any) map[string]any {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args}})
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(string(body)))
	req.Header.Set("Authorization", "Bearer "+adminSecret)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	var out struct {
		Result struct {
			IsError           bool           `json:"isError"`
			StructuredContent map[string]any `json:"structuredContent"`
			Content           []struct{ Text string }
		}
		Error *struct{ Message string }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Error != nil || out.Result.IsError {
		t.Fatalf("%s: %d %s", tool, rec.Code, rec.Body.String())
	}
	return out.Result.StructuredContent
}

// goalChanges are set through each front end in turn.
var goalChanges = []map[string]any{
	{"metric": "steps_daily", "kind": "range", "target": 8000.0, "target_max": 12000.0, "effective_from": "2026-12-10"},
	{"metric": "lifting_volume_weekly", "kind": "min", "target": 30000.0, "muscle": "quads"},
	{"metric": "steps_daily", "kind": "min", "target": 9000.0, "effective_from": "2026-12-10"}, // replaces the first
}

func TestGoalParityAcrossFrontEnds(t *testing.T) {
	frontEnds := map[string]func(t *testing.T, e *env, g map[string]any){
		"ui": func(t *testing.T, e *env, g map[string]any) {
			b := e.browser(t)
			b.login()
			form := url.Values{}
			for k, v := range g {
				form.Set(k, fmt.Sprint(v))
			}
			expectRedirect(t, b.post("/ui/goals", "/ui/goals", form), "/ui/goals?ok=goal")
		},
		"api:boss": func(t *testing.T, e *env, g map[string]any) {
			body, _ := json.Marshal(g)
			if code, res := e.rest(t, http.MethodPut, "/v1/goals", adminSecret, string(body)); code != http.StatusOK {
				t.Fatalf("PUT /v1/goals: %d %s", code, res)
			}
		},
		"mcp:boss": func(t *testing.T, e *env, g map[string]any) { e.mcp(t, "set_goal", g) },
	}
	var wantGoals []goalRow
	var wantChanges []changeRow
	for _, actor := range []string{"ui", "api:boss", "mcp:boss"} {
		e := newEnv(t, true)
		for _, g := range goalChanges {
			frontEnds[actor](t, e, g)
		}
		goals, changes := e.rows(t)
		if len(goals) != 2 || len(changes) != 3 {
			t.Fatalf("%s: %d goals, %d changes", actor, len(goals), len(changes))
		}
		for i := range changes {
			if changes[i].Actor != actor {
				t.Errorf("%s: change %d by %q", actor, i, changes[i].Actor)
			}
			changes[i].Actor = ""
		}
		if wantGoals == nil {
			wantGoals, wantChanges = goals, changes
			continue
		}
		if !slices.Equal(goals, wantGoals) {
			t.Errorf("%s goals differ from the UI's:\n%+v\n%+v", actor, goals, wantGoals)
		}
		if !slices.Equal(changes, wantChanges) {
			t.Errorf("%s change log differs from the UI's:\n%+v\n%+v", actor, changes, wantChanges)
		}
	}
}

func TestGoalVisibleEverywhere(t *testing.T) {
	e := newEnv(t, true)
	b := e.browser(t)
	b.login()

	// UI → API and MCP.
	expectRedirect(t, b.post("/ui/goals", "/ui/goals", url.Values{"metric": {"protein_g_daily"}, "kind": {"min"}, "target": {"160"}}), "/ui/goals?ok=goal")
	if code, body := e.rest(t, http.MethodGet, "/v1/goals", readSecret, ""); code != http.StatusOK || !strings.Contains(body, `"target":160`) {
		t.Errorf("REST doesn't see the UI goal: %d %s", code, body)
	}
	goals := e.mcp(t, "get_goals", map[string]any{})
	if raw, _ := json.Marshal(goals); !strings.Contains(string(raw), `"target":160`) {
		t.Errorf("MCP doesn't see the UI goal: %s", raw)
	}

	// API and MCP → UI, with who changed it.
	if code, body := e.rest(t, http.MethodPut, "/v1/goals", adminSecret, `{"metric":"calories_daily","kind":"max","target":2300}`); code != http.StatusOK {
		t.Fatalf("PUT: %d %s", code, body)
	}
	e.mcp(t, "set_goal", map[string]any{"metric": "steps_daily", "kind": "min", "target": 11000})
	expect(t, b.get("/ui/goals"), http.StatusOK, "at most 2,300 kcal", "at least 11,000 steps", "at least 160 g",
		"<td>api:boss</td>", "<td>mcp:boss</td>", "<td>ui</td>")
	expect(t, b.get("/ui/"), http.StatusOK, "at most 2,300", "at least 11,000")

	// Removing from the UI shows in the API.
	expectRedirect(t, b.post("/ui/goals", "/ui/goals/clear", url.Values{"metric": {"calories_daily"}}), "/ui/goals?ok=cleared")
	if _, body := e.rest(t, http.MethodGet, "/v1/goals", readSecret, ""); strings.Contains(body, "calories_daily") {
		t.Errorf("REST still has the removed goal: %s", body)
	}
	expect(t, b.post("/ui/goals", "/ui/goals/clear", url.Values{"metric": {"calories_daily"}}), http.StatusUnprocessableEntity, "no such goal")
}

func TestSettingsForm(t *testing.T) {
	e := newEnv(t, true)
	b := e.browser(t)
	b.login()
	expect(t, b.get("/ui/settings"), http.StatusOK, `<option selected>America/Chicago</option>`, `value="22"`)

	res := b.post("/ui/settings", "/ui/settings", url.Values{
		"timezone": {"Europe/Berlin"}, "week_start": {"sunday"}, "day_end_hour": {"23"},
		"secondary_muscle_credit": {"0.25"}, "steps_source_priority": {"apple_health, garmin"},
	})
	expectRedirect(t, res, "/ui/settings?ok=settings")
	s, err := e.svc.Settings(context.Background())
	if err != nil || s.Timezone != "Europe/Berlin" || s.WeekStart != "sunday" || s.DayEndHour != 23 ||
		s.SecondaryMuscleCredit != 0.25 || !slices.Equal(s.StepsSourcePriority, []string{"apple_health", "garmin"}) {
		t.Errorf("settings = %+v (%v)", s, err)
	}
	var n int
	_ = e.db.QueryRow("SELECT COUNT(*) FROM change_log WHERE actor = 'ui' AND entity = 'setting'").Scan(&n)
	if n != 5 {
		t.Errorf("%d setting changes by ui", n)
	}

	res = b.post("/ui/settings", "/ui/settings", url.Values{
		"timezone": {"Mars/Olympus"}, "week_start": {"monday"}, "day_end_hour": {"late"}, "secondary_muscle_credit": {"x"},
	})
	expect(t, res, http.StatusUnprocessableEntity, "must be a whole hour from 1 to 24", "must be a number", "The settings were not saved")
	res = b.post("/ui/settings", "/ui/settings", url.Values{
		"timezone": {"Mars/Olympus"}, "week_start": {"monday"}, "day_end_hour": {"22"}, "secondary_muscle_credit": {"0.5"},
	})
	expect(t, res, http.StatusUnprocessableEntity, "<option selected>Mars/Olympus</option>", `class="field-error"`)
}

func TestExerciseForms(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	if _, err := e.svc.IngestSets(ctx, service.SetsIngest{Source: "x", Sets: []service.SetInput{
		{Exercise: "Zercher Squat", Reps: 5, Weight: 135, PerformedAt: "2026-12-01T18:00:00-06:00"},
	}}); err != nil {
		t.Fatal(err)
	}
	un, _ := e.svc.UnmappedExercises(ctx)
	id := fmt.Sprint(un[0].ID)
	page := "/ui/exercises/" + id

	b := e.browser(t)
	b.login()
	expect(t, b.get("/ui/exercises"), http.StatusOK, "Without muscles", "Zercher Squat", `href="/ui/exercises/`+id+`"`)
	expect(t, b.get("/ui/exercises?q=bench"), http.StatusOK, "Bench Press")
	expect(t, b.get(page), http.StatusOK, `name="m_quads"`)

	expect(t, b.post(page, page+"/muscles", url.Values{"m_glutes": {"secondary"}}), http.StatusUnprocessableEntity,
		"give at least one primary muscle group", `value="secondary" aria-label="glutes secondary" checked`)
	expectRedirect(t, b.post(page, page+"/muscles", url.Values{"m_quads": {"primary"}, "m_glutes": {"secondary"}}), page+"?ok=muscles")
	ex, _ := e.svc.Exercise(ctx, un[0].ID)
	if !slices.Equal(ex.Primary, []string{"quads"}) || !slices.Equal(ex.Secondary, []string{"glutes"}) {
		t.Errorf("exercise = %+v", ex)
	}

	expectRedirect(t, b.post(page, page+"/aliases", url.Values{"alias": {"zercher"}}), page+"?ok=alias")
	expect(t, b.post(page, page+"/aliases", url.Values{"alias": {"bench press"}}), http.StatusUnprocessableEntity, "already names exercise")
	expect(t, b.get(page), http.StatusOK, "<li>zercher")
	expectRedirect(t, b.post(page, page+"/aliases/remove", url.Values{"alias": {"Zercher"}}), page+"?ok=unalias")
	if ex, _ := e.svc.Exercise(ctx, un[0].ID); len(ex.Aliases) != 0 {
		t.Errorf("aliases = %v", ex.Aliases)
	}
	var n int
	_ = e.db.QueryRow("SELECT COUNT(*) FROM change_log WHERE actor = 'ui' AND entity LIKE 'exercise_%'").Scan(&n)
	if n != 3 {
		t.Errorf("%d exercise changes by ui", n)
	}
	expect(t, b.get("/ui/exercises/99999"), http.StatusNotFound)
	expect(t, b.get("/ui/exercises/abc"), http.StatusNotFound)
}

func TestPages(t *testing.T) {
	e := newEnv(t, true)
	b := e.browser(t)
	b.login()
	for _, path := range []string{"/ui/", "/ui/goals", "/ui/goals?metric=lifting_volume_weekly&muscle=quads", "/ui/settings",
		"/ui/exercises", "/ui/exercises/1", "/ui/tokens"} {
		res := b.get(path)
		expect(t, res, http.StatusOK, "Healthbase test", `href="https://example.com/src"`)
		if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") {
			t.Errorf("%s: CSP %q", path, csp)
		}
		if strings.Contains(res.body, " style=") || strings.Contains(res.body, "<script>") {
			t.Errorf("%s has inline style or script", path)
		}
	}
	res := b.get("/ui/tokens")
	expect(t, res, http.StatusOK, "boss", "reader", "admin")
	if strings.Contains(res.body, adminSecret) || strings.Contains(res.body, readSecret) {
		t.Error("the tokens page shows a secret")
	}
	expect(t, b.get("/ui/nope"), http.StatusNotFound, "no such page")
	for _, f := range []string{"/ui/static/style.css", "/ui/static/htmx.min.js", "/ui/static/favicon.svg"} {
		if res := b.get(f); res.StatusCode != http.StatusOK || res.Header.Get("Cache-Control") != "public, max-age=3600" {
			t.Errorf("%s: %d %q", f, res.StatusCode, res.Header.Get("Cache-Control"))
		}
	}
	if res := b.get("/ui/static/"); res.StatusCode != http.StatusNotFound {
		t.Errorf("static directory listing: %d", res.StatusCode)
	}
}

func TestDisabledWithoutPassword(t *testing.T) {
	e := newEnv(t, false)
	b := e.browser(t)
	expect(t, b.get("/ui/"), http.StatusNotFound, "The web UI is disabled", "HEALTHBASE_ADMIN_PASSWORD_HASH")
	expect(t, b.get("/ui/login"), http.StatusNotFound, "The web UI is disabled")
	if res := b.get("/ui/static/style.css"); res.StatusCode != http.StatusOK {
		t.Errorf("static: %d", res.StatusCode)
	}
}
