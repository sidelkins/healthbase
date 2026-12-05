// SPDX-License-Identifier: AGPL-3.0-or-later

package service

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/sidelkins/healthbase/internal/db"
	"github.com/sidelkins/healthbase/internal/domain"
	"github.com/sidelkins/healthbase/internal/importers/opennutritracker"
)

// ImportResult is the outcome of a file import.
type ImportResult struct {
	Source                string  `json:"source" doc:"Source the entries are stored under."`
	Format                string  `json:"format" doc:"The kind of file read: json or csv."`
	DayStartOffsetMinutes int     `json:"day_start_offset_minutes" doc:"The app's \"day starts at\" setting, in minutes after midnight, used to assign entries to days. 0 when the file doesn't say."`
	Entries               int     `json:"entries" doc:"Entries in the file. An id repeated in the file counts once (the first entry wins)."`
	From                  *string `json:"from" format:"date" doc:"First day with an entry in the file; null when it has none."`
	To                    *string `json:"to" format:"date" doc:"Last day with an entry in the file; null when it has none."`
	Inserted              int     `json:"inserted" doc:"Entries new to Healthbase."`
	Updated               int     `json:"updated" doc:"Entries edited in the app since they were last imported."`
	Unchanged             int     `json:"unchanged" doc:"Entries already imported as they are; importing the same file again only increases this."`
	Deleted               int     `json:"deleted" doc:"Stored entries from this source that the file no longer holds (only with prune)."`
}

// ImportOpenNutriTracker imports the diary from an OpenNutriTracker export.
// Re-importing a file changes nothing; an entry edited in the app is updated.
// With prune, entries from this source between the file's first and last day
// that the file doesn't hold (deleted in the app) are removed. The import is
// all or nothing.
func (s *Service) ImportOpenNutriTracker(ctx context.Context, r io.ReaderAt, size int64, prune bool) (ImportResult, error) {
	set, err := loadSettings(ctx, s.q)
	if err != nil {
		return ImportResult{}, err
	}
	export, err := opennutritracker.Parse(r, size)
	if err != nil {
		var v domain.Validator
		v.Add("file", err.Error())
		return ImportResult{}, v.Err()
	}

	res := ImportResult{
		Source:                SourceOpenNutriTracker,
		Format:                export.Format,
		DayStartOffsetMinutes: export.DayStartOffsetMinutes,
		Entries:               len(export.Intakes),
	}
	var v domain.Validator
	rows := make([]nutritionRow, len(export.Intakes))
	var from, to domain.Date
	for i, in := range export.Intakes {
		at := in.LoggedAt(set.Location)
		row := nutritionRow{
			loggedAt:   at,
			date:       domain.LogicalDate(at, set.Location, export.DayStartOffsetMinutes),
			name:       truncate(in.Name, maxNutritionNameLen),
			meal:       in.Meal,
			n:          in.Nutrients(),
			externalID: truncate(in.ID, maxExternalIDLen),
		}
		var ev domain.Validator
		row.n.Validate(&ev, "", false)
		var ve *domain.ValidationError
		if errors.As(ev.Err(), &ve) {
			for _, f := range ve.Fields {
				v.Add("file", fmt.Sprintf("entry %d (%q): %s %s", in.Record, in.Name, f.Field, f.Message))
			}
		}
		if from.IsZero() || row.date.Before(from) {
			from = row.date
		}
		if to.IsZero() || row.date.After(to) {
			to = row.date
		}
		rows[i] = row
	}
	if err := v.Err(); err != nil {
		return ImportResult{}, err
	}

	now := s.clock.Now()
	err = s.inTx(ctx, func(q *db.Queries) error {
		items, err := storeNutrition(ctx, q, SourceOpenNutriTracker, rows, now)
		if err != nil {
			return err
		}
		var counts NutritionIngestResult
		for _, it := range items {
			counts.count(it.Status)
		}
		res.Inserted, res.Updated, res.Unchanged = counts.Inserted, counts.Updated, counts.Unchanged
		if !prune || len(rows) == 0 {
			return nil
		}
		keep := make(map[string]bool, len(rows))
		for _, r := range rows {
			keep[r.dedupeKey()] = true
		}
		stored, err := q.ListNutritionKeys(ctx, db.ListNutritionKeysParams{
			Source: SourceOpenNutriTracker, FromDate: from.String(), ToDate: to.String(),
		})
		if err != nil {
			return fmt.Errorf("list imported entries: %w", err)
		}
		for _, st := range stored {
			if keep[st.DedupeKey] {
				continue
			}
			if _, err := q.DeleteNutritionEntry(ctx, st.ID); err != nil {
				return fmt.Errorf("prune nutrition entry: %w", err)
			}
			res.Deleted++
		}
		return nil
	})
	if err != nil {
		return ImportResult{}, err
	}
	if len(rows) > 0 {
		f, t := from.String(), to.String()
		res.From, res.To = &f, &t
	}
	return res, nil
}

// truncate shortens s to at most n bytes without splitting a UTF-8 sequence.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}
