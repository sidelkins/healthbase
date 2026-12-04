// SPDX-License-Identifier: AGPL-3.0-or-later

package opengym

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sidelkins/healthbase/internal/domain"
	"github.com/sidelkins/healthbase/internal/service"
)

func TestCatalogue(t *testing.T) {
	cat, err := loadCatalogue()
	if err != nil {
		t.Fatal(err)
	}
	if len(cat) < 5000 {
		t.Errorf("only %d exercises", len(cat))
	}
	unknown := map[string]bool{}
	for id, e := range cat {
		if e.Name == "" || len(e.Primary) == 0 {
			t.Errorf("%s: %+v", id, e)
		}
		for _, m := range append(slices.Clone(e.Primary), e.Secondary...) {
			if _, ok := muscleOf(m); !ok {
				unknown[m] = true
			}
		}
	}
	if len(unknown) > 0 {
		t.Errorf("muscle names missing from the vocabulary: %v", unknown)
	}
	bench := cat["0025"]
	want := []domain.MuscleRole{{Muscle: "chest", Role: domain.RolePrimary}, {Muscle: "triceps", Role: domain.RoleSecondary}, {Muscle: "shoulders", Role: domain.RoleSecondary}}
	if bench.Name != "Barbell Bench Press" || !slices.Equal(musclesOf(bench.Primary, bench.Secondary), want) {
		t.Errorf("0025 = %+v", bench)
	}
	if cat["2440"].Name != "Barbell Bench Press" {
		t.Errorf("the female variant 2440 = %+v", cat["2440"])
	}
}

func TestMusclesOf(t *testing.T) {
	got := musclesOf([]string{"Upper Back", "lats"}, []string{"rhomboids", "rear delts", "adductors", "hands", "biceps"})
	want := []domain.MuscleRole{{Muscle: "back", Role: domain.RolePrimary}, {Muscle: "shoulders", Role: domain.RoleSecondary}, {Muscle: "biceps", Role: domain.RoleSecondary}}
	if !slices.Equal(got, want) {
		t.Errorf("musclesOf = %+v", got)
	}
	if got := musclesOf([]string{"adductors", "cardiovascular system"}, []string{"glutes"}); got != nil {
		t.Errorf("untracked primaries should leave the exercise unmapped: %+v", got)
	}
	if got := musclesOfWeights(map[string]num{"chest": 1, "front-delts": 0.4, "biceps": 0}); len(got) != 2 || got[0].Muscle != "chest" || got[1].Role != domain.RoleSecondary {
		t.Errorf("musclesOfWeights = %+v", got)
	}
}

var w1Start = time.Date(2026, 12, 1, 18, 0, 0, 0, time.UTC)

// fixture is a profile document with one of each shape the converter reads.
var fixture = fmt.Sprintf(`{
  "unit": "kg",
  "customEx": [
    {"id": "c_1", "n": "Cable Thing One-Arm", "bp": "back", "tg": "lats", "sm": ["biceps"], "custom": true},
    {"id": "c_2", "n": "Mystery", "bp": "upper legs"},
    "not an object"
  ],
  "exMerged": {"9999": {"into": "0025", "_ts": 1}},
  "workouts": [
    {"id": "w1", "d": "2026-12-01", "start": %d, "end": null, "entries": [
      {"id": "0025", "target": {"sets": 3, "r": 5}, "sets": [
        {"w": 20, "r": 10, "done": true, "phase": "warmup"},
        {"w": 100, "r": 5, "done": true},
        {"w": "100", "r": "5", "done": true, "type": "dropset", "drops": [{"w": 80, "r": 4}, {"w": 60, "r": "3"}]},
        {"w": 100, "r": 5, "done": false},
        {"w": 100, "r": 8, "done": true, "type": "restpause", "clusters": [{"r": 3}, {"r": 3}]}
      ]},
      {"id": "0289", "target": {"dbLoad": "each", "r": 10}, "sets": [{"w": 30, "r": 10, "done": true}]},
      {"id": "c_1", "target": {"dbLoad": "each"}, "sets": [
        {"done": false, "w": 20, "r": 19, "sides": {"L": {"w": 20, "r": 10, "done": true}, "R": {"w": 20, "r": 9, "done": false}}}
      ]},
      {"id": "0463", "target": {"sec": 60}, "sets": [{"sec": 60, "w": 0, "done": true}]},
      {"id": "9999", "sets": [{"w": 100, "r": 3, "done": true, "warmup": true, "phase": "work"}]},
      {"id": "zzz", "n": "Snapshot Lift", "muscleSnapshot": {"mv": 2, "primaries": ["chest"]}, "sets": [{"w": 10, "r": 10, "done": true}]},
      {"id": "yyy", "sets": [{"w": 10, "r": 10, "done": true}, {"min": 20, "speed": 8, "done": true}]},
      {"id": "c_2", "sets": [{"w": 50, "r": 0, "done": true}, "junk"]}
    ]},
    {"d": "2026-12-02", "entries": [
      {"id": "0294", "target": {"dbLoad": {"mode": "each"}}, "sets": [{"w": 10, "r": 12, "done": true, "warmup": true}]}
    ]},
    {"id": "bad", "entries": "oops"},
    {"id": "w4", "entries": [{"id": "0025", "sets": [{"w": 1, "r": 1, "done": true}]}]}
  ]
}`, w1Start.UnixMilli())

func TestConvert(t *testing.T) {
	var st State
	if err := json.Unmarshal([]byte(fixture), &st); err != nil {
		t.Fatal(err)
	}
	conv, err := Convert(&st)
	if err != nil {
		t.Fatal(err)
	}
	if len(conv.Sessions) != 3 || conv.Unreadable != 1 || !slices.Equal(conv.KeepIDs, []string{"bad"}) || conv.UnknownExercises != 2 {
		t.Fatalf("converted %d sessions, unreadable %d %v, unknown %d", len(conv.Sessions), conv.Unreadable, conv.KeepIDs, conv.UnknownExercises)
	}
	w1 := conv.Sessions[0]
	got := map[string]service.SessionSet{}
	var ids []string
	for _, s := range w1.Sets {
		got[s.ExternalID] = s
		ids = append(ids, s.ExternalID)
		if !s.PerformedAt.Equal(w1Start) || s.Date.String() != "2026-12-01" {
			t.Errorf("%s at %v on %s", s.ExternalID, s.PerformedAt, s.Date)
		}
	}
	wantIDs := []string{"w1/0/0", "w1/0/1", "w1/0/2", "w1/0/2/drop1", "w1/0/2/drop2", "w1/0/4", "w1/1/0", "w1/2/0/L", "w1/4/0", "w1/5/0", "w1/6/0"}
	if !slices.Equal(ids, wantIDs) {
		t.Fatalf("set ids = %v", ids)
	}
	tests := []struct {
		id     string
		name   string
		reps   int64
		lb     float64
		warmup bool
	}{
		{"w1/0/0", "Barbell Bench Press", 10, 44.0925, true},
		{"w1/0/1", "Barbell Bench Press", 5, 220.4623, false},
		{"w1/0/2", "Barbell Bench Press", 5, 220.4623, false},       // numeric strings
		{"w1/0/2/drop1", "Barbell Bench Press", 4, 176.3698, false}, // each drop is a set
		{"w1/0/2/drop2", "Barbell Bench Press", 3, 132.2774, false},
		{"w1/0/4", "Barbell Bench Press", 8, 220.4623, false},   // rest-pause reps already include bursts
		{"w1/1/0", "Dumbbell Bench Press", 10, 132.2774, false}, // 30 kg each, two bells
		{"w1/2/0/L", "Cable Thing One-Arm", 10, 44.0925, false}, // one arm: one bell; R not done
		{"w1/4/0", "Barbell Bench Press", 3, 220.4623, false},   // merged id; phase beats legacy warmup
		{"w1/5/0", "Snapshot Lift", 10, 22.0462, false},         // from the entry's snapshot
		{"w1/6/0", "openGym exercise yyy", 10, 22.0462, false},  // unknown everywhere
	}
	for _, tt := range tests {
		s := got[tt.id]
		if s.Exercise.Name != tt.name || s.Reps != tt.reps || s.WeightLb != tt.lb || s.Warmup != tt.warmup {
			t.Errorf("%s = %+v %q, want %q %d x %v warmup %v", tt.id, s, s.Exercise.Name, tt.name, tt.reps, tt.lb, tt.warmup)
		}
	}
	if a := got["w1/4/0"].Exercise.Alias; a != "opengym:0025" {
		t.Errorf("merged alias = %q", a)
	}
	if m := got["w1/2/0/L"].Exercise.Muscles; len(m) != 2 || m[0] != (domain.MuscleRole{Muscle: "back", Role: domain.RolePrimary}) {
		t.Errorf("custom muscles = %+v", m)
	}
	if m := got["w1/5/0"].Exercise.Muscles; len(m) != 1 || m[0].Muscle != "chest" {
		t.Errorf("snapshot muscles = %+v", m)
	}
	if m := got["w1/6/0"].Exercise.Muscles; m != nil {
		t.Errorf("unknown exercise muscles = %+v", m)
	}

	w2 := conv.Sessions[1]
	if w2.ID != "2026-12-02#1" || len(w2.Sets) != 1 {
		t.Fatalf("w2 = %+v", w2)
	}
	if s := w2.Sets[0]; !s.PerformedAt.IsZero() || s.Date.String() != "2026-12-02" || s.WeightLb != 44.0925 || !s.Warmup {
		t.Errorf("w2 set = %+v", s)
	}
	if w4 := conv.Sessions[2]; w4.ID != "w4" || len(w4.Sets) != 0 {
		t.Errorf("a workout without a day has nothing to place: %+v", w4)
	}

	// A profile in lb stores weights as they are.
	st.Unit = "lb"
	conv, _ = Convert(&st)
	if s := conv.Sessions[0].Sets[1]; s.WeightLb != 100 {
		t.Errorf("lb profile: %+v", s)
	}
}

type fakeStore struct {
	cursor string
	syncs  []service.SessionSync
}

func (f *fakeStore) SyncStatus(context.Context, string) (service.SyncStatus, error) {
	return service.SyncStatus{Adapter: Name, Cursor: f.cursor}, nil
}

func (f *fakeStore) SetSyncCursor(_ context.Context, _ string, c string) error {
	f.cursor = c
	return nil
}

func (f *fakeStore) SyncSessions(_ context.Context, in service.SessionSync) (service.SyncResult, error) {
	f.syncs = append(f.syncs, in)
	return service.SyncResult{Sessions: len(in.Sessions)}, nil
}

const testToken = "ogt_0123456789abcdef"

type fakeOpenGym struct {
	rev        atomic.Int64
	dataReads  atomic.Int64
	status     atomic.Int64
	document   atomic.Value // string
	unexpected atomic.Int64
}

func newFakeOpenGym(t *testing.T) (*fakeOpenGym, *httptest.Server) {
	f := &fakeOpenGym{}
	f.rev.Store(7)
	f.document.Store(`{"state": ` + fixture + `, "rev": 7, "wid": "x"}`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testToken || r.Method != http.MethodGet {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if s := f.status.Load(); s != 0 {
			if s == http.StatusFound {
				w.Header().Set("Location", "http://elsewhere.invalid/steal")
			}
			w.WriteHeader(int(s))
			return
		}
		switch r.URL.Path {
		case "/gym/api/token/data/rev":
			_, _ = fmt.Fprintf(w, `{"rev": %d, "wid": "x"}`, f.rev.Load())
		case "/gym/api/token/data":
			f.dataReads.Add(1)
			_, _ = io.WriteString(w, f.document.Load().(string))
		default:
			f.unexpected.Add(1)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return f, srv
}

func TestAdapterSync(t *testing.T) {
	ctx := context.Background()
	og, srv := newFakeOpenGym(t)
	store := &fakeStore{}
	a := New(NewClient(srv.URL+"/gym/", testToken, nil), store, slog.New(slog.NewTextHandler(io.Discard, nil)))

	if err := a.Sync(ctx, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if len(store.syncs) != 1 || store.cursor != "v1:7" || og.dataReads.Load() != 1 {
		t.Fatalf("first sync: %d syncs, cursor %q, %d reads", len(store.syncs), store.cursor, og.dataReads.Load())
	}
	if s := store.syncs[0]; s.Source != Name || !s.Prune || len(s.Sessions) != 3 || !slices.Equal(s.Keep, []string{"bad"}) {
		t.Errorf("sync = %+v", s)
	}

	// Same revision: only /rev is read.
	if err := a.Sync(ctx, time.Time{}); err != nil || og.dataReads.Load() != 1 || len(store.syncs) != 1 {
		t.Errorf("unchanged revision: err %v, %d reads", err, og.dataReads.Load())
	}
	og.rev.Store(8)
	og.document.Store(`{"state": {"unit": "lb", "workouts": []}, "rev": 8}`)
	if err := a.Sync(ctx, time.Time{}); err != nil || store.cursor != "v1:8" || len(store.syncs[1].Sessions) != 0 {
		t.Errorf("moved revision: err %v, cursor %q", err, store.cursor)
	}

	// A profile that never synced has nothing to read.
	og.rev.Store(9)
	og.document.Store(`{"state": null, "rev": 9}`)
	if err := a.Sync(ctx, time.Time{}); err != nil || store.cursor != "v1:9" || len(store.syncs) != 2 {
		t.Errorf("null state: err %v, %d syncs", err, len(store.syncs))
	}
	// A token without Workouts sees no workouts key at all.
	og.rev.Store(10)
	og.document.Store(`{"state": {"unit": "kg", "bodyweight": []}, "rev": 10}`)
	if err := a.Sync(ctx, time.Time{}); err == nil || !strings.Contains(err.Error(), "Workouts") || store.cursor != "v1:9" {
		t.Errorf("no workouts key: err %v, cursor %q", err, store.cursor)
	}

	for status, want := range map[int]string{
		http.StatusUnauthorized:        "refused OPENGYM_TOKEN",
		http.StatusTooManyRequests:     "too many reads",
		http.StatusFound:               "redirects",
		http.StatusInternalServerError: "answered /api/token/data/rev with 500",
	} {
		og.status.Store(int64(status))
		err := a.Sync(ctx, time.Time{})
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), testToken) {
			t.Errorf("status %d: err = %v", status, err)
		}
	}
	if og.unexpected.Load() != 0 {
		t.Errorf("%d requests to undocumented paths", og.unexpected.Load())
	}
}
