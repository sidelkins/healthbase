// SPDX-License-Identifier: AGPL-3.0-or-later

// Package opennutritracker reads the data export of OpenNutriTracker
// (github.com/simonoppowa/OpenNutriTracker), following the app's
// docs/export-format.md. Only the diary entries (user_intake) and the day
// boundary they are keyed by are read; activities, recipes and goals are not
// part of Healthbase's model.
//
// An intake's amount is already in grams or millilitres (the app converts
// servings and ounces before storing it), and its nutriment values are per
// 100 g, so an intake's energy is amount * energyKcal100 / 100, as in the
// app's IntakeEntity.totalKcal.
package opennutritracker

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/sidelkins/healthbase/internal/domain"
)

// Bundle formats.
const (
	FormatJSON = "json"
	FormatCSV  = "csv"
)

// maxFileSize caps how much of one file is decompressed or read.
const maxFileSize = 64 << 20

// Export is the part of an export Healthbase uses.
type Export struct {
	Format  string
	Intakes []Intake
	// DayStartOffsetMinutes is the app's "day starts at" setting the intakes
	// were keyed by; 0 when the export has no tracked_day_boundary file.
	DayStartOffsetMinutes int
}

// Intake is one diary entry.
type Intake struct {
	ID string // may be empty in hand-made files
	// Meal is the entry's meal slot, or "" when the file holds a value this
	// package doesn't know.
	Meal   domain.Meal
	Amount float64 // grams or millilitres
	Name   string
	// DateTime is when the entry was logged. The app writes local wall-clock
	// time without a zone; then Floating is true and DateTime's location is
	// UTC but means "local".
	DateTime time.Time
	Floating bool
	// Per 100 g of the food; nil when the food has no value.
	Kcal100, Protein100, Carbs100, Fat100 *float64
	// Record is the entry's position in its file (1-based), for messages.
	Record int
}

// Nutrients returns the logged portion's energy and macros, rounded to 2
// decimals. A value the food doesn't have stays nil.
func (in Intake) Nutrients() domain.Nutrients {
	portion := func(per100 *float64) *float64 {
		if per100 == nil {
			return nil
		}
		v := math.Round(in.Amount**per100) / 100 // amount * per100 / 100, rounded to 2 decimals
		return &v
	}
	return domain.Nutrients{
		Calories: portion(in.Kcal100),
		ProteinG: portion(in.Protein100),
		CarbsG:   portion(in.Carbs100),
		FatG:     portion(in.Fat100),
	}
}

// LoggedAt returns the moment the entry was logged, reading a floating
// wall-clock time in loc.
func (in Intake) LoggedAt(loc *time.Location) time.Time {
	if !in.Floating {
		return in.DateTime.In(loc)
	}
	t := in.DateTime
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), loc)
}

// Parse reads an export: the zip the app writes (JSON or CSV bundle), or a
// bare user_intake.json or user_intake.csv. Like the app's own importer, it
// rejects the whole file if any entry doesn't parse. When an id appears more
// than once, the first entry wins, as in the app.
func Parse(r io.ReaderAt, size int64) (Export, error) {
	head := make([]byte, 4)
	if n, _ := r.ReadAt(head, 0); n == 4 && bytes.Equal(head, []byte("PK\x03\x04")) {
		return parseZip(r, size)
	}
	data, err := readAll(io.NewSectionReader(r, 0, size))
	if err != nil {
		return Export{}, err
	}
	if trimmed := bytes.TrimSpace(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))); len(trimmed) > 0 && trimmed[0] == '[' {
		intakes, err := parseIntakeJSON(trimmed)
		return Export{Format: FormatJSON, Intakes: intakes}, wrap("user_intake.json", err)
	}
	intakes, err := parseIntakeCSV(data)
	if errors.Is(err, errNotIntakeCSV) {
		return Export{}, fmt.Errorf("expected the OpenNutriTracker export zip, user_intake.json or user_intake.csv: %w", err)
	}
	return Export{Format: FormatCSV, Intakes: intakes}, wrap("user_intake.csv", err)
}

// errNotIntakeCSV reports a file without user_intake.csv's header.
var errNotIntakeCSV = errors.New("not a user_intake.csv")

func parseZip(r io.ReaderAt, size int64) (Export, error) {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return Export{}, fmt.Errorf("read zip: %w", err)
	}
	files := map[string]*zip.File{}
	for _, f := range zr.File {
		name := strings.ToLower(path.Base(f.Name))
		if _, seen := files[name]; !seen && !f.FileInfo().IsDir() {
			files[name] = f
		}
	}
	read := func(name string) ([]byte, bool, error) {
		f, ok := files[name]
		if !ok {
			return nil, false, nil
		}
		rc, err := f.Open()
		if err != nil {
			return nil, true, fmt.Errorf("%s: %w", name, err)
		}
		defer func() { _ = rc.Close() }()
		data, err := readAll(rc)
		return data, true, wrap(name, err)
	}

	var out Export
	if data, ok, err := read("user_intake.json"); err != nil {
		return Export{}, err
	} else if ok {
		out.Format = FormatJSON
		out.Intakes, err = parseIntakeJSON(data)
		if err != nil {
			return Export{}, wrap("user_intake.json", err)
		}
	} else if data, ok, err := read("user_intake.csv"); err != nil {
		return Export{}, err
	} else if ok {
		out.Format = FormatCSV
		out.Intakes, err = parseIntakeCSV(data)
		if err != nil {
			return Export{}, wrap("user_intake.csv", err)
		}
	} else {
		return Export{}, errors.New("the zip has no user_intake.json or user_intake.csv; is it an OpenNutriTracker export?")
	}

	if data, ok, err := read("tracked_day_boundary.json"); err != nil {
		return Export{}, err
	} else if ok {
		out.DayStartOffsetMinutes, err = parseBoundaryJSON(data)
		return out, wrap("tracked_day_boundary.json", err)
	}
	if data, ok, err := read("tracked_day_boundary.csv"); err != nil {
		return Export{}, err
	} else if ok {
		out.DayStartOffsetMinutes, err = parseBoundaryCSV(data)
		return out, wrap("tracked_day_boundary.csv", err)
	}
	return out, nil
}

func readAll(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxFileSize+1))
	if err != nil {
		return nil, fmt.Errorf("read: %w", err)
	}
	if len(data) > maxFileSize {
		return nil, fmt.Errorf("larger than %d MiB", maxFileSize>>20)
	}
	return data, nil
}

func wrap(file string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", file, err)
}

// jsonIntake is the subset of IntakeDBO's JSON that is read.
type jsonIntake struct {
	ID       string   `json:"id"`
	Amount   *float64 `json:"amount"`
	Type     string   `json:"type"`
	DateTime string   `json:"dateTime"`
	Meal     *struct {
		Name       *string `json:"name"`
		Nutriments *struct {
			EnergyKcal100    *float64 `json:"energyKcal100"`
			Carbohydrates100 *float64 `json:"carbohydrates100"`
			Fat100           *float64 `json:"fat100"`
			Proteins100      *float64 `json:"proteins100"`
		} `json:"nutriments"`
	} `json:"meal"`
}

func parseIntakeJSON(data []byte) ([]Intake, error) {
	var rows []jsonIntake
	if err := json.Unmarshal(data, &rows); err != nil {
		return nil, fmt.Errorf("not a JSON array of intakes: %w", err)
	}
	var b builder
	for i, row := range rows {
		in := Intake{ID: strings.TrimSpace(row.ID), Meal: domain.Meal(row.Type), Record: i + 1}
		if row.Amount == nil {
			return nil, fmt.Errorf("entry %d: amount is missing", in.Record)
		}
		in.Amount = *row.Amount
		var err error
		if in.DateTime, in.Floating, err = parseDateTime(row.DateTime); err != nil {
			return nil, fmt.Errorf("entry %d: dateTime: %w", in.Record, err)
		}
		if m := row.Meal; m != nil {
			if m.Name != nil {
				in.Name = strings.TrimSpace(*m.Name)
			}
			if n := m.Nutriments; n != nil {
				in.Kcal100, in.Protein100, in.Carbs100, in.Fat100 = n.EnergyKcal100, n.Proteins100, n.Carbohydrates100, n.Fat100
			}
		}
		if err := b.add(in, "entry"); err != nil {
			return nil, err
		}
	}
	return b.intakes, nil
}

func parseIntakeCSV(data []byte) ([]Intake, error) {
	rows, err := readCSV(data)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("%w: empty file", errNotIntakeCSV)
	}
	col, err := columns(rows[0], "id", "date_time", "type", "amount", "unit")
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errNotIntakeCSV, err)
	}
	var b builder
	for i, row := range rows[1:] {
		if len(row) == 1 && strings.TrimSpace(row[0]) == "" {
			continue
		}
		rec := i + 1
		in := Intake{
			ID:     strings.TrimSpace(col.get(row, "id")),
			Meal:   domain.Meal(strings.TrimSpace(col.get(row, "type"))),
			Name:   strings.TrimSpace(col.get(row, "meal_name")),
			Record: rec,
		}
		fail := func(field string, err error) error { return fmt.Errorf("row %d: %s: %w", rec+1, field, err) }
		amount, err := parseNumber(col.get(row, "amount"))
		if err != nil {
			return nil, fail("amount", err)
		}
		if amount == nil {
			return nil, fail("amount", errors.New("missing"))
		}
		in.Amount = *amount
		if in.DateTime, in.Floating, err = parseDateTime(col.get(row, "date_time")); err != nil {
			return nil, fail("date_time", err)
		}
		for _, f := range []struct {
			name string
			dst  **float64
		}{
			{"kcal_per_100g", &in.Kcal100},
			{"protein_per_100g", &in.Protein100},
			{"carbs_per_100g", &in.Carbs100},
			{"fat_per_100g", &in.Fat100},
		} {
			if *f.dst, err = parseNumber(col.get(row, f.name)); err != nil {
				return nil, fail(f.name, err)
			}
		}
		if err := b.add(in, "row"); err != nil {
			return nil, err
		}
	}
	return b.intakes, nil
}

// builder collects intakes, dropping repeated ids (the first one wins).
type builder struct {
	intakes []Intake
	seen    map[string]bool
}

func (b *builder) add(in Intake, what string) error {
	ref := fmt.Sprintf("%s %d", what, in.Record)
	if what == "row" {
		ref = fmt.Sprintf("row %d", in.Record+1) // the header is row 1
	}
	if math.IsNaN(in.Amount) || math.IsInf(in.Amount, 0) || in.Amount < 0 {
		return fmt.Errorf("%s: amount must be a number from 0 up", ref)
	}
	for _, v := range []*float64{in.Kcal100, in.Protein100, in.Carbs100, in.Fat100} {
		if v != nil && *v < 0 {
			return fmt.Errorf("%s: nutriment values must not be negative", ref)
		}
	}
	if !in.Meal.Valid() {
		in.Meal = ""
	}
	if in.ID != "" {
		if b.seen[in.ID] {
			return nil
		}
		if b.seen == nil {
			b.seen = map[string]bool{}
		}
		b.seen[in.ID] = true
	}
	b.intakes = append(b.intakes, in)
	return nil
}

func readCSV(data []byte) ([][]string, error) {
	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))))
	r.FieldsPerRecord = -1
	rows, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("not valid CSV: %w", err)
	}
	return rows, nil
}

// columnIndex maps lowercased header names to their position; the app's
// parser is header-driven and case-insensitive.
type columnIndex map[string]int

func columns(header []string, required ...string) (columnIndex, error) {
	col := columnIndex{}
	for i, h := range header {
		col[strings.ToLower(strings.TrimSpace(h))] = i
	}
	var missing []string
	for _, r := range required {
		if _, ok := col[r]; !ok {
			missing = append(missing, r)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("missing column(s) %s", strings.Join(missing, ", "))
	}
	return col, nil
}

func (c columnIndex) get(row []string, name string) string {
	if i, ok := c[name]; ok && i < len(row) {
		return row[i]
	}
	return ""
}

// parseNumber reads a CSV number: empty means nil, and ',' is accepted as the
// decimal mark. Infinity and NaN are rejected, as in the app.
func parseNumber(s string) (*float64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	if !strings.Contains(s, ".") {
		s = strings.Replace(s, ",", ".", 1)
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return nil, fmt.Errorf("%q is not a number", s)
	}
	return &v, nil
}

// parseDateTime reads Dart's DateTime.toIso8601String output: local
// wall-clock time without a zone (floating), or UTC with a trailing Z.
func parseDateTime(s string) (time.Time, bool, error) {
	s = strings.TrimSpace(s)
	if len(s) > 10 && s[10] == ' ' {
		s = s[:10] + "T" + s[11:]
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, false, nil
	}
	for _, layout := range []string{"2006-01-02T15:04:05.999999999", "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
			return t, true, nil
		}
	}
	return time.Time{}, false, fmt.Errorf("%q is not an ISO-8601 date and time", s)
}

func parseBoundaryJSON(data []byte) (int, error) {
	var b struct {
		Version               int  `json:"version"`
		DayStartOffsetMinutes *int `json:"dayStartOffsetMinutes"`
	}
	if err := json.Unmarshal(data, &b); err != nil {
		return 0, fmt.Errorf("not valid JSON: %w", err)
	}
	if b.Version > 1 || b.DayStartOffsetMinutes == nil {
		return 0, nil // a newer version is treated as missing, as in the app
	}
	return checkBoundary(*b.DayStartOffsetMinutes)
}

func parseBoundaryCSV(data []byte) (int, error) {
	rows, err := readCSV(data)
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, nil
	}
	col, err := columns(rows[0], "day_start_offset_minutes")
	if err != nil {
		return 0, err
	}
	if len(rows) < 2 {
		return 0, nil
	}
	v, err := strconv.Atoi(strings.TrimSpace(col.get(rows[1], "day_start_offset_minutes")))
	if err != nil {
		return 0, fmt.Errorf("day_start_offset_minutes: %w", err)
	}
	return checkBoundary(v)
}

func checkBoundary(minutes int) (int, error) {
	if minutes < 0 || minutes > 1439 {
		return 0, fmt.Errorf("dayStartOffsetMinutes %d is outside 0..1439", minutes)
	}
	return minutes, nil
}
