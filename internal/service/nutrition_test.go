// SPDX-License-Identifier: AGPL-3.0-or-later

package service

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

func statuses(items []NutritionIngestItem) string {
	s := make([]string, len(items))
	for i, it := range items {
		s[i] = it.Status
	}
	return strings.Join(s, ",")
}

func TestIngestNutritionIsIdempotent(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, local(2026, 12, 3, 15, 0))
	batch := NutritionIngest{Source: "Cronometer", Entries: []NutritionEntryInput{
		{ExternalID: "m1", LoggedAt: "2026-12-03T12:30:00-06:00", Name: "Lunch", Meal: "lunch", Calories: ptr(650.0), ProteinG: ptr(40.0)},
		{Name: "Apple", Date: "2026-12-02", Calories: ptr(95.0)},
		{Name: "Apple", Date: "2026-12-02", Calories: ptr(95.0)}, // same entry twice: stored once
	}}

	res, err := f.svc.IngestNutrition(ctx, batch)
	if err != nil {
		t.Fatal(err)
	}
	if res.Source != "cronometer" || statuses(res.Entries) != "inserted,inserted,unchanged" || res.Inserted != 2 || res.Unchanged != 1 {
		t.Fatalf("first ingest = %+v", res)
	}
	if res.Entries[1].ID != res.Entries[2].ID || res.Entries[0].Date != "2026-12-03" || res.Entries[1].Date != "2026-12-02" {
		t.Errorf("items = %+v", res.Entries)
	}

	res, err = f.svc.IngestNutrition(ctx, batch)
	if err != nil || statuses(res.Entries) != "unchanged,unchanged,unchanged" {
		t.Fatalf("re-sent batch = %+v, %v", res, err)
	}
	if n := count(t, f.db, `SELECT COUNT(*) FROM nutrition_entries`); n != 2 {
		t.Fatalf("%d rows after re-sending, want 2", n)
	}

	// An entry with an external id is updated in place when it changes.
	batch.Entries[0].Calories = ptr(700.0)
	res, err = f.svc.IngestNutrition(ctx, NutritionIngest{Source: "cronometer", Entries: batch.Entries[:1]})
	if err != nil || statuses(res.Entries) != "updated" || res.Updated != 1 {
		t.Fatalf("edited entry = %+v, %v", res, err)
	}
	if n := count(t, f.db, `SELECT COUNT(*) FROM nutrition_entries WHERE calories = 700 AND external_id = 'm1'`); n != 1 {
		t.Errorf("edit not stored")
	}
	// Date only: logged at noon local time.
	if n := count(t, f.db, `SELECT COUNT(*) FROM nutrition_entries WHERE name = 'Apple' AND logged_at = '2026-12-02T18:00:00.000000Z'`); n != 1 {
		t.Errorf("date-only entry not logged at local noon")
	}
	// The same external id from another source is another entry.
	res, err = f.svc.IngestNutrition(ctx, NutritionIngest{Source: "other", Entries: batch.Entries[:1]})
	if err != nil || statuses(res.Entries) != "inserted" {
		t.Errorf("other source = %+v, %v", res, err)
	}
}

func TestIngestNutritionDayFromLoggedAt(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, local(2026, 12, 4, 9, 0))
	// 03:00 UTC on Dec 4 is 21:00 on Dec 3 in Chicago.
	res, err := f.svc.IngestNutrition(ctx, NutritionIngest{Source: "x", Entries: []NutritionEntryInput{
		{LoggedAt: "2026-12-04T03:00:00Z", ProteinG: ptr(20.0)},
		{LoggedAt: "2026-12-04T03:00:00Z", Date: "2026-12-04", ProteinG: ptr(20.0)}, // explicit date wins
	}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Entries[0].Date != "2026-12-03" || res.Entries[1].Date != "2026-12-04" {
		t.Errorf("dates = %+v", res.Entries)
	}
}

func TestIngestNutritionValidation(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, local(2026, 12, 3, 15, 0))
	kcal := ptr(100.0)
	tests := []struct {
		name  string
		in    NutritionIngest
		field string
	}{
		{"no source", NutritionIngest{Entries: []NutritionEntryInput{{Calories: kcal}}}, "source"},
		{"no entries", NutritionIngest{Source: "x"}, "entries"},
		{"no values", NutritionIngest{Source: "x", Entries: []NutritionEntryInput{{Name: "Air"}}}, "entries[0].calories"},
		{"negative", NutritionIngest{Source: "x", Entries: []NutritionEntryInput{{Calories: kcal}, {ProteinG: ptr(-1.0)}}}, "entries[1].protein_g"},
		{"meal", NutritionIngest{Source: "x", Entries: []NutritionEntryInput{{Calories: kcal, Meal: "brunch"}}}, "entries[0].meal"},
		{"future", NutritionIngest{Source: "x", Entries: []NutritionEntryInput{{Calories: kcal, Date: "2026-12-05"}}}, "entries[0].date"},
		{"bad date", NutritionIngest{Source: "x", Entries: []NutritionEntryInput{{Calories: kcal, Date: "12/03/2026"}}}, "entries[0].date"},
		{"bad time", NutritionIngest{Source: "x", Entries: []NutritionEntryInput{{Calories: kcal, LoggedAt: "noon"}}}, "entries[0].logged_at"},
		{"long name", NutritionIngest{Source: "x", Entries: []NutritionEntryInput{{Calories: kcal, Name: strings.Repeat("a", 201)}}}, "entries[0].name"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := f.svc.IngestNutrition(ctx, tt.in)
			wantValidation(t, err, tt.field)
		})
	}
	if n := count(t, f.db, `SELECT COUNT(*) FROM nutrition_entries`); n != 0 {
		t.Errorf("%d rows stored from invalid batches", n)
	}
	// Tomorrow is allowed, for time zones ahead of the configured one.
	if _, err := f.svc.IngestNutrition(ctx, NutritionIngest{Source: "x", Entries: []NutritionEntryInput{{Calories: kcal, Date: "2026-12-04"}}}); err != nil {
		t.Errorf("tomorrow rejected: %v", err)
	}
}

func TestQuickAddNutrition(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, local(2026, 12, 3, 15, 0))
	shake := NutritionQuickAdd{Name: "Shake", Calories: ptr(160.0), ProteinG: ptr(30.0)}

	res, err := f.svc.QuickAddNutrition(ctx, shake)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != StatusInserted || res.Entry.Source != SourceQuickAdd || res.Entry.Date != "2026-12-03" ||
		*res.Entry.Name != "Shake" || res.Entry.Meal != nil || !res.Entry.LoggedAt.Equal(local(2026, 12, 3, 15, 0)) ||
		res.Day.Calories != 160 || res.Day.ProteinG != 30 || res.Day.EntryCount != 1 || res.Day.Entries != nil {
		t.Fatalf("quick add = %+v", res)
	}

	// A retry in the same minute is recognized; the next minute it's a second shake.
	f.clock.Advance(20 * time.Second)
	if res, err = f.svc.QuickAddNutrition(ctx, shake); err != nil || res.Status != StatusUnchanged || res.Day.EntryCount != 1 {
		t.Fatalf("retry = %+v, %v", res, err)
	}
	f.clock.Advance(time.Minute)
	if res, err = f.svc.QuickAddNutrition(ctx, shake); err != nil || res.Status != StatusInserted || res.Day.ProteinG != 60 {
		t.Fatalf("second shake = %+v, %v", res, err)
	}

	// With an external id, retries are recognized at any time.
	bar := NutritionQuickAdd{Name: "Bar", Calories: ptr(200.0), Source: "iOS_Shortcut", ExternalID: "bar-1"}
	if res, err = f.svc.QuickAddNutrition(ctx, bar); err != nil || res.Status != StatusInserted || res.Entry.Source != "ios_shortcut" {
		t.Fatalf("bar = %+v, %v", res, err)
	}
	f.clock.Advance(10 * time.Minute)
	if res, err = f.svc.QuickAddNutrition(ctx, bar); err != nil || res.Status != StatusUnchanged || res.Day.EntryCount != 3 {
		t.Fatalf("bar retry = %+v, %v", res, err)
	}

	_, err = f.svc.QuickAddNutrition(ctx, NutritionQuickAdd{Name: "Nothing"})
	wantValidation(t, err, "calories")
}

func TestQueryNutrition(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, local(2026, 12, 3, 15, 0))
	_, err := f.svc.IngestNutrition(ctx, NutritionIngest{Source: "x", Entries: []NutritionEntryInput{
		{Date: "2026-12-01", Name: "Oats", Calories: ptr(300.0), ProteinG: ptr(10.0), CarbsG: ptr(54.0), FatG: ptr(5.0)},
		{LoggedAt: "2026-12-03T08:00:00-06:00", Name: "Eggs", Calories: ptr(155.55), ProteinG: ptr(13.0)},
		{LoggedAt: "2026-12-03T13:00:00-06:00", Name: "Salad", Calories: ptr(320.0)},
		{Date: "2026-11-20", Calories: ptr(999.0)}, // outside the default range
	}})
	if err != nil {
		t.Fatal(err)
	}

	got, err := f.svc.QueryNutrition(ctx, NutritionQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if got.From != "2026-11-27" || got.To != "2026-12-03" || got.Group != GroupDay || len(got.Days) != 7 || got.DaysWithData != 2 {
		t.Fatalf("range = %+v", got)
	}
	if got.Total != (Macros{Calories: 775.6, ProteinG: 23, CarbsG: 54, FatG: 5}) ||
		got.DailyAverage != (Macros{Calories: 387.8, ProteinG: 11.5, CarbsG: 27, FatG: 2.5}) {
		t.Errorf("total %+v, average %+v", got.Total, got.DailyAverage)
	}
	if d := got.Days[6]; d.Date != "2026-12-03" || d.EntryCount != 2 || d.Calories != 475.6 || d.Entries != nil {
		t.Errorf("today = %+v", d)
	}

	got, err = f.svc.QueryNutrition(ctx, NutritionQuery{From: "2026-12-03", To: "2026-12-03", Group: GroupEntry})
	if err != nil {
		t.Fatal(err)
	}
	if es := got.Days[0].Entries; len(es) != 2 || *es[0].Name != "Eggs" || *es[1].Name != "Salad" || es[1].ProteinG != nil {
		t.Errorf("entries = %+v", es)
	}

	_, err = f.svc.QueryNutrition(ctx, NutritionQuery{Group: "meal", From: "2026-12-03", To: "2026-12-01"})
	wantValidation(t, err, "group")
	wantValidation(t, err, "to")
}

func TestDeleteNutritionEntry(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, local(2026, 12, 3, 15, 0))
	res, err := f.svc.QuickAddNutrition(ctx, NutritionQuickAdd{Calories: ptr(2000.0)}) // meant 200
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.DeleteNutritionEntry(ctx, res.Entry.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.DeleteNutritionEntry(ctx, res.Entry.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("second delete: %v", err)
	}
	if n := count(t, f.db, `SELECT COUNT(*) FROM nutrition_entries`); n != 0 {
		t.Errorf("%d rows left", n)
	}
}

func TestStatusTodayNutrition(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, local(2026, 12, 3, 15, 0))

	st, err := f.svc.StatusToday(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.Calories.Kind != nil || st.Calories.Current != 0 || st.Calories.Unit != "kcal" || st.Protein.Unit != "g" ||
		st.ProteinPerHourNeeded != nil || st.LastNutritionAt != nil || st.NutritionEntries != 0 {
		t.Fatalf("no data, no goals: %+v", st)
	}

	for _, g := range []GoalInput{
		{Metric: "calories_daily", Kind: "max", Target: ptr(2200.0)},
		{Metric: "protein_g_daily", Kind: "min", Target: ptr(150.0)},
	} {
		if _, err := f.svc.SetGoal(ctx, ActorUI, g); err != nil {
			t.Fatal(err)
		}
	}
	_, err = f.svc.IngestNutrition(ctx, NutritionIngest{Source: "x", Entries: []NutritionEntryInput{
		{LoggedAt: "2026-12-03T08:00:00-06:00", Calories: ptr(600.0), ProteinG: ptr(40.0)},
		{LoggedAt: "2026-12-03T12:45:00-06:00", Calories: ptr(900.0), ProteinG: ptr(50.0)},
		{Date: "2026-12-02", Calories: ptr(3000.0), ProteinG: ptr(100.0)}, // yesterday: not counted
	}})
	if err != nil {
		t.Fatal(err)
	}

	st, err = f.svc.StatusToday(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c, p := st.Calories, st.Protein
	if *c.Kind != "max" || c.Current != 1500 || *c.Headroom != 700 || c.Remaining != nil || !*c.Met || *c.Over {
		t.Errorf("calories = %+v", c)
	}
	if *p.Kind != "min" || p.Current != 90 || *p.Remaining != 60 || p.Headroom != nil || *p.Met {
		t.Errorf("protein = %+v", p)
	}
	// 60 g over the 7 hours until 22:00 is 8.57 g/h, rounded up to 8.6.
	if st.TimeLeftHours != 7 || st.ProteinPerHourNeeded == nil || *st.ProteinPerHourNeeded != 8.6 {
		t.Errorf("time left %v, protein per hour %v", st.TimeLeftHours, st.ProteinPerHourNeeded)
	}
	if st.NutritionEntries != 2 || st.LastNutritionAt == nil || !st.LastNutritionAt.Equal(local(2026, 12, 3, 12, 45)) {
		t.Errorf("entries %d, last %v", st.NutritionEntries, st.LastNutritionAt)
	}

	// Past the day's end with protein still missing: no pace can make it up.
	f.clock.Set(local(2026, 12, 3, 22, 30))
	if st, err = f.svc.StatusToday(ctx); err != nil || st.ProteinPerHourNeeded != nil {
		t.Errorf("after day end: %v, %v", st.ProteinPerHourNeeded, err)
	}
}

// ontZip builds an OpenNutriTracker JSON bundle.
func ontZip(t *testing.T, intakes string, dayStart int) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, body := range map[string]string{
		"user_intake.json":          intakes,
		"tracked_day_boundary.json": `{"version": 1, "dayStartOffsetMinutes": ` + strconv.Itoa(dayStart) + `}`,
	} {
		fw, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func ontIntake(id, at, name string, amount, kcal, protein float64) string {
	return `{"id":"` + id + `","unit":"g","amount":` + ftoa(amount) + `,"type":"lunch","dateTime":"` + at +
		`","meal":{"name":"` + name + `","nutriments":{"energyKcal100":` + ftoa(kcal) + `,"proteins100":` + ftoa(protein) + `}}}`
}

func ftoa(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func TestImportOpenNutriTracker(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, local(2026, 12, 3, 15, 0))
	importZip := func(data []byte, prune bool) (ImportResult, error) {
		return f.svc.ImportOpenNutriTracker(ctx, bytes.NewReader(data), int64(len(data)), prune)
	}
	intakes := []string{
		ontIntake("i1", "2026-12-01T08:00:00.000", "Oats", 80, 380, 13),
		ontIntake("i2", "2026-12-02T02:30:00.000", "Late toast", 50, 260, 9), // before the 04:00 day start
		ontIntake("i3", "2026-12-02T19:00:00.000", "Chicken", 200, 165, 31),
	}
	export := ontZip(t, "["+strings.Join(intakes, ",")+"]", 240)

	res, err := importZip(export, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Format != "json" || res.DayStartOffsetMinutes != 240 || res.Entries != 3 || res.Inserted != 3 ||
		*res.From != "2026-12-01" || *res.To != "2026-12-02" {
		t.Fatalf("first import = %+v", res)
	}
	days, err := f.svc.QueryNutrition(ctx, NutritionQuery{From: "2026-12-01", To: "2026-12-02", Group: GroupEntry})
	if err != nil {
		t.Fatal(err)
	}
	// Oats: 80 g at 380 kcal/100 g = 304 kcal. Late toast counts towards Dec 1.
	if d := days.Days[0]; d.EntryCount != 2 || d.Calories != 434 || d.ProteinG != 14.9 || *d.Entries[1].Name != "Late toast" {
		t.Errorf("Dec 1 = %+v", d)
	}
	if d := days.Days[1]; d.EntryCount != 1 || d.Calories != 330 || d.ProteinG != 62 {
		t.Errorf("Dec 2 = %+v", d)
	}

	// Re-importing the same file changes nothing.
	res, err = importZip(export, true)
	if err != nil || res.Unchanged != 3 || res.Inserted+res.Updated+res.Deleted != 0 {
		t.Fatalf("re-import = %+v, %v", res, err)
	}

	// An entry edited in the app is updated; one deleted in the app stays
	// unless prune is set.
	intakes[2] = ontIntake("i3", "2026-12-02T19:00:00.000", "Chicken", 250, 165, 31)
	edited := ontZip(t, "["+intakes[0]+","+intakes[2]+"]", 240)
	res, err = importZip(edited, false)
	if err != nil || res.Updated != 1 || res.Unchanged != 1 || res.Deleted != 0 {
		t.Fatalf("edited import = %+v, %v", res, err)
	}
	if n := count(t, f.db, `SELECT COUNT(*) FROM nutrition_entries`); n != 3 {
		t.Errorf("%d rows, want 3", n)
	}
	res, err = importZip(edited, true)
	if err != nil || res.Deleted != 1 || res.Unchanged != 2 {
		t.Fatalf("pruned import = %+v, %v", res, err)
	}
	if n := count(t, f.db, `SELECT COUNT(*) FROM nutrition_entries WHERE external_id = 'i2'`); n != 0 {
		t.Errorf("deleted entry still stored")
	}

	// Pruning never touches other sources or days outside the file.
	if _, err := f.svc.QuickAddNutrition(ctx, NutritionQuickAdd{Calories: ptr(100.0)}); err != nil {
		t.Fatal(err)
	}
	if res, err = importZip(edited, true); err != nil || res.Deleted != 0 {
		t.Fatalf("prune with a quick add present = %+v, %v", res, err)
	}

	before := count(t, f.db, `SELECT COUNT(*) FROM nutrition_entries`)
	for name, data := range map[string][]byte{
		"not an export": []byte("hello"),
		"bad entry":     ontZip(t, `[{"id":"x","amount":1,"dateTime":"later"}]`, 0),
		"absurd values": ontZip(t, "["+ontIntake("big", "2026-12-01T08:00:00.000", "Lard", 10000, 900, 0)+"]", 0),
	} {
		_, err := importZip(data, true)
		wantValidation(t, err, "file")
		if after := count(t, f.db, `SELECT COUNT(*) FROM nutrition_entries`); after != before {
			t.Errorf("%s: rows changed from %d to %d", name, before, after)
		}
	}
}
