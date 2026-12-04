// SPDX-License-Identifier: AGPL-3.0-or-later

package httpapi

import (
	"archive/zip"
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/sidelkins/healthbase/internal/service"
)

func TestNutritionFlow(t *testing.T) {
	srv := newTestServer(t, fakeHealth{}) // clock: 2026-12-03 18:00 America/Chicago

	rec := srv.do(t, http.MethodPut, "/v1/goals", bearerAdmin, `{"metric":"protein_g_daily","kind":"min","target":150}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("set goal: %d %s", rec.Code, rec.Body)
	}
	batch := `{"source":"cronometer","entries":[
		{"external_id":"b1","logged_at":"2026-12-03T08:00:00-06:00","name":"Eggs","meal":"breakfast","calories":310,"protein_g":25},
		{"date":"2026-12-02","name":"Pasta","calories":700,"carbs_g":120}]}`
	for i := range 2 {
		rec = srv.do(t, http.MethodPost, "/v1/ingest/nutrition", bearerIngest, batch)
		res := decode[service.NutritionIngestResult](t, rec)
		if rec.Code != http.StatusOK || (i == 0 && res.Inserted != 2) || (i == 1 && res.Unchanged != 2) {
			t.Fatalf("ingest %d: %d %s", i, rec.Code, rec.Body)
		}
	}

	rec = srv.do(t, http.MethodPost, "/v1/nutrition/quick", bearerIngest, `{"name":"Shake","protein_g":30.0,"calories":160}`)
	quick := decode[service.NutritionQuickAddResult](t, rec)
	if rec.Code != http.StatusOK || quick.Status != "inserted" || quick.Day.ProteinG != 55 || quick.Entry.Source != "quick_add" {
		t.Fatalf("quick add: %d %s", rec.Code, rec.Body)
	}

	rec = srv.do(t, http.MethodGet, "/v1/nutrition?from=2026-12-02&to=2026-12-03&group=entry", bearerRead, nil)
	rng := decode[service.NutritionRange](t, rec)
	if rec.Code != http.StatusOK || len(rng.Days) != 2 || len(rng.Days[1].Entries) != 2 || rng.Total.Calories != 1170 {
		t.Fatalf("query: %d %s", rec.Code, rec.Body)
	}
	if rec = srv.do(t, http.MethodGet, "/v1/nutrition?group=meal", bearerRead, nil); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("bad group: %d", rec.Code)
	}

	// 95 g of protein still needed in the 4 hours until 22:00.
	rec = srv.do(t, http.MethodGet, "/v1/status/today", bearerRead, nil)
	st := decode[service.StatusToday](t, rec)
	if rec.Code != http.StatusOK || st.Protein.Current != 55 || *st.Protein.Remaining != 95 || *st.ProteinPerHourNeeded != 23.8 ||
		st.Calories.Current != 470 || st.Calories.Kind != nil {
		t.Fatalf("status: %d %s", rec.Code, rec.Body)
	}

	path := "/v1/nutrition/" + strconv.FormatInt(quick.Entry.ID, 10)
	if rec = srv.do(t, http.MethodDelete, path, bearerRead, nil); rec.Code != http.StatusForbidden {
		t.Errorf("delete with read scope: %d", rec.Code)
	}
	if rec = srv.do(t, http.MethodDelete, path, bearerIngest, nil); rec.Code != http.StatusNoContent {
		t.Errorf("delete: %d %s", rec.Code, rec.Body)
	}
	if rec = srv.do(t, http.MethodDelete, path, bearerIngest, nil); rec.Code != http.StatusNotFound {
		t.Errorf("delete again: %d %s", rec.Code, rec.Body)
	}
}

// upload posts body as the multipart field "file".
func (s *testServer) upload(t *testing.T, target, authz, filename string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, target, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if authz != "" {
		req.Header.Set("Authorization", authz)
	}
	rec := httptest.NewRecorder()
	s.handler.ServeHTTP(rec, req)
	s.spec.validate(t, http.MethodPost, req.URL.Path, rec)
	return rec
}

func TestImportOpenNutriTrackerUpload(t *testing.T) {
	srv := newTestServer(t, fakeHealth{})
	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	fw, _ := zw.Create("user_intake.json")
	_, _ = fw.Write([]byte(`[{"id":"u1","unit":"g","amount":150,"type":"dinner","dateTime":"2026-12-02T19:30:00.000",
		"meal":{"name":"Salmon","nutriments":{"energyKcal100":208,"proteins100":20,"carbohydrates100":0,"fat100":13}}}]`))
	_ = zw.Close()
	export := zbuf.Bytes()

	const target = "/v1/import/opennutritracker"
	if rec := srv.upload(t, target, bearerRead, "opennutritracker-export.zip", export); rec.Code != http.StatusForbidden {
		t.Fatalf("read scope: %d", rec.Code)
	}
	for i := range 2 {
		rec := srv.upload(t, target+"?prune=true", bearerIngest, "opennutritracker-export.zip", export)
		res := decode[service.ImportResult](t, rec)
		if rec.Code != http.StatusOK || res.Format != "json" || res.Entries != 1 || *res.From != "2026-12-02" ||
			(i == 0 && res.Inserted != 1) || (i == 1 && res.Unchanged != 1) {
			t.Fatalf("import %d: %d %s", i, rec.Code, rec.Body)
		}
	}
	rec := srv.do(t, http.MethodGet, "/v1/nutrition?from=2026-12-02&to=2026-12-02", bearerRead, nil)
	if d := decode[service.NutritionRange](t, rec).Days[0]; d.Calories != 312 || d.ProteinG != 30 || d.FatG != 19.5 {
		t.Errorf("imported day = %+v", d)
	}

	rec = srv.upload(t, target, bearerIngest, "notes.txt", []byte("not an export"))
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"location":"body.file"`) {
		t.Errorf("bad file: %d %s", rec.Code, rec.Body)
	}

	var source, result string
	if err := srv.db.QueryRow(`SELECT source, result FROM ingest_log WHERE endpoint = ? ORDER BY id LIMIT 1`, target).Scan(&source, &result); err != nil {
		t.Fatal(err)
	}
	if source != "opennutritracker" || !strings.HasPrefix(result, "200 ") {
		t.Errorf("ingest log: %s %s", source, result)
	}
}
