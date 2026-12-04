// SPDX-License-Identifier: AGPL-3.0-or-later

package service

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sidelkins/healthbase/internal/domain"
	"github.com/sidelkins/healthbase/seed"
)

// liftFixture is a fixture with the seed exercises loaded, at Thursday
// 2026-12-03 12:00 in Chicago (weeks start Monday 2026-11-30).
func liftFixture(t *testing.T) fixture {
	t.Helper()
	f := newFixture(t, local(2026, 12, 3, 12, 0))
	if err := f.svc.EnsureSeedExercises(context.Background()); err != nil {
		t.Fatal(err)
	}
	return f
}

func exerciseNamed(t *testing.T, f fixture, name string) ExerciseView {
	t.Helper()
	all, err := f.svc.ListExercises(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range all {
		if e.Name == name {
			return e
		}
	}
	t.Fatalf("no exercise %q", name)
	return ExerciseView{}
}

func ingest(t *testing.T, f fixture, in SetsIngest) SetsIngestResult {
	t.Helper()
	res, err := f.svc.IngestSets(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestEnsureSeedExercises(t *testing.T) {
	ctx := context.Background()
	f := liftFixture(t)
	exs, _ := seed.Exercises()
	if n := count(t, f.db, "SELECT COUNT(*) FROM exercises"); n != len(exs) {
		t.Fatalf("%d exercises, want %d", n, len(exs))
	}
	bench := exerciseNamed(t, f, "Barbell Bench Press")
	if !slices.Equal(bench.Primary, []string{"chest"}) || !slices.Contains(bench.Secondary, "triceps") || !slices.Contains(bench.Aliases, "bench press") {
		t.Errorf("bench = %+v", bench)
	}

	// A mapping made through the API survives a restart; muscles cleared
	// from a seeded exercise (by hand in the database) come back.
	if _, err := f.svc.SetExerciseMuscles(ctx, "test", bench.ID, ExerciseMusclesInput{Primary: []string{"chest"}}); err != nil {
		t.Fatal(err)
	}
	squat := exerciseNamed(t, f, "Barbell Full Squat")
	if _, err := f.db.Exec("DELETE FROM exercise_muscles WHERE exercise_id = ?", squat.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.EnsureSeedExercises(ctx); err != nil {
		t.Fatal(err)
	}
	if n := count(t, f.db, "SELECT COUNT(*) FROM exercises"); n != len(exs) {
		t.Errorf("second run: %d exercises", n)
	}
	if got := exerciseNamed(t, f, "Barbell Bench Press"); len(got.Secondary) != 0 {
		t.Errorf("seed overwrote the API mapping: %+v", got)
	}
	if got := exerciseNamed(t, f, "Barbell Full Squat"); !got.Mapped {
		t.Errorf("seed didn't restore muscles: %+v", got)
	}
}

func TestIngestSetsUnmappedFlow(t *testing.T) {
	ctx := context.Background()
	f := liftFixture(t)
	res := ingest(t, f, SetsIngest{Source: "strong", Sets: []SetInput{
		{Exercise: "BENCH  press", Reps: 5, Weight: 185, PerformedAt: "2026-12-01T18:00:00-06:00"},
		{Exercise: "Zercher Squat", Reps: 5, Weight: 135, PerformedAt: "2026-12-01T18:10:00-06:00"},
		{Exercise: "zercher squat", Reps: 5, Weight: 135, PerformedAt: "2026-12-01T18:15:00-06:00"},
	}})
	if res.Sets[0].Exercise != "Barbell Bench Press" || res.Sets[1].Exercise != "Zercher Squat" || res.Sets[1].ExerciseID != res.Sets[2].ExerciseID {
		t.Errorf("resolved to %+v", res.Sets)
	}
	if !slices.Equal(res.UnmappedExercises, []string{"Zercher Squat"}) {
		t.Errorf("unmapped in result = %v", res.UnmappedExercises)
	}
	un, err := f.svc.UnmappedExercises(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(un) != 1 || un[0].Name != "Zercher Squat" || un[0].Sets != 2 || un[0].LastPerformedAt == nil ||
		!un[0].LastPerformedAt.Equal(local(2026, 12, 1, 18, 15)) {
		t.Fatalf("unmapped = %+v", un)
	}

	// Unmapped volume counts only towards all.
	wd, err := f.svc.WeekDelta(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if all, quads := wd.Rows[0], rowFor(t, wd, "quads"); all.ThisWeekSoFar != 925+1350 || quads.ThisWeekSoFar != 0 {
		t.Errorf("all %v, quads %v", all.ThisWeekSoFar, quads.ThisWeekSoFar)
	}
	if !slices.Equal(wd.UnmappedExercises, []string{"Zercher Squat"}) {
		t.Errorf("week-delta unmapped = %v", wd.UnmappedExercises)
	}

	// Map it: it leaves the list and its past sets count for its muscles.
	ex, err := f.svc.SetExerciseMuscles(ctx, "api:test", un[0].ID, ExerciseMusclesInput{Primary: []string{"Quads"}, Secondary: []string{"glutes", "abs"}})
	if err != nil {
		t.Fatal(err)
	}
	if !ex.Mapped || !slices.Equal(ex.Primary, []string{"quads"}) || !slices.Equal(ex.Secondary, []string{"glutes", "abs"}) {
		t.Errorf("mapped = %+v", ex)
	}
	if un, _ := f.svc.UnmappedExercises(ctx); len(un) != 0 {
		t.Errorf("still unmapped: %+v", un)
	}
	wd, _ = f.svc.WeekDelta(ctx, "")
	if quads, glutes := rowFor(t, wd, "quads"), rowFor(t, wd, "glutes"); quads.ThisWeekSoFar != 1350 || glutes.ThisWeekSoFar != 675 {
		t.Errorf("after mapping: quads %v, glutes %v", quads.ThisWeekSoFar, glutes.ThisWeekSoFar)
	}
	if n := count(t, f.db, "SELECT COUNT(*) FROM change_log WHERE entity = 'exercise_muscles' AND actor = 'api:test'"); n != 1 {
		t.Errorf("%d change log rows", n)
	}

	_, err = f.svc.SetExerciseMuscles(ctx, "test", ex.ID, ExerciseMusclesInput{Primary: []string{"lats"}, Secondary: []string{"quads"}})
	wantValidation(t, err, "primary")
	_, err = f.svc.SetExerciseMuscles(ctx, "test", ex.ID, ExerciseMusclesInput{Primary: []string{"quads"}, Secondary: []string{"quads"}})
	wantValidation(t, err, "secondary")
	if _, err = f.svc.SetExerciseMuscles(ctx, "test", 99999, ExerciseMusclesInput{Primary: []string{"quads"}}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown id: %v", err)
	}
}

func rowFor(t *testing.T, wd WeekDeltaView, muscle string) MuscleWeekDelta {
	t.Helper()
	for _, r := range wd.Rows {
		if r.Muscle == muscle {
			return r
		}
	}
	t.Fatalf("no row %q", muscle)
	return MuscleWeekDelta{}
}

func TestIngestSetsIsIdempotent(t *testing.T) {
	ctx := context.Background()
	f := liftFixture(t)
	// Three identical straight sets without ids stay three sets.
	same := SetInput{Exercise: "Barbell Curl", Reps: 10, Weight: 65, PerformedAt: "2026-12-02T18:00:00-06:00"}
	batch := SetsIngest{Source: "Shortcut", Sets: []SetInput{same, same, same}}
	if res := ingest(t, f, batch); res.Inserted != 3 || res.Source != "shortcut" {
		t.Fatalf("first = %+v", res)
	}
	if res := ingest(t, f, batch); res.Inserted != 0 || res.Unchanged != 3 {
		t.Errorf("repeat = %+v", res)
	}
	if n := count(t, f.db, "SELECT COUNT(*) FROM sets"); n != 3 {
		t.Errorf("%d sets", n)
	}

	// With external ids, a resend updates in place.
	withID := SetsIngest{Source: "strong", Unit: "kg", Sets: []SetInput{
		{ExternalID: "w1-s1", Exercise: "Squat", Reps: 5, Weight: 100, PerformedAt: "2026-12-02T07:00:00-06:00", SessionID: "w1"},
	}}
	res := ingest(t, f, withID)
	if res.Inserted != 1 {
		t.Fatalf("insert = %+v", res)
	}
	withID.Sets[0].Weight = 102.5
	if res := ingest(t, f, withID); res.Updated != 1 {
		t.Errorf("update = %+v", res)
	}
	if res := ingest(t, f, withID); res.Unchanged != 1 {
		t.Errorf("resend = %+v", res)
	}
	got, err := f.svc.QuerySets(ctx, SetsQuery{Exercise: "back squat"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Sets) != 1 || got.Sets[0].WeightLb != 225.9738 || got.Sets[0].SessionID == nil || *got.Sets[0].SessionID != "w1" ||
		got.Exercise == nil || *got.Exercise != "Barbell Full Squat" {
		t.Errorf("sets = %+v", got)
	}
}

func TestIngestSetsDefaultsAndValidation(t *testing.T) {
	ctx := context.Background()
	f := liftFixture(t)
	res := ingest(t, f, SetsIngest{Source: "x", Sets: []SetInput{
		{Exercise: "Push-Up", Reps: 20},                  // now
		{Exercise: "Plank", Reps: 1, Date: "2026-12-01"}, // noon of the date
		{Exercise: "Crunch", Reps: 15.4, IsWarmup: true}, // rounded
		{Exercise: "Pull-Up", Reps: 8, Weight: 0, Date: "2026-12-02", PerformedAt: "2026-12-03T01:30:00-06:00"},
	}})
	if res.Inserted != 4 {
		t.Fatalf("res = %+v", res)
	}
	got, _ := f.svc.QuerySets(ctx, SetsQuery{From: "2026-11-30"})
	byName := map[string]SetView{}
	for _, s := range got.Sets {
		byName[s.Exercise] = s
	}
	if s := byName["Push-Up"]; !s.PerformedAt.Equal(local(2026, 12, 3, 12, 0)) || s.Date != "2026-12-03" || s.Volume != 0 {
		t.Errorf("push-up = %+v", s)
	}
	if s := byName["Plank"]; !s.PerformedAt.Equal(local(2026, 12, 1, 12, 0)) {
		t.Errorf("plank = %+v", s)
	}
	if s := byName["Crunch"]; s.Reps != 15 || !s.IsWarmup {
		t.Errorf("crunch = %+v", s)
	}
	if s := byName["Pull-Up"]; s.Date != "2026-12-02" {
		t.Errorf("an explicit date wins: %+v", s)
	}
	if got.WorkingSets != 3 {
		t.Errorf("working sets = %d", got.WorkingSets)
	}

	bad := []struct {
		in    SetsIngest
		field string
	}{
		{SetsIngest{Source: "x", Unit: "stone", Sets: []SetInput{{Exercise: "a", Reps: 1}}}, "unit"},
		{SetsIngest{Source: "x", Sets: []SetInput{{Exercise: "  ", Reps: 1}}}, "sets[0].exercise"},
		{SetsIngest{Source: "x", Sets: []SetInput{{Exercise: "a", Reps: -1}}}, "sets[0].reps"},
		{SetsIngest{Source: "x", Unit: "kg", Sets: []SetInput{{Exercise: "a", Reps: 1, Weight: 2300}}}, "sets[0].weight"},
		{SetsIngest{Source: "x", Sets: []SetInput{{Exercise: "a", Reps: 1, PerformedAt: "yesterday"}}}, "sets[0].performed_at"},
		{SetsIngest{Source: "x", Sets: []SetInput{{Exercise: "a", Reps: 1, Date: "2026-12-09"}}}, "sets[0].date"},
		{SetsIngest{Source: "x", Sets: []SetInput{{Exercise: strings.Repeat("a", 101), Reps: 1}}}, "sets[0].exercise"},
		{SetsIngest{Source: "Bad Source!", Sets: []SetInput{{Exercise: "a", Reps: 1}}}, "source"},
		{SetsIngest{Source: "x"}, "sets"},
	}
	for _, tt := range bad {
		_, err := f.svc.IngestSets(ctx, tt.in)
		wantValidation(t, err, tt.field)
	}
	if n := count(t, f.db, "SELECT COUNT(*) FROM exercises WHERE name = 'a'"); n != 0 {
		t.Errorf("a rejected batch created %d exercises", n)
	}
}

func TestAddExerciseAlias(t *testing.T) {
	ctx := context.Background()
	f := liftFixture(t)
	bench := exerciseNamed(t, f, "Barbell Bench Press")
	ex, err := f.svc.AddExerciseAlias(ctx, "api:test", bench.ID, "  Flat   Bench ")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(ex.Aliases, "Flat Bench") {
		t.Errorf("aliases = %v", ex.Aliases)
	}
	if _, err := f.svc.AddExerciseAlias(ctx, "api:test", bench.ID, "flat bench"); err != nil {
		t.Errorf("re-adding: %v", err)
	}
	if n := count(t, f.db, "SELECT COUNT(*) FROM change_log WHERE entity = 'exercise_aliases'"); n != 1 {
		t.Errorf("%d change log rows", n)
	}
	res := ingest(t, f, SetsIngest{Source: "x", Sets: []SetInput{{Exercise: "FLAT BENCH", Reps: 5, Weight: 135}}})
	if res.Sets[0].ExerciseID != bench.ID {
		t.Errorf("alias resolved to %+v", res.Sets[0])
	}
	_, err = f.svc.AddExerciseAlias(ctx, "api:test", bench.ID, "squat")
	wantValidation(t, err, "alias")
	_, err = f.svc.AddExerciseAlias(ctx, "api:test", bench.ID, " ")
	wantValidation(t, err, "alias")
	if _, err := f.svc.AddExerciseAlias(ctx, "api:test", 99999, "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown id: %v", err)
	}
}

func TestQuerySetsUnknownExercise(t *testing.T) {
	f := liftFixture(t)
	if _, err := f.svc.QuerySets(context.Background(), SetsQuery{Exercise: "underwater basket weaving"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v", err)
	}
}

func TestSyncSessions(t *testing.T) {
	ctx := context.Background()
	f := liftFixture(t)
	d1, _ := domain.ParseDate("2026-12-01")
	ref := ExerciseRef{Name: "Barbell Bench Press", Alias: "opengym:0025", Muscles: []domain.MuscleRole{{Muscle: "back", Role: domain.RolePrimary}}}
	custom := ExerciseRef{Name: "My Weird Press", Alias: "opengym:c1", Muscles: []domain.MuscleRole{{Muscle: "chest", Role: domain.RolePrimary}}}
	w1 := Session{ID: "w1", Sets: []SessionSet{
		{ExternalID: "w1/0/0", Date: d1, Exercise: ref, Reps: 5, WeightLb: 185},
		{ExternalID: "w1/0/1", Date: d1, Exercise: ref, Reps: 5, WeightLb: 185},
		{ExternalID: "w1/1/0", Date: d1, Exercise: custom, Reps: 8, WeightLb: 100},
	}}
	w2 := Session{ID: "w2", Sets: []SessionSet{
		{ExternalID: "w2/0/0", PerformedAt: local(2026, 12, 2, 7, 0), Exercise: ref, Reps: 3, WeightLb: 205, Warmup: true},
	}}
	res, err := f.svc.SyncSessions(ctx, SessionSync{Source: "opengym", Sessions: []Session{w1, w2}, Prune: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Inserted != 4 || res.Sessions != 2 {
		t.Errorf("first sync = %+v", res)
	}
	// The catalogue's muscles don't replace the seed's; a new exercise gets them.
	if bench := exerciseNamed(t, f, "Barbell Bench Press"); !slices.Equal(bench.Primary, []string{"chest"}) || !slices.Contains(bench.Aliases, "opengym:0025") {
		t.Errorf("bench = %+v", bench)
	}
	if weird := exerciseNamed(t, f, "My Weird Press"); !slices.Equal(weird.Primary, []string{"chest"}) {
		t.Errorf("custom = %+v", weird)
	}
	got, _ := f.svc.QuerySets(ctx, SetsQuery{From: "2026-11-30"})
	if len(got.Sets) != 4 || !got.Sets[0].PerformedAt.Equal(local(2026, 12, 1, 12, 0)) || got.Sets[3].Date != "2026-12-02" {
		t.Errorf("sets = %+v", got.Sets)
	}

	// A rename in openGym still resolves through the alias. w1 loses a set,
	// w2 is deleted, w3 can't be read this time and keeps its sets.
	if _, err := f.svc.SyncSessions(ctx, SessionSync{Source: "opengym", Sessions: []Session{{ID: "w3", Sets: []SessionSet{
		{ExternalID: "w3/0/0", Date: d1, Exercise: ref, Reps: 1, WeightLb: 1},
	}}}}); err != nil {
		t.Fatal(err)
	}
	w1.Sets = w1.Sets[:2]
	w1.Sets[1].Exercise.Name = "Bench (renamed)"
	w1.Sets[1].Reps = 6
	res, err = f.svc.SyncSessions(ctx, SessionSync{Source: "opengym", Sessions: []Session{w1}, Prune: true, Keep: []string{"w3"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Updated != 1 || res.Unchanged != 1 || res.Deleted != 2 {
		t.Errorf("second sync = %+v", res)
	}
	if n := count(t, f.db, "SELECT COUNT(*) FROM sets WHERE source = 'opengym'"); n != 3 {
		t.Errorf("%d sets left, want w1's 2 and w3's 1", n)
	}
	if n := count(t, f.db, "SELECT COUNT(*) FROM exercises WHERE name = 'Bench (renamed)'"); n != 0 {
		t.Errorf("the rename created an exercise")
	}
	// Other sources are never pruned.
	ingest(t, f, SetsIngest{Source: "strong", Sets: []SetInput{{Exercise: "Squat", Reps: 1, Weight: 1, SessionID: "w1"}}})
	if _, err := f.svc.SyncSessions(ctx, SessionSync{Source: "opengym", Sessions: []Session{}, Prune: true}); err != nil {
		t.Fatal(err)
	}
	if n := count(t, f.db, "SELECT COUNT(*) FROM sets"); n != 1 {
		t.Errorf("%d sets after pruning opengym, want strong's 1", n)
	}
}

func TestWeekDeltaService(t *testing.T) {
	ctx := context.Background()
	f := liftFixture(t)
	nov := func(day int) string { return local(2026, 11, day, 18, 0).Format(time.RFC3339) }
	// Last week: 3 sets Tuesday, 2 Friday; this week: 2 sets Monday.
	var sets []SetInput
	for i, a := range []string{nov(24), nov(24), nov(24), nov(27), nov(27), nov(30), nov(30)} {
		sets = append(sets, SetInput{ExternalID: string(rune('a' + i)), Exercise: "Barbell Full Squat", Reps: 5, Weight: 200, PerformedAt: a})
	}
	ingest(t, f, SetsIngest{Source: "x", Sets: sets})

	wd, err := f.svc.WeekDelta(ctx, "current")
	if err != nil {
		t.Fatal(err)
	}
	if wd.WeekStart != "2026-11-30" || wd.WeekEnd != "2026-12-06" || wd.Complete || wd.Unit != "lb" ||
		!wd.ComparedAt.Equal(local(2026, 12, 3, 12, 0)) || !wd.LastWeekComparedAt.Equal(local(2026, 11, 26, 12, 0)) ||
		len(wd.Rows) != 13 || wd.Rows[0].Muscle != "all" {
		t.Fatalf("view = %+v", wd)
	}
	q := rowFor(t, wd, "quads")
	if q.ThisWeekSoFar != 2000 || q.LastWeekTotal != 5000 || q.LastWeekSamePoint != 3000 || q.AheadOfLastWeek != -1000 ||
		q.NeededToBeatLastWeek != 3001 || q.AvgVolumePerSet == nil || *q.AvgVolumePerSet != 1000 ||
		q.ApproxSetsNeeded == nil || *q.ApproxSetsNeeded != 4 {
		t.Errorf("quads = %+v", q)
	}
	if g := rowFor(t, wd, "glutes"); g.ThisWeekSoFar != 1000 || g.AvgVolumePerSet != nil {
		t.Errorf("glutes (secondary only) = %+v", g)
	}
	if q.Goal.Kind != nil {
		t.Errorf("goal without one set: %+v", q.Goal)
	}

	// beat_previous for all muscles applies to each row.
	if _, err := f.svc.SetGoal(ctx, "test", GoalInput{Metric: "lifting_volume_weekly", Kind: "beat_previous"}); err != nil {
		t.Fatal(err)
	}
	wd, _ = f.svc.WeekDelta(ctx, "")
	q = rowFor(t, wd, "quads")
	if q.Goal.Kind == nil || *q.Goal.Kind != "beat_previous" || *q.Goal.Goal != 5000 || *q.Goal.Remaining != 3001 || *q.Goal.Met {
		t.Errorf("quads goal = %+v", q.Goal)
	}

	prev, err := f.svc.WeekDelta(ctx, "previous")
	if err != nil {
		t.Fatal(err)
	}
	if prev.WeekStart != "2026-11-23" || !prev.Complete || rowFor(t, prev, "quads").ThisWeekSoFar != 5000 ||
		!prev.ComparedAt.Equal(local(2026, 11, 30, 0, 0)) {
		t.Errorf("previous = %+v", prev)
	}
	if byDate, _ := f.svc.WeekDelta(ctx, "2026-11-26"); byDate.WeekStart != "2026-11-23" {
		t.Errorf("by date = %s", byDate.WeekStart)
	}
	_, err = f.svc.WeekDelta(ctx, "2026-12-07")
	wantValidation(t, err, "week")
	_, err = f.svc.WeekDelta(ctx, "last")
	wantValidation(t, err, "week")

	// A Sunday week start moves the boundary.
	if _, err := f.svc.UpdateSettings(ctx, "test", SettingsUpdate{WeekStart: ptr("sunday")}); err != nil {
		t.Fatal(err)
	}
	wd, _ = f.svc.WeekDelta(ctx, "")
	if wd.WeekStart != "2026-11-29" || rowFor(t, wd, "quads").ThisWeekSoFar != 2000 {
		t.Errorf("sunday week = %s, quads %v", wd.WeekStart, rowFor(t, wd, "quads").ThisWeekSoFar)
	}
}
