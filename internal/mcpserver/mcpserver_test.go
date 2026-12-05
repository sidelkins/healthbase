// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/sidelkins/healthbase/internal/auth"
	"github.com/sidelkins/healthbase/internal/clock"
	"github.com/sidelkins/healthbase/internal/db"
	"github.com/sidelkins/healthbase/internal/service"
)

var (
	readSecret   = strings.Repeat("r", 32)
	ingestSecret = strings.Repeat("i", 32)
	adminSecret  = strings.Repeat("a", 32)
)

type env struct {
	url   string
	svc   *service.Service
	count func(t *testing.T, query string, args ...any) int
}

// newEnv serves /mcp over a fresh in-memory database, at Thursday
// 2026-12-03 18:00 in Chicago.
func newEnv(t *testing.T) env {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	sqlDB, err := db.Open(context.Background(), db.MemoryPath, logger)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	chicago, _ := time.LoadLocation("America/Chicago")
	svc := service.New(sqlDB, clock.NewFake(time.Date(2026, 12, 3, 18, 0, 0, 0, chicago)), logger)
	ctx := context.Background()
	if err := svc.EnsureDefaultSettings(ctx, chicago); err != nil {
		t.Fatal(err)
	}
	if err := svc.EnsureSeedExercises(ctx); err != nil {
		t.Fatal(err)
	}
	tokens, err := auth.ParseTokens("reader:read:" + readSecret + ";logger:ingest:" + ingestSecret + ";boss:read,admin:" + adminSecret)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(Handler(Deps{Service: svc, Tokens: tokens, Logger: logger, Version: "test"}))
	t.Cleanup(srv.Close)
	return env{url: srv.URL, svc: svc, count: func(t *testing.T, query string, args ...any) int {
		t.Helper()
		var n int
		if err := sqlDB.QueryRow(query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}}
}

type bearer struct{ secret string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.secret)
	return http.DefaultTransport.RoundTrip(r)
}

func connect(t *testing.T, e env, secret string) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test-agent", Version: "1"}, nil)
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: e.url, HTTPClient: &http.Client{Transport: bearer{secret}}, MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func toolNames(t *testing.T, cs *mcp.ClientSession) []string {
	t.Helper()
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		if tool.Description == "" || tool.InputSchema == nil {
			t.Errorf("%s: missing description or schema", tool.Name)
		}
	}
	slices.Sort(names)
	return names
}

// call calls a tool and decodes its structured result into T.
func call[T any](t *testing.T, cs *mcp.ClientSession, name string, args any) (T, *mcp.CallToolResult) {
	t.Helper()
	var out T
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if res.IsError {
		return out, res
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%s: decode %s: %v", name, raw, err)
	}
	return out, res
}

func errorText(res *mcp.CallToolResult) string {
	if res == nil || !res.IsError || len(res.Content) == 0 {
		return ""
	}
	if tc, ok := res.Content[0].(*mcp.TextContent); ok {
		return tc.Text
	}
	return ""
}

// TestSmoke lists the tools and calls get_status_today over Streamable HTTP.
func TestSmoke(t *testing.T) {
	e := newEnv(t)
	cs := connect(t, e, readSecret)
	want := []string{
		"get_goals", "get_lifting_week_delta", "get_status_today", "list_unmapped_exercises",
		"query_nutrition", "query_sets", "query_steps",
	}
	if got := toolNames(t, cs); !slices.Equal(got, want) {
		t.Errorf("read token sees %v", got)
	}
	st, res := call[service.StatusToday](t, cs, "get_status_today", map[string]any{})
	if res.IsError || st.Date != "2026-12-03" || st.Timezone != "America/Chicago" || st.Steps.Unit != "steps" {
		t.Fatalf("status = %+v (%s)", st, errorText(res))
	}
	if init := cs.InitializeResult(); init == nil || init.ServerInfo.Name != "healthbase" || !strings.Contains(init.Instructions, "get_status_today") {
		t.Errorf("initialize = %+v", init)
	}
}

func TestEveryToolCall(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	if _, err := e.svc.IngestSets(ctx, service.SetsIngest{Source: "x", Sets: []service.SetInput{
		{Exercise: "Squat", Reps: 5, Weight: 225, PerformedAt: "2026-12-01T18:00:00-06:00"},
		{Exercise: "Zercher Squat", Reps: 5, Weight: 135, PerformedAt: "2026-12-01T18:10:00-06:00"},
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.IngestSteps(ctx, service.StepsIngest{Source: "phone", Steps: 4321}); err != nil {
		t.Fatal(err)
	}
	admin := connect(t, e, adminSecret)
	if got := toolNames(t, admin); !slices.Contains(got, "set_goal") || !slices.Contains(got, "clear_goal") ||
		!slices.Contains(got, "map_exercise_muscles") || slices.Contains(got, "quick_add_nutrition") {
		t.Errorf("read+admin token sees %v", got)
	}

	wd, res := call[service.WeekDeltaView](t, admin, "get_lifting_week_delta", map[string]any{"week": "current"})
	if res.IsError || wd.Rows[0].Muscle != "all" || len(wd.UnmappedExercises) != 1 {
		t.Errorf("week delta = %+v (%s)", wd, errorText(res))
	}
	steps, res := call[service.StepsRange](t, admin, "query_steps", map[string]any{"from": "2026-12-01"})
	if res.IsError || len(steps.Days) != 7 {
		t.Errorf("steps = %+v (%s)", steps, errorText(res))
	}
	if _, res := call[service.NutritionRange](t, admin, "query_nutrition", map[string]any{"group": "entry"}); res.IsError {
		t.Errorf("nutrition: %s", errorText(res))
	}
	sets, res := call[service.SetsRange](t, admin, "query_sets", map[string]any{"exercise": "back squat"})
	if res.IsError || len(sets.Sets) != 1 {
		t.Errorf("sets = %+v (%s)", sets, errorText(res))
	}
	un, res := call[unmappedResult](t, admin, "list_unmapped_exercises", nil)
	if res.IsError || len(un.Exercises) != 1 {
		t.Fatalf("unmapped = %+v (%s)", un, errorText(res))
	}
	ex, res := call[service.ExerciseView](t, admin, "map_exercise_muscles", map[string]any{
		"exercise_id": un.Exercises[0].ID, "primary": []string{"quads"}, "secondary": []string{"glutes"},
	})
	if res.IsError || !ex.Mapped {
		t.Errorf("map = %+v (%s)", ex, errorText(res))
	}
	if _, res := call[service.ExerciseView](t, admin, "map_exercise_muscles", map[string]any{
		"exercise_id": un.Exercises[0].ID, "primary": []string{"delts"},
	}); !res.IsError {
		t.Error("an unknown muscle was accepted")
	}

	// set_goal goes through the same service function as PUT /v1/goals.
	g, res := call[service.GoalView](t, admin, "set_goal", map[string]any{"metric": "steps_daily", "kind": "min", "target": 9000})
	if res.IsError || g.Kind != "min" || *g.Target != 9000 {
		t.Fatalf("set_goal = %+v (%s)", g, errorText(res))
	}
	if n := e.count(t, "SELECT COUNT(*) FROM change_log WHERE actor = 'mcp:boss' AND entity = 'goal'"); n != 1 {
		t.Errorf("%d change log rows by mcp:boss", n)
	}
	goals, res := call[service.GoalsView](t, admin, "get_goals", map[string]any{"history": true})
	if res.IsError || len(goals.Current) != 1 || len(goals.History) != 1 {
		t.Errorf("goals = %+v (%s)", goals, errorText(res))
	}
	_, res = call[service.GoalView](t, admin, "set_goal", map[string]any{"metric": "steps_daily", "kind": "range", "target": 9000, "target_max": 100})
	if msg := errorText(res); !strings.Contains(msg, "target_max") {
		t.Errorf("range below min: %q", msg)
	}
	if _, res = call[service.GoalView](t, admin, "set_goal", map[string]any{"metric": "sleep", "kind": "min", "target": 8}); !res.IsError {
		t.Error("an unknown metric was accepted")
	}
	if _, res = call[service.GoalView](t, admin, "clear_goal", map[string]any{"metric": "steps_daily"}); res.IsError {
		t.Errorf("clear_goal: %s", errorText(res))
	}
	if _, res = call[service.GoalView](t, admin, "clear_goal", map[string]any{"metric": "calories_daily"}); !strings.Contains(errorText(res), "not found") {
		t.Errorf("clearing a missing goal: %q", errorText(res))
	}

	ingest := connect(t, e, ingestSecret)
	if got := toolNames(t, ingest); !slices.Equal(got, []string{"quick_add_nutrition"}) {
		t.Errorf("ingest token sees %v", got)
	}
	q, res := call[service.NutritionQuickAddResult](t, ingest, "quick_add_nutrition", map[string]any{"name": "Shake", "protein_g": 30, "meal": "snack"})
	if res.IsError || q.Day.ProteinG != 30 {
		t.Errorf("quick add = %+v (%s)", q, errorText(res))
	}
	if _, res = call[service.NutritionQuickAddResult](t, ingest, "quick_add_nutrition", map[string]any{"name": "Air"}); !res.IsError {
		t.Error("a food without values was accepted")
	}
	// Tools outside the token's scopes don't exist for it.
	if _, err := ingest.CallTool(ctx, &mcp.CallToolParams{Name: "get_status_today"}); err == nil || !strings.Contains(err.Error(), "unknown tool") {
		t.Errorf("an ingest-only token called a read tool: %v", err)
	}
}

func TestAuth(t *testing.T) {
	e := newEnv(t)
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`
	for _, authz := range []string{"", "Bearer wrong", "Basic " + readSecret} {
		req, _ := http.NewRequest(http.MethodPost, e.url, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if authz != "" {
			req.Header.Set("Authorization", authz)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized {
			t.Errorf("%q: status %d", authz, res.StatusCode)
		}
	}

	// Behind a reverse proxy on the same host: a loopback connection with the
	// public Host header.
	req, _ := http.NewRequest(http.MethodPost, e.url, strings.NewReader(body))
	req.Host = "healthbase.example.com"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+readSecret)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.Contains(string(raw), "get_status_today") {
		t.Errorf("proxied tools/list: %d %s", res.StatusCode, raw)
	}
}
