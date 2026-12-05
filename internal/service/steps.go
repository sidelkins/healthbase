// SPDX-License-Identifier: AGPL-3.0-or-later

package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"strings"

	"github.com/sidelkins/healthbase/internal/db"
	"github.com/sidelkins/healthbase/internal/domain"
)

// Step ingest modes.
const (
	StepsModeTotal = "total"
	StepsModeDelta = "delta"
)

const (
	maxStepsPerDay    = 1_000_000
	maxExternalIDLen  = 200
	maxStepsRangeDays = 366
)

// StepsIngest reports steps for one day from one source.
type StepsIngest struct {
	Date       string  `json:"date,omitempty" format:"date" doc:"Local calendar day (YYYY-MM-DD) the steps belong to. Defaults to today in the configured time zone."`
	Steps      float64 `json:"steps" minimum:"0" maximum:"1000000" doc:"Step count. With mode total, the source's full count for the day; with mode delta, steps to add to it. A fractional value (some clients send 7350.0) is rounded to the nearest whole step."`
	Mode       string  `json:"mode,omitempty" enum:"total,delta" default:"total" doc:"total (default) replaces the source's count for the day and is naturally idempotent. delta adds to it; re-sending the same delta is ignored (see external_id)."`
	Source     string  `json:"source" example:"apple_health" doc:"Where the steps come from: lowercase letters, digits, '_', '.', '-' (uppercase is lowercased)."`
	ExternalID string  `json:"external_id,omitempty" maxLength:"200" doc:"Delta mode only: a unique id for this delta, such as the sample's start time. Without it, two deltas with the same source, date and step count are treated as one re-sent request."`
}

// StepsIngestResult is the outcome of a steps ingest.
type StepsIngestResult struct {
	Date        string `json:"date" format:"date" doc:"Local day the steps were stored for."`
	Source      string `json:"source" doc:"Normalized source name."`
	Mode        string `json:"mode" enum:"total,delta" doc:"total or delta, as applied."`
	SourceSteps int64  `json:"source_steps" doc:"This source's stored count for the day after the ingest."`
	DaySteps    int64  `json:"day_steps" doc:"The day's effective count across all sources (see steps_source_priority)."`
	Duplicate   bool   `json:"duplicate" doc:"True when this delta had already been applied, so nothing changed."`
}

// IngestSteps stores a step count. It is idempotent: total mode overwrites,
// and delta mode remembers which deltas it has applied.
func (s *Service) IngestSteps(ctx context.Context, in StepsIngest) (StepsIngestResult, error) {
	set, err := loadSettings(ctx, s.q)
	if err != nil {
		return StepsIngestResult{}, err
	}
	now := s.clock.Now()
	today := domain.DateOf(now, set.Location)

	var v domain.Validator
	source, err := domain.NormalizeSource(in.Source)
	if err != nil {
		v.Add("source", err.Error())
	}
	date := today
	if in.Date != "" {
		if date, err = domain.ParseDate(in.Date); err != nil {
			v.Add("date", err.Error())
		} else if date.After(today.AddDays(1)) {
			v.Add("date", fmt.Sprintf("%s is in the future (today is %s)", date, today))
		}
	}
	mode := in.Mode
	if mode == "" {
		mode = StepsModeTotal
	}
	v.Check(mode == StepsModeTotal || mode == StepsModeDelta, "mode", "must be total or delta")
	v.Check(in.Steps >= 0 && in.Steps <= maxStepsPerDay, "steps", fmt.Sprintf("must be from 0 to %d", maxStepsPerDay))
	steps := int64(math.Round(in.Steps))
	externalID := strings.TrimSpace(in.ExternalID)
	v.Check(len(externalID) <= maxExternalIDLen, "external_id", fmt.Sprintf("must be at most %d characters", maxExternalIDLen))
	if err := v.Err(); err != nil {
		return StepsIngestResult{}, err
	}

	res := StepsIngestResult{Date: date.String(), Source: source, Mode: mode}
	err = s.inTx(ctx, func(q *db.Queries) error {
		stamp := db.FormatTime(now)
		switch mode {
		case StepsModeTotal:
			if err := q.SetStepsTotal(ctx, db.SetStepsTotalParams{Date: res.Date, Source: source, Steps: steps, UpdatedAt: stamp}); err != nil {
				return fmt.Errorf("store steps: %w", err)
			}
		case StepsModeDelta:
			n, err := q.RecordStepsDelta(ctx, db.RecordStepsDeltaParams{
				Source: source, DedupeKey: deltaKey(externalID, res.Date, steps), Date: res.Date, Steps: steps, ReceivedAt: stamp,
			})
			if err != nil {
				return fmt.Errorf("record steps delta: %w", err)
			}
			if n == 0 {
				res.Duplicate = true
				break
			}
			if err := q.AddStepsDelta(ctx, db.AddStepsDeltaParams{Date: res.Date, Source: source, Steps: steps, UpdatedAt: stamp}); err != nil {
				return fmt.Errorf("add steps: %w", err)
			}
		}

		counts, err := stepsByDay(ctx, q, date, date)
		if err != nil {
			return err
		}
		for _, c := range counts[res.Date] {
			if c.Source == source {
				res.SourceSteps = c.Steps
			}
		}
		res.DaySteps, _ = domain.EffectiveSteps(counts[res.Date], set.StepsSourcePriority)
		return nil
	})
	return res, err
}

func deltaKey(externalID, date string, steps int64) string {
	if externalID != "" {
		return "id:" + externalID
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "%s|%d", date, steps))
	return "hash:" + hex.EncodeToString(sum[:])
}

// stepsByDay returns per-source counts keyed by date.
func stepsByDay(ctx context.Context, q *db.Queries, from, to domain.Date) (map[string][]domain.SourceSteps, error) {
	rows, err := q.ListStepsRange(ctx, db.ListStepsRangeParams{FromDate: from.String(), ToDate: to.String()})
	if err != nil {
		return nil, fmt.Errorf("load steps: %w", err)
	}
	out := map[string][]domain.SourceSteps{}
	for _, r := range rows {
		out[r.Date] = append(out[r.Date], domain.SourceSteps{Source: r.Source, Steps: r.Steps})
	}
	return out, nil
}

// StepsQuery selects a date range. Empty values use the defaults.
type StepsQuery struct {
	From string
	To   string
}

// StepsDay is one day of step data.
type StepsDay struct {
	Date     string           `json:"date" format:"date"`
	Steps    int64            `json:"steps" doc:"Effective step count for the day; 0 when there is no data."`
	Source   *string          `json:"source" doc:"Source the effective count came from; null when there is no data."`
	BySource map[string]int64 `json:"by_source" nullable:"false" doc:"Count reported by each source."`
}

// StepsRange is step data for consecutive days.
type StepsRange struct {
	From         string     `json:"from" format:"date" doc:"First day, inclusive."`
	To           string     `json:"to" format:"date" doc:"Last day, inclusive."`
	Days         []StepsDay `json:"days" nullable:"false" doc:"Every day in the range, oldest first, including days without data."`
	Total        int64      `json:"total" doc:"Sum of the effective daily counts."`
	DailyAverage float64    `json:"daily_average" doc:"total divided by the number of days in the range (days without data count as 0), rounded to 1 decimal. Includes today, which may be incomplete."`
	DaysWithData int        `json:"days_with_data" doc:"Days in the range with any step data."`
}

// QuerySteps returns effective daily steps for a range of local dates. The
// default range is the 7 days ending today; at most 366 days are returned.
func (s *Service) QuerySteps(ctx context.Context, in StepsQuery) (StepsRange, error) {
	set, err := loadSettings(ctx, s.q)
	if err != nil {
		return StepsRange{}, err
	}
	from, to, err := dateRange(in.From, in.To, domain.DateOf(s.clock.Now(), set.Location), 7, maxStepsRangeDays)
	if err != nil {
		return StepsRange{}, err
	}
	counts, err := stepsByDay(ctx, s.q, from, to)
	if err != nil {
		return StepsRange{}, err
	}

	out := StepsRange{From: from.String(), To: to.String(), Days: []StepsDay{}}
	for day := from; !day.After(to); day = day.AddDays(1) {
		key := day.String()
		sd := StepsDay{Date: key, BySource: map[string]int64{}}
		if c := counts[key]; len(c) > 0 {
			steps, src := domain.EffectiveSteps(c, set.StepsSourcePriority)
			sd.Steps, sd.Source = steps, &src
			for _, x := range c {
				sd.BySource[x.Source] = x.Steps
			}
			out.DaysWithData++
		}
		out.Total += sd.Steps
		out.Days = append(out.Days, sd)
	}
	out.DailyAverage = round(float64(out.Total)/float64(len(out.Days)), 1)
	return out, nil
}

// dateRange parses an inclusive from/to range. Missing ends default to a
// range of defaultDays ending today (or ending at to / starting at from).
func dateRange(fromS, toS string, today domain.Date, defaultDays, maxDays int) (domain.Date, domain.Date, error) {
	var v domain.Validator
	parse := func(field, s string) domain.Date {
		if s == "" {
			return domain.Date{}
		}
		d, err := domain.ParseDate(s)
		if err != nil {
			v.Add(field, err.Error())
		}
		return d
	}
	from, to := parse("from", fromS), parse("to", toS)
	if err := v.Err(); err != nil {
		return from, to, err
	}
	switch {
	case from.IsZero() && to.IsZero():
		to = today
		from = to.AddDays(1 - defaultDays)
	case from.IsZero():
		from = to.AddDays(1 - defaultDays)
	case to.IsZero():
		to = from.AddDays(defaultDays - 1)
	}
	switch {
	case to.Before(from):
		v.Add("to", "must not be before from")
	case from.DaysUntil(to)+1 > maxDays:
		v.Add("to", fmt.Sprintf("range is limited to %d days", maxDays))
	}
	return from, to, v.Err()
}

func round(x float64, places int) float64 {
	p := math.Pow(10, float64(places))
	return math.Round(x*p) / p
}
