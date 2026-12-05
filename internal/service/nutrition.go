// SPDX-License-Identifier: AGPL-3.0-or-later

package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/sidelkins/healthbase/internal/db"
	"github.com/sidelkins/healthbase/internal/domain"
)

// Nutrition sources Healthbase itself names.
const (
	SourceQuickAdd         = "quick_add"
	SourceOpenNutriTracker = "opennutritracker"
)

const (
	maxNutritionBatch     = 1000
	maxNutritionNameLen   = 200
	maxNutritionRangeDays = 366
)

// Statuses of a stored nutrition entry.
const (
	StatusInserted  = "inserted"
	StatusUpdated   = "updated"
	StatusUnchanged = "unchanged"
)

// Nutrition query groupings.
const (
	GroupDay   = "day"
	GroupEntry = "entry"
)

// NutritionEntryInput is one food or meal to store.
type NutritionEntryInput struct {
	ExternalID string   `json:"external_id,omitempty" maxLength:"200" doc:"The source's own id for the entry. Re-sending an entry with the same id updates the stored one. Without an id, an entry identical to a stored one (same day, minute, name, meal and values) is ignored."`
	LoggedAt   string   `json:"logged_at,omitempty" format:"date-time" doc:"When it was eaten (RFC 3339, for example 2026-12-03T12:30:00-06:00). Defaults to now, or to noon of date when only date is given."`
	Date       string   `json:"date,omitempty" format:"date" doc:"Local day (YYYY-MM-DD) the entry counts towards. Defaults to logged_at's day in the configured time zone."`
	Name       string   `json:"name,omitempty" maxLength:"200" example:"Greek yogurt"`
	Meal       string   `json:"meal,omitempty" enum:"breakfast,lunch,dinner,snack"`
	Calories   *float64 `json:"calories,omitempty" minimum:"0" maximum:"20000" doc:"Energy in kcal."`
	ProteinG   *float64 `json:"protein_g,omitempty" minimum:"0" maximum:"2000" doc:"Protein in grams."`
	CarbsG     *float64 `json:"carbs_g,omitempty" minimum:"0" maximum:"2000" doc:"Carbohydrates in grams."`
	FatG       *float64 `json:"fat_g,omitempty" minimum:"0" maximum:"2000" doc:"Fat in grams."`
}

// NutritionIngest is a batch of entries from one source.
type NutritionIngest struct {
	Source  string                `json:"source" example:"cronometer" doc:"Where the entries come from: lowercase letters, digits, '_', '.', '-' (uppercase is lowercased)."`
	Entries []NutritionEntryInput `json:"entries" minItems:"1" maxItems:"1000" doc:"Each entry needs at least one of calories, protein_g, carbs_g or fat_g."`
}

// NutritionIngestItem is the outcome for one input entry.
type NutritionIngestItem struct {
	ID     int64  `json:"id" doc:"Id of the stored entry."`
	Date   string `json:"date" format:"date" doc:"Local day the entry counts towards."`
	Status string `json:"status" enum:"inserted,updated,unchanged" doc:"unchanged means the entry was already stored as sent."`
}

// NutritionIngestResult is the outcome of a nutrition ingest.
type NutritionIngestResult struct {
	Source    string                `json:"source"`
	Inserted  int                   `json:"inserted"`
	Updated   int                   `json:"updated"`
	Unchanged int                   `json:"unchanged"`
	Entries   []NutritionIngestItem `json:"entries" nullable:"false" doc:"One item per input entry, in the same order."`
}

// NutritionQuickAdd logs one food or meal eaten now.
type NutritionQuickAdd struct {
	Name       string   `json:"name,omitempty" maxLength:"200" example:"Protein shake"`
	Meal       string   `json:"meal,omitempty" enum:"breakfast,lunch,dinner,snack"`
	Calories   *float64 `json:"calories,omitempty" minimum:"0" maximum:"20000" doc:"Energy in kcal."`
	ProteinG   *float64 `json:"protein_g,omitempty" minimum:"0" maximum:"2000" doc:"Protein in grams."`
	CarbsG     *float64 `json:"carbs_g,omitempty" minimum:"0" maximum:"2000" doc:"Carbohydrates in grams."`
	FatG       *float64 `json:"fat_g,omitempty" minimum:"0" maximum:"2000" doc:"Fat in grams."`
	Source     string   `json:"source,omitempty" default:"quick_add" doc:"Defaults to quick_add."`
	ExternalID string   `json:"external_id,omitempty" maxLength:"200" doc:"Optional id that makes retries safe: a second request with the same id doesn't log the food twice. Without it, an identical request in the same minute is ignored."`
}

// NutritionEntry is a stored food or meal.
type NutritionEntry struct {
	ID         int64     `json:"id"`
	LoggedAt   time.Time `json:"logged_at" doc:"When it was eaten, in the configured time zone."`
	Date       string    `json:"date" format:"date" doc:"Local day the entry counts towards."`
	Name       *string   `json:"name"`
	Meal       *string   `json:"meal" doc:"breakfast, lunch, dinner or snack; null when not given."`
	Calories   *float64  `json:"calories" doc:"kcal; null when the source didn't report it."`
	ProteinG   *float64  `json:"protein_g" doc:"Grams; null when the source didn't report it."`
	CarbsG     *float64  `json:"carbs_g" doc:"Grams; null when the source didn't report it."`
	FatG       *float64  `json:"fat_g" doc:"Grams; null when the source didn't report it."`
	Source     string    `json:"source" doc:"Where the entry came from, such as quick_add or opennutritracker."`
	ExternalID *string   `json:"external_id" doc:"The source's own id for the entry; null when it gave none."`
}

// Macros are summed energy (kcal) and macronutrients (g).
type Macros struct {
	Calories float64 `json:"calories" doc:"kcal, rounded to 1 decimal."`
	ProteinG float64 `json:"protein_g" doc:"Grams, rounded to 1 decimal."`
	CarbsG   float64 `json:"carbs_g" doc:"Grams, rounded to 1 decimal."`
	FatG     float64 `json:"fat_g" doc:"Grams, rounded to 1 decimal."`
}

// NutritionDay is one day's nutrition. Values a source did not report count
// as 0.
type NutritionDay struct {
	Date       string `json:"date" format:"date" doc:"Local day."`
	EntryCount int    `json:"entry_count" doc:"Entries logged that day."`
	Macros
	Entries []NutritionEntry `json:"entries,omitempty" doc:"The day's entries, oldest first; only with group=entry."`
}

// NutritionQuickAddResult is the outcome of a quick add.
type NutritionQuickAddResult struct {
	Status string         `json:"status" enum:"inserted,unchanged" doc:"unchanged when this exact request was already logged (a retry), so nothing was added."`
	Entry  NutritionEntry `json:"entry"`
	Day    NutritionDay   `json:"day" doc:"The entry's day after the add."`
}

// NutritionQuery selects a date range and grouping. Empty values use the
// defaults.
type NutritionQuery struct {
	From  string
	To    string
	Group string
}

// NutritionRange is nutrition for consecutive days.
type NutritionRange struct {
	From         string         `json:"from" format:"date" doc:"First day, inclusive."`
	To           string         `json:"to" format:"date" doc:"Last day, inclusive."`
	Group        string         `json:"group" enum:"day,entry" doc:"day or entry, as requested."`
	Days         []NutritionDay `json:"days" nullable:"false" doc:"Every day in the range, oldest first, including days without entries."`
	Total        Macros         `json:"total"`
	DaysWithData int            `json:"days_with_data" doc:"Days with at least one entry."`
	DailyAverage Macros         `json:"daily_average" doc:"total divided by days_with_data (days without entries are usually days nothing was logged, not days nothing was eaten); all 0 when no day has data."`
}

// nutritionRow is a validated entry ready to store.
type nutritionRow struct {
	loggedAt   time.Time
	date       domain.Date
	name       string
	meal       domain.Meal
	n          domain.Nutrients
	externalID string
}

// dedupeKey identifies the entry within its source: its external id, or a
// hash of its content with the time truncated to the minute, so a retried
// request with a server-assigned time is still recognized.
func (r nutritionRow) dedupeKey() string {
	if r.externalID != "" {
		return "id:" + r.externalID
	}
	f := func(x *float64) string {
		if x == nil {
			return ""
		}
		return strconv.FormatFloat(*x, 'g', -1, 64)
	}
	content := strings.Join([]string{
		r.date.String(), r.loggedAt.UTC().Truncate(time.Minute).Format(time.RFC3339), string(r.meal), r.name,
		f(r.n.Calories), f(r.n.ProteinG), f(r.n.CarbsG), f(r.n.FatG),
	}, "|")
	sum := sha256.Sum256([]byte(content))
	return "hash:" + hex.EncodeToString(sum[:])
}

// IngestNutrition stores a batch of entries. It is idempotent: an entry with
// an external_id replaces the stored one with that id, and an identical entry
// without one is stored once.
func (s *Service) IngestNutrition(ctx context.Context, in NutritionIngest) (NutritionIngestResult, error) {
	set, err := loadSettings(ctx, s.q)
	if err != nil {
		return NutritionIngestResult{}, err
	}
	now := s.clock.Now()
	today := domain.DateOf(now, set.Location)

	var v domain.Validator
	source, err := domain.NormalizeSource(in.Source)
	if err != nil {
		v.Add("source", err.Error())
	}
	v.Check(len(in.Entries) >= 1 && len(in.Entries) <= maxNutritionBatch, "entries", fmt.Sprintf("must hold 1 to %d entries", maxNutritionBatch))
	rows := make([]nutritionRow, len(in.Entries))
	for i, e := range in.Entries {
		rows[i] = nutritionInput(&v, fmt.Sprintf("entries[%d].", i), e, set.Location, now, today)
	}
	if err := v.Err(); err != nil {
		return NutritionIngestResult{}, err
	}

	res := NutritionIngestResult{Source: source}
	err = s.inTx(ctx, func(q *db.Queries) error {
		res.Entries, err = storeNutrition(ctx, q, source, rows, now)
		return err
	})
	if err != nil {
		return NutritionIngestResult{}, err
	}
	for _, it := range res.Entries {
		res.count(it.Status)
	}
	return res, nil
}

func (r *NutritionIngestResult) count(status string) {
	switch status {
	case StatusInserted:
		r.Inserted++
	case StatusUpdated:
		r.Updated++
	default:
		r.Unchanged++
	}
}

// nutritionInput validates one API entry and resolves its time and day.
func nutritionInput(v *domain.Validator, prefix string, e NutritionEntryInput, loc *time.Location, now time.Time, today domain.Date) nutritionRow {
	r := nutritionRow{
		name:       strings.TrimSpace(e.Name),
		meal:       domain.Meal(e.Meal),
		n:          domain.Nutrients{Calories: e.Calories, ProteinG: e.ProteinG, CarbsG: e.CarbsG, FatG: e.FatG},
		externalID: strings.TrimSpace(e.ExternalID),
	}
	v.Check(len(r.name) <= maxNutritionNameLen, prefix+"name", fmt.Sprintf("must be at most %d characters", maxNutritionNameLen))
	v.Check(r.meal == "" || r.meal.Valid(), prefix+"meal", "must be breakfast, lunch, dinner or snack")
	v.Check(len(r.externalID) <= maxExternalIDLen, prefix+"external_id", fmt.Sprintf("must be at most %d characters", maxExternalIDLen))
	r.n.Validate(v, prefix, true)

	if e.Date != "" {
		d, err := domain.ParseDate(e.Date)
		if err != nil {
			v.Add(prefix+"date", err.Error())
		}
		r.date = d
	}
	switch {
	case e.LoggedAt != "":
		t, err := time.Parse(time.RFC3339Nano, e.LoggedAt)
		if err != nil {
			v.Add(prefix+"logged_at", "must be an RFC 3339 date and time, such as 2026-12-03T12:30:00-06:00")
		}
		r.loggedAt = t
	case !r.date.IsZero():
		r.loggedAt = r.date.At(12, loc)
	default:
		r.loggedAt = now
	}
	if r.date.IsZero() && !r.loggedAt.IsZero() {
		r.date = domain.DateOf(r.loggedAt, loc)
	}
	if !r.date.IsZero() && r.date.After(today.AddDays(1)) {
		v.Add(prefix+"date", fmt.Sprintf("%s is in the future (today is %s)", r.date, today))
	}
	return r
}

// storeNutrition inserts or updates rows in order and reports each outcome.
func storeNutrition(ctx context.Context, q *db.Queries, source string, rows []nutritionRow, now time.Time) ([]NutritionIngestItem, error) {
	stamp := db.FormatTime(now)
	out := make([]NutritionIngestItem, len(rows))
	for i, r := range rows {
		key := r.dedupeKey()
		item := NutritionIngestItem{Date: r.date.String()}
		want := db.NutritionEntry{
			LoggedAt:  db.FormatTime(r.loggedAt),
			LocalDate: r.date.String(),
			Name:      nullString(r.name),
			Meal:      nullString(string(r.meal)),
			Calories:  nullFloat(r.n.Calories),
			ProteinG:  nullFloat(r.n.ProteinG),
			CarbsG:    nullFloat(r.n.CarbsG),
			FatG:      nullFloat(r.n.FatG),
		}
		got, err := q.GetNutritionEntryByKey(ctx, db.GetNutritionEntryByKeyParams{Source: source, DedupeKey: key})
		switch {
		case errors.Is(err, sql.ErrNoRows):
			item.ID, err = q.InsertNutritionEntry(ctx, db.InsertNutritionEntryParams{
				LoggedAt: want.LoggedAt, LocalDate: want.LocalDate, Name: want.Name, Meal: want.Meal,
				Calories: want.Calories, ProteinG: want.ProteinG, CarbsG: want.CarbsG, FatG: want.FatG,
				Source: source, ExternalID: nullString(r.externalID), DedupeKey: key, CreatedAt: stamp, UpdatedAt: stamp,
			})
			if err != nil {
				return nil, fmt.Errorf("store nutrition entry: %w", err)
			}
			item.Status = StatusInserted
		case err != nil:
			return nil, fmt.Errorf("look up nutrition entry: %w", err)
		case sameNutrition(got, want):
			item.ID, item.Status = got.ID, StatusUnchanged
		default:
			if err := q.UpdateNutritionEntry(ctx, db.UpdateNutritionEntryParams{
				LoggedAt: want.LoggedAt, LocalDate: want.LocalDate, Name: want.Name, Meal: want.Meal,
				Calories: want.Calories, ProteinG: want.ProteinG, CarbsG: want.CarbsG, FatG: want.FatG,
				UpdatedAt: stamp, ID: got.ID,
			}); err != nil {
				return nil, fmt.Errorf("update nutrition entry: %w", err)
			}
			item.ID, item.Status = got.ID, StatusUpdated
		}
		out[i] = item
	}
	return out, nil
}

func sameNutrition(a, b db.NutritionEntry) bool {
	return a.LoggedAt == b.LoggedAt && a.LocalDate == b.LocalDate && a.Name == b.Name && a.Meal == b.Meal &&
		a.Calories == b.Calories && a.ProteinG == b.ProteinG && a.CarbsG == b.CarbsG && a.FatG == b.FatG
}

func nullString(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

func nullFloat(x *float64) sql.NullFloat64 {
	if x == nil {
		return sql.NullFloat64{}
	}
	return sql.NullFloat64{Float64: *x, Valid: true}
}

// QuickAddNutrition logs one food or meal at the current time and returns it
// with the day's new totals.
func (s *Service) QuickAddNutrition(ctx context.Context, in NutritionQuickAdd) (NutritionQuickAddResult, error) {
	set, err := loadSettings(ctx, s.q)
	if err != nil {
		return NutritionQuickAddResult{}, err
	}
	now := s.clock.Now()
	today := domain.DateOf(now, set.Location)

	var v domain.Validator
	src := in.Source
	if strings.TrimSpace(src) == "" {
		src = SourceQuickAdd
	}
	source, err := domain.NormalizeSource(src)
	if err != nil {
		v.Add("source", err.Error())
	}
	row := nutritionInput(&v, "", NutritionEntryInput{
		ExternalID: in.ExternalID, Name: in.Name, Meal: in.Meal,
		Calories: in.Calories, ProteinG: in.ProteinG, CarbsG: in.CarbsG, FatG: in.FatG,
	}, set.Location, now, today)
	if err := v.Err(); err != nil {
		return NutritionQuickAddResult{}, err
	}

	var res NutritionQuickAddResult
	err = s.inTx(ctx, func(q *db.Queries) error {
		items, err := storeNutrition(ctx, q, source, []nutritionRow{row}, now)
		if err != nil {
			return err
		}
		res.Status = items[0].Status
		if res.Status == StatusUpdated {
			res.Status = StatusUnchanged // only reachable with a reused external_id
		}
		days, err := nutritionDays(ctx, q, row.date, row.date, set.Location, true)
		if err != nil {
			return err
		}
		res.Day = days[0]
		for _, e := range res.Day.Entries {
			if e.ID == items[0].ID {
				res.Entry = e
			}
		}
		res.Day.Entries = nil
		return nil
	})
	return res, err
}

// QueryNutrition returns nutrition per local day for a date range: totals per
// day, plus each day's entries with group=entry. The default range is the 7
// days ending today; at most 366 days are returned.
func (s *Service) QueryNutrition(ctx context.Context, in NutritionQuery) (NutritionRange, error) {
	set, err := loadSettings(ctx, s.q)
	if err != nil {
		return NutritionRange{}, err
	}
	group := in.Group
	if group == "" {
		group = GroupDay
	}
	from, to, err := dateRange(in.From, in.To, domain.DateOf(s.clock.Now(), set.Location), 7, maxNutritionRangeDays)
	if group != GroupDay && group != GroupEntry {
		bad := domain.FieldError{Field: "group", Message: "must be day or entry"}
		var ve *domain.ValidationError
		if errors.As(err, &ve) {
			ve.Fields = append(ve.Fields, bad)
		} else {
			err = &domain.ValidationError{Fields: []domain.FieldError{bad}}
		}
	}
	if err != nil {
		return NutritionRange{}, err
	}
	days, err := nutritionDays(ctx, s.q, from, to, set.Location, group == GroupEntry)
	if err != nil {
		return NutritionRange{}, err
	}
	out := NutritionRange{From: from.String(), To: to.String(), Group: group, Days: days}
	var total domain.NutritionTotals
	for _, d := range days {
		if d.EntryCount > 0 {
			out.DaysWithData++
		}
		total.Calories += d.Calories
		total.ProteinG += d.ProteinG
		total.CarbsG += d.CarbsG
		total.FatG += d.FatG
	}
	out.Total = macros(total)
	if out.DaysWithData > 0 {
		n := float64(out.DaysWithData)
		out.DailyAverage = macros(domain.NutritionTotals{
			Calories: total.Calories / n, ProteinG: total.ProteinG / n, CarbsG: total.CarbsG / n, FatG: total.FatG / n,
		})
	}
	return out, nil
}

// nutritionDays loads every day from from to to with its totals and, with
// withEntries, its entries.
func nutritionDays(ctx context.Context, q *db.Queries, from, to domain.Date, loc *time.Location, withEntries bool) ([]NutritionDay, error) {
	rows, err := q.ListNutritionRange(ctx, db.ListNutritionRangeParams{FromDate: from.String(), ToDate: to.String()})
	if err != nil {
		return nil, fmt.Errorf("load nutrition: %w", err)
	}
	byDay := map[string][]db.NutritionEntry{}
	for _, r := range rows {
		byDay[r.LocalDate] = append(byDay[r.LocalDate], r)
	}
	days := []NutritionDay{}
	for day := from; !day.After(to); day = day.AddDays(1) {
		key := day.String()
		var t domain.NutritionTotals
		nd := NutritionDay{Date: key}
		for _, r := range byDay[key] {
			e, err := nutritionEntry(r, loc)
			if err != nil {
				return nil, err
			}
			t.Add(domain.Nutrients{Calories: e.Calories, ProteinG: e.ProteinG, CarbsG: e.CarbsG, FatG: e.FatG})
			if withEntries {
				nd.Entries = append(nd.Entries, e)
			}
		}
		nd.EntryCount, nd.Macros = t.Entries, macros(t)
		days = append(days, nd)
	}
	return days, nil
}

func macros(t domain.NutritionTotals) Macros {
	return Macros{Calories: round(t.Calories, 1), ProteinG: round(t.ProteinG, 1), CarbsG: round(t.CarbsG, 1), FatG: round(t.FatG, 1)}
}

func nutritionEntry(r db.NutritionEntry, loc *time.Location) (NutritionEntry, error) {
	at, err := db.ParseTime(r.LoggedAt)
	if err != nil {
		return NutritionEntry{}, fmt.Errorf("nutrition entry %d: %w", r.ID, err)
	}
	str := func(s sql.NullString) *string {
		if !s.Valid {
			return nil
		}
		return &s.String
	}
	num := func(f sql.NullFloat64) *float64 {
		if !f.Valid {
			return nil
		}
		return &f.Float64
	}
	return NutritionEntry{
		ID: r.ID, LoggedAt: at.In(loc), Date: r.LocalDate, Name: str(r.Name), Meal: str(r.Meal),
		Calories: num(r.Calories), ProteinG: num(r.ProteinG), CarbsG: num(r.CarbsG), FatG: num(r.FatG),
		Source: r.Source, ExternalID: str(r.ExternalID),
	}, nil
}

// DeleteNutritionEntry removes one entry, for example a mistaken quick add.
func (s *Service) DeleteNutritionEntry(ctx context.Context, id int64) error {
	n, err := s.q.DeleteNutritionEntry(ctx, id)
	if err != nil {
		return fmt.Errorf("delete nutrition entry: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("%w: no nutrition entry with id %d", ErrNotFound, id)
	}
	return nil
}
