// SPDX-License-Identifier: AGPL-3.0-or-later

package httpapi

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sidelkins/healthbase/internal/service"
)

func TestLiftingFlow(t *testing.T) {
	srv := newTestServer(t, fakeHealth{}) // clock: Thursday 2026-12-03 18:00 America/Chicago

	batch := `{"source":"strong","unit":"kg","sets":[
		{"external_id":"a","exercise":"Squat","reps":5,"weight":100,"performed_at":"2026-12-01T18:00:00-06:00"},
		{"external_id":"b","exercise":"Squat","reps":5,"weight":20,"is_warmup":true,"performed_at":"2026-12-01T17:50:00-06:00"},
		{"external_id":"c","exercise":"Sissy Squat","reps":12,"weight":10,"performed_at":"2026-12-01T18:20:00-06:00"},
		{"external_id":"d","exercise":"Squat","reps":5,"weight":100,"performed_at":"2026-11-24T18:00:00-06:00"}]}`
	for i := range 2 {
		rec := srv.do(t, http.MethodPost, "/v1/ingest/sets", bearerIngest, batch)
		res := decode[service.SetsIngestResult](t, rec)
		if rec.Code != http.StatusOK || (i == 0 && res.Inserted != 4) || (i == 1 && res.Unchanged != 4) ||
			len(res.UnmappedExercises) != 1 || res.UnmappedExercises[0] != "Sissy Squat" {
			t.Fatalf("ingest %d: %d %s", i, rec.Code, rec.Body)
		}
	}

	rec := srv.do(t, http.MethodGet, "/v1/exercises/unmapped", bearerRead, nil)
	un := decode[struct{ Exercises []service.UnmappedExercise }](t, rec)
	if rec.Code != http.StatusOK || len(un.Exercises) != 1 || un.Exercises[0].Sets != 1 {
		t.Fatalf("unmapped: %d %s", rec.Code, rec.Body)
	}
	id := strconv.FormatInt(un.Exercises[0].ID, 10)
	rec = srv.do(t, http.MethodPut, "/v1/exercises/"+id+"/muscles", bearerAdmin, `{"primary":["quads"]}`)
	if ex := decode[service.ExerciseView](t, rec); rec.Code != http.StatusOK || !ex.Mapped {
		t.Fatalf("map: %d %s", rec.Code, rec.Body)
	}
	if rec = srv.do(t, http.MethodPut, "/v1/exercises/"+id+"/muscles", bearerAdmin, `{"primary":["delts"]}`); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("bad muscle: %d %s", rec.Code, rec.Body)
	}
	if rec = srv.do(t, http.MethodPut, "/v1/exercises/999999/muscles", bearerAdmin, `{"primary":["quads"]}`); rec.Code != http.StatusNotFound {
		t.Errorf("unknown exercise: %d %s", rec.Code, rec.Body)
	}
	if rec = srv.do(t, http.MethodPost, "/v1/exercises/"+id+"/aliases", bearerAdmin, `{"alias":"bench"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("alias taken: %d %s", rec.Code, rec.Body)
	}
	rec = srv.do(t, http.MethodPost, "/v1/exercises/"+id+"/aliases", bearerAdmin, `{"alias":"sissy"}`)
	if ex := decode[service.ExerciseView](t, rec); rec.Code != http.StatusOK || len(ex.Aliases) != 1 {
		t.Errorf("alias: %d %s", rec.Code, rec.Body)
	}

	// 100 kg x 5 = 1102.3 lb each week; the sissy squat adds 12 x 22.0462.
	rec = srv.do(t, http.MethodGet, "/v1/lifting/week-delta", bearerRead, nil)
	wd := decode[service.WeekDeltaView](t, rec)
	if rec.Code != http.StatusOK || wd.WeekStart != "2026-11-30" || len(wd.Rows) != 13 {
		t.Fatalf("week-delta: %d %s", rec.Code, rec.Body)
	}
	var quads service.MuscleWeekDelta
	for _, r := range wd.Rows {
		if r.Muscle == "quads" {
			quads = r
		}
	}
	if quads.ThisWeekSoFar != 1366.9 || quads.LastWeekTotal != 1102.3 || quads.NeededToBeatLastWeek != 0 || quads.ApproxSetsNeeded != nil {
		t.Errorf("quads = %+v", quads)
	}
	if rec = srv.do(t, http.MethodGet, "/v1/lifting/week-delta?week=previous", bearerRead, nil); rec.Code != http.StatusOK {
		t.Errorf("previous: %d", rec.Code)
	}
	if rec = srv.do(t, http.MethodGet, "/v1/lifting/week-delta?week=next", bearerRead, nil); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("bad week: %d %s", rec.Code, rec.Body)
	}

	rec = srv.do(t, http.MethodGet, "/v1/sets?from=2026-11-30&exercise=back%20squat", bearerRead, nil)
	sets := decode[service.SetsRange](t, rec)
	if rec.Code != http.StatusOK || len(sets.Sets) != 2 || sets.WorkingSets != 1 || sets.TotalVolume != 1102.3 {
		t.Errorf("sets: %d %s", rec.Code, rec.Body)
	}
	if rec = srv.do(t, http.MethodGet, "/v1/sets?exercise=nope", bearerRead, nil); rec.Code != http.StatusNotFound {
		t.Errorf("unknown exercise filter: %d", rec.Code)
	}
	rec = srv.do(t, http.MethodGet, "/v1/exercises", bearerRead, nil)
	if all := decode[struct{ Exercises []service.ExerciseView }](t, rec); rec.Code != http.StatusOK || len(all.Exercises) < 100 {
		t.Errorf("exercises: %d, %d", rec.Code, len(all.Exercises))
	}
	rec = srv.do(t, http.MethodGet, "/v1/sync", bearerRead, nil)
	if st := decode[struct{ Adapters []service.SyncStatus }](t, rec); rec.Code != http.StatusOK || len(st.Adapters) != 0 {
		t.Errorf("sync: %d %s", rec.Code, rec.Body)
	}
}

func TestExerciseAliasesAndChangeLog(t *testing.T) {
	srv := newTestServer(t, fakeHealth{})
	rec := srv.do(t, http.MethodPost, "/v1/exercises/1/aliases", bearerAdmin, `{"alias":"My Lift"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("add alias: %d %s", rec.Code, rec.Body)
	}
	rec = srv.do(t, http.MethodGet, "/v1/exercises/1", bearerRead, nil)
	if ex := decode[service.ExerciseView](t, rec); rec.Code != http.StatusOK || !slices.Contains(ex.Aliases, "My Lift") {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}
	rec = srv.do(t, http.MethodDelete, "/v1/exercises/1/aliases?alias=my%20%20lift", bearerAdmin, nil)
	if ex := decode[service.ExerciseView](t, rec); rec.Code != http.StatusOK || slices.Contains(ex.Aliases, "My Lift") {
		t.Fatalf("remove: %d %s", rec.Code, rec.Body)
	}
	if rec = srv.do(t, http.MethodDelete, "/v1/exercises/1/aliases?alias=my%20lift", bearerAdmin, nil); rec.Code != http.StatusNotFound {
		t.Errorf("removing a missing alias: %d %s", rec.Code, rec.Body)
	}
	if rec = srv.do(t, http.MethodGet, "/v1/exercises/99999", bearerRead, nil); rec.Code != http.StatusNotFound {
		t.Errorf("missing exercise: %d", rec.Code)
	}

	rec = srv.do(t, http.MethodGet, "/v1/changes?limit=1", bearerRead, nil)
	res := decode[struct{ Changes []service.ChangeEntry }](t, rec)
	if rec.Code != http.StatusOK || len(res.Changes) != 1 {
		t.Fatalf("changes: %d %s", rec.Code, rec.Body)
	}
	c := res.Changes[0]
	if c.Actor != "api:boss" || c.Entity != "exercise_aliases" || !strings.Contains(string(c.Before), "My Lift") ||
		strings.Contains(string(c.After), "My Lift") || zoneOffset(c.ChangedAt) != -6*3600 {
		t.Errorf("latest change = %+v (before %s, after %s)", c, c.Before, c.After)
	}
	if rec = srv.do(t, http.MethodGet, "/v1/changes", bearerRead, nil); len(decode[struct{ Changes []service.ChangeEntry }](t, rec).Changes) != 2 {
		t.Errorf("all changes: %s", rec.Body)
	}
}

func zoneOffset(t time.Time) int {
	_, off := t.Zone()
	return off
}
