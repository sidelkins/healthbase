// SPDX-License-Identifier: AGPL-3.0-or-later

package opennutritracker

import (
	"archive/zip"
	"bytes"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/sidelkins/healthbase/internal/domain"
)

// intakeJSON follows the user_intake.json example in the app's
// docs/export-format.md, trimmed to the fields that matter plus a few the
// importer must ignore.
const intakeJSON = `[
  {
    "id": "a1", "unit": "g", "amount": 120.0, "type": "breakfast",
    "dateTime": "2026-05-13T08:15:00.000",
    "meal": {
      "code": "1234567890123", "name": "Whole Milk", "brands": "Acme Dairy",
      "mealQuantity": "100", "mealUnit": "g", "servingQuantity": 250.0, "servingUnit": "ml",
      "source": "off",
      "nutriments": {"energyKcal100": 61.0, "carbohydrates100": 4.8, "fat100": 3.3, "proteins100": 3.2, "sugars100": 5.1, "sodium100": null},
      "dataVersion": 1
    }
  },
  {
    "id": "a2", "unit": "serving", "amount": 60, "type": "snack",
    "dateTime": "2026-05-14T02:30:00.000",
    "meal": {"name": "Peanut butter", "nutriments": {"energyKcal100": 588, "proteins100": 25, "carbohydrates100": null}}
  },
  {
    "id": "a1", "unit": "g", "amount": 999, "type": "dinner",
    "dateTime": "2026-05-15T19:00:00.000",
    "meal": {"name": "Second copy of a1", "nutriments": {"energyKcal100": 100}}
  },
  {
    "id": "", "unit": "g", "amount": 10, "type": "elevenses",
    "dateTime": "2026-05-15T11:00:00.000Z",
    "meal": {"name": "Blank id, unknown type, UTC time"}
  }
]`

const intakeCSV = "ID,Date_Time,type,amount,unit,meal_name,kcal_per_100g,protein_per_100g,carbs_per_100g,fat_per_100g,meal_data_version\n" +
	"c1,2026-05-13T08:15:00.000,lunch,\"120,5\",g,\"Bread, \"\"rye\"\"\",250,9,48,\n" +
	"c2,2026-05-13T12:00:00.000,dinner,200,g,Soup,,,,\n"

func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, body := range files {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func parse(t *testing.T, data []byte) (Export, error) {
	t.Helper()
	return Parse(bytes.NewReader(data), int64(len(data)))
}

func num(v float64) *float64 { return &v }

func eq(a, b *float64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return math.Abs(*a-*b) < 1e-9
}

func TestParseJSONBundle(t *testing.T) {
	data := zipOf(t, map[string]string{
		"user_intake.json":           intakeJSON,
		"user_activity.json":         `[]`,
		"tracked_day_boundary.json":  `{"version": 1, "dayStartOffsetMinutes": 240}`,
		"meal_images/x.jpg":          "\xff\xd8 not really a jpeg",
		"user_intake.csv.not-a-file": "ignored",
	})
	ex, err := parse(t, data)
	if err != nil {
		t.Fatal(err)
	}
	if ex.Format != FormatJSON || ex.DayStartOffsetMinutes != 240 {
		t.Fatalf("format %q, boundary %d", ex.Format, ex.DayStartOffsetMinutes)
	}
	if len(ex.Intakes) != 3 {
		t.Fatalf("got %d intakes, want 3 (the repeated id a1 dropped)", len(ex.Intakes))
	}

	milk := ex.Intakes[0]
	if milk.ID != "a1" || milk.Name != "Whole Milk" || milk.Meal != domain.MealBreakfast || !milk.Floating ||
		!milk.DateTime.Equal(time.Date(2026, 5, 13, 8, 15, 0, 0, time.UTC)) {
		t.Errorf("milk = %+v", milk)
	}
	// 120 g at 61 kcal, 3.2 g protein, 4.8 g carbs, 3.3 g fat per 100 g.
	n := milk.Nutrients()
	if !eq(n.Calories, num(73.2)) || !eq(n.ProteinG, num(3.84)) || !eq(n.CarbsG, num(5.76)) || !eq(n.FatG, num(3.96)) {
		t.Errorf("milk nutrients = %v %v %v %v", *n.Calories, *n.ProteinG, *n.CarbsG, *n.FatG)
	}

	// The app stores a serving amount already converted to grams.
	pb := ex.Intakes[1].Nutrients()
	if !eq(pb.Calories, num(352.8)) || !eq(pb.ProteinG, num(15)) || pb.CarbsG != nil || pb.FatG != nil {
		t.Errorf("peanut butter nutrients = %+v", pb)
	}

	odd := ex.Intakes[2]
	if odd.ID != "" || odd.Meal != "" || odd.Floating || !odd.Nutrients().Empty() {
		t.Errorf("blank-id intake = %+v", odd)
	}
	chicago, _ := time.LoadLocation("America/Chicago")
	if got := odd.LoggedAt(chicago); got.Hour() != 6 || !got.Equal(time.Date(2026, 5, 15, 11, 0, 0, 0, time.UTC)) {
		t.Errorf("UTC time read as %v", got)
	}
	if got := milk.LoggedAt(chicago); got.Hour() != 8 || got.Location() != chicago {
		t.Errorf("floating time read as %v", got)
	}
}

func TestParseCSVBundle(t *testing.T) {
	data := zipOf(t, map[string]string{
		"export/user_intake.csv":          intakeCSV,
		"export/tracked_day_boundary.csv": "day_start_offset_minutes\n90\n",
	})
	ex, err := parse(t, data)
	if err != nil {
		t.Fatal(err)
	}
	if ex.Format != FormatCSV || ex.DayStartOffsetMinutes != 90 || len(ex.Intakes) != 2 {
		t.Fatalf("export = %+v", ex)
	}
	bread := ex.Intakes[0]
	n := bread.Nutrients()
	if bread.Name != `Bread, "rye"` || bread.Amount != 120.5 || bread.Meal != domain.MealLunch ||
		!eq(n.Calories, num(301.25)) || !eq(n.ProteinG, num(10.85)) || !eq(n.CarbsG, num(57.84)) || n.FatG != nil {
		t.Errorf("bread = %+v, nutrients %+v", bread, n)
	}
	if !ex.Intakes[1].Nutrients().Empty() {
		t.Errorf("soup without nutriments = %+v", ex.Intakes[1].Nutrients())
	}
}

func TestParseBareFiles(t *testing.T) {
	ex, err := parse(t, []byte("\xef\xbb\xbf  "+intakeJSON))
	if err != nil || ex.Format != FormatJSON || len(ex.Intakes) != 3 {
		t.Errorf("bare JSON: %+v, %v", ex, err)
	}
	ex, err = parse(t, []byte(intakeCSV))
	if err != nil || ex.Format != FormatCSV || len(ex.Intakes) != 2 {
		t.Errorf("bare CSV: %+v, %v", ex, err)
	}
}

func TestParseBoundaryVersions(t *testing.T) {
	tests := []struct {
		file, body string
		want       int
		wantErr    bool
	}{
		{"tracked_day_boundary.json", `{"version": 2, "dayStartOffsetMinutes": 240}`, 0, false},
		{"tracked_day_boundary.json", `{"version": 1}`, 0, false},
		{"tracked_day_boundary.json", `{"version": 1, "dayStartOffsetMinutes": 1440}`, 0, true},
		{"tracked_day_boundary.csv", "day_start_offset_minutes\n-1\n", 0, true},
		{"tracked_day_boundary.csv", "day_start_offset_minutes\n", 0, false},
	}
	for _, tt := range tests {
		ex, err := parse(t, zipOf(t, map[string]string{"user_intake.json": "[]", tt.file: tt.body}))
		if (err != nil) != tt.wantErr || ex.DayStartOffsetMinutes != tt.want {
			t.Errorf("%s %q: boundary %d, err %v", tt.file, tt.body, ex.DayStartOffsetMinutes, err)
		}
	}
}

func TestParseRejects(t *testing.T) {
	header := "id,date_time,type,amount,unit,kcal_per_100g\n"
	tests := []struct {
		name    string
		data    []byte
		wantErr string
	}{
		{"zip without diary", zipOf(t, map[string]string{"user_activity.json": "[]"}), "no user_intake.json or user_intake.csv"},
		{"not a JSON array", zipOf(t, map[string]string{"user_intake.json": `{"id": "x"}`}), "user_intake.json: not a JSON array"},
		{"JSON without amount", []byte(`[{"id": "x", "dateTime": "2026-05-13T08:00:00.000"}]`), "entry 1: amount is missing"},
		{"JSON bad time", []byte(`[{"id": "x", "amount": 1, "dateTime": "yesterday"}]`), "entry 1: dateTime"},
		{"CSV missing column", []byte("id,date_time,type,amount\n"), "missing column(s) unit"},
		{"some other file", []byte("hello\n"), "expected the OpenNutriTracker export zip"},
		{"CSV NaN", []byte(header + "x,2026-05-13T08:00:00.000,lunch,NaN,g,1\n"), `row 2: amount: "NaN" is not a number`},
		{"CSV Infinity", []byte(header + "x,2026-05-13T08:00:00.000,lunch,1,g,Infinity\n"), "row 2: kcal_per_100g"},
		{"CSV negative", []byte(header + "x,2026-05-13T08:00:00.000,lunch,-5,g,1\n"), "row 2: amount must be"},
		{"CSV broken quoting", []byte(header + "x,\"2026,lunch\n"), "not valid CSV"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parse(t, tt.data)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want it to mention %q", err, tt.wantErr)
			}
		})
	}
}

func TestParseDateTime(t *testing.T) {
	tests := []struct {
		in       string
		want     time.Time
		floating bool
	}{
		{"2026-05-13T08:15:00.000", time.Date(2026, 5, 13, 8, 15, 0, 0, time.UTC), true},
		{"2026-05-13T08:15:00.000123", time.Date(2026, 5, 13, 8, 15, 0, 123000, time.UTC), true},
		{"2026-05-13 08:15:00", time.Date(2026, 5, 13, 8, 15, 0, 0, time.UTC), true},
		{"2026-05-13T08:15", time.Date(2026, 5, 13, 8, 15, 0, 0, time.UTC), true},
		{"2026-05-13", time.Date(2026, 5, 13, 0, 0, 0, 0, time.UTC), true},
		{"2026-05-13T08:15:00.000Z", time.Date(2026, 5, 13, 8, 15, 0, 0, time.UTC), false},
		{"2026-05-13T08:15:00+02:00", time.Date(2026, 5, 13, 6, 15, 0, 0, time.UTC), false},
	}
	for _, tt := range tests {
		got, floating, err := parseDateTime(tt.in)
		if err != nil || !got.Equal(tt.want) || floating != tt.floating {
			t.Errorf("parseDateTime(%q) = %v, %v, %v", tt.in, got, floating, err)
		}
	}
}
