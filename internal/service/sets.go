// SPDX-License-Identifier: AGPL-3.0-or-later

package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/sidelkins/healthbase/internal/db"
	"github.com/sidelkins/healthbase/internal/domain"
)

const (
	maxSetsBatch     = 1000
	maxSetReps       = 1000
	maxSetWeightLb   = 5000
	maxSessionIDLen  = 200
	maxSetsRangeDays = 366
)

// SetInput is one set to store.
type SetInput struct {
	ExternalID  string  `json:"external_id,omitempty" maxLength:"200" doc:"The source's own id for the set. Re-sending a set with the same id updates the stored one. Without ids, re-sending the same batch is recognized by content."`
	PerformedAt string  `json:"performed_at,omitempty" format:"date-time" doc:"When the set was done (RFC 3339). Defaults to now, or to noon of date when only date is given. Week-delta compares sets by this time."`
	Date        string  `json:"date,omitempty" format:"date" doc:"Local day (YYYY-MM-DD). Defaults to performed_at's day in the configured time zone."`
	Exercise    string  `json:"exercise" minLength:"1" maxLength:"100" example:"Barbell Bench Press" doc:"Exercise name or alias, matched ignoring case and extra spaces. An unknown name creates an exercise without muscles (see GET /v1/exercises/unmapped)."`
	Reps        float64 `json:"reps" minimum:"0" maximum:"1000" doc:"Repetitions; a fractional value is rounded."`
	Weight      float64 `json:"weight" minimum:"0" maximum:"5000" doc:"External load in the batch's unit: the bar and plates, or the dumbbell weight as you count it. 0 for bodyweight exercises, which then add no volume."`
	IsWarmup    bool    `json:"is_warmup,omitempty" doc:"Warm-up sets are stored but add no volume."`
	SessionID   string  `json:"session_id,omitempty" maxLength:"200" doc:"Groups the sets of one workout, for your own reference."`
}

// SetsIngest is a batch of sets from one source.
type SetsIngest struct {
	Source string     `json:"source" example:"strong" doc:"Where the sets come from: lowercase letters, digits, '_', '.', '-' (uppercase is lowercased)."`
	Unit   string     `json:"unit,omitempty" enum:"lb,kg" default:"lb" doc:"Unit of every weight in the batch. Stored in lb."`
	Sets   []SetInput `json:"sets" minItems:"1" maxItems:"1000"`
}

// SetIngestItem is the outcome for one input set.
type SetIngestItem struct {
	ID         int64  `json:"id" doc:"Id of the stored set."`
	ExerciseID int64  `json:"exercise_id" doc:"Id of the exercise the set was stored under."`
	Exercise   string `json:"exercise" doc:"Name of the exercise the set was stored under."`
	Status     string `json:"status" enum:"inserted,updated,unchanged" doc:"Whether the set was new, changed or already stored."`
}

// SetsIngestResult is the outcome of a sets ingest.
type SetsIngestResult struct {
	Source            string          `json:"source"`
	Inserted          int             `json:"inserted"`
	Updated           int             `json:"updated"`
	Unchanged         int             `json:"unchanged"`
	Sets              []SetIngestItem `json:"sets" nullable:"false" doc:"One item per input set, in the same order."`
	UnmappedExercises []string        `json:"unmapped_exercises" nullable:"false" doc:"Exercises in this batch without muscles. Their volume counts only towards the all row of week-delta until they are mapped (PUT /v1/exercises/{id}/muscles)."`
}

// setRow is a validated set with its exercise resolved.
type setRow struct {
	performedAt time.Time
	date        domain.Date
	exerciseID  int64
	reps        int64
	weightLb    float64
	warmup      bool
	externalID  string
	sessionID   string
}

func (r setRow) content() string {
	return strings.Join([]string{
		r.date.String(), r.performedAt.UTC().Format(time.RFC3339Nano), strconv.FormatInt(r.exerciseID, 10),
		strconv.FormatInt(r.reps, 10), strconv.FormatFloat(r.weightLb, 'g', -1, 64), strconv.FormatBool(r.warmup), r.sessionID,
	}, "|")
}

// dedupeKeys returns each row's key: its external id, or a hash of its
// content and how many identical sets came before it in the batch, so three
// identical straight sets stay three sets and re-sending the batch adds none.
func dedupeKeys(rows []setRow) []string {
	keys := make([]string, len(rows))
	seen := map[string]int{}
	for i, r := range rows {
		if r.externalID != "" {
			keys[i] = "id:" + r.externalID
			continue
		}
		c := r.content()
		sum := sha256.Sum256([]byte(c + "|" + strconv.Itoa(seen[c])))
		seen[c]++
		keys[i] = "hash:" + hex.EncodeToString(sum[:])
	}
	return keys
}

// IngestSets stores a batch of sets, creating exercises for unknown names.
// It is idempotent: a set with an external_id replaces the stored one with
// that id, and re-sending a batch without ids changes nothing.
func (s *Service) IngestSets(ctx context.Context, in SetsIngest) (SetsIngestResult, error) {
	set, err := loadSettings(ctx, s.q)
	if err != nil {
		return SetsIngestResult{}, err
	}
	now := s.clock.Now()
	today := domain.DateOf(now, set.Location)

	var v domain.Validator
	source, err := domain.NormalizeSource(in.Source)
	if err != nil {
		v.Add("source", err.Error())
	}
	unit := in.Unit
	if unit == "" {
		unit = domain.UnitLb
	}
	v.Check(unit == domain.UnitLb || unit == domain.UnitKg, "unit", "must be lb or kg")
	v.Check(len(in.Sets) >= 1 && len(in.Sets) <= maxSetsBatch, "sets", fmt.Sprintf("must hold 1 to %d sets", maxSetsBatch))
	rows := make([]setRow, len(in.Sets))
	names := make([]string, len(in.Sets))
	for i, st := range in.Sets {
		p := fmt.Sprintf("sets[%d].", i)
		names[i] = strings.Join(strings.Fields(st.Exercise), " ")
		v.Check(names[i] != "", p+"exercise", "must not be empty")
		v.Check(len(names[i]) <= maxExerciseNameLen, p+"exercise", fmt.Sprintf("must be at most %d characters", maxExerciseNameLen))
		v.Check(!math.IsNaN(st.Reps) && st.Reps >= 0 && st.Reps <= maxSetReps, p+"reps", fmt.Sprintf("must be from 0 to %d", maxSetReps))
		weightLb := domain.ToLb(st.Weight, unit)
		v.Check(!math.IsNaN(st.Weight) && st.Weight >= 0 && weightLb <= maxSetWeightLb, p+"weight", fmt.Sprintf("must be from 0 to %d lb", maxSetWeightLb))
		r := setRow{
			reps: int64(math.Round(st.Reps)), weightLb: weightLb, warmup: st.IsWarmup,
			externalID: strings.TrimSpace(st.ExternalID), sessionID: strings.TrimSpace(st.SessionID),
		}
		v.Check(len(r.externalID) <= maxExternalIDLen, p+"external_id", fmt.Sprintf("must be at most %d characters", maxExternalIDLen))
		v.Check(len(r.sessionID) <= maxSessionIDLen, p+"session_id", fmt.Sprintf("must be at most %d characters", maxSessionIDLen))
		r.performedAt, r.date = when(&v, p, st.PerformedAt, st.Date, set.Location, now, today)
		rows[i] = r
	}
	if err := v.Err(); err != nil {
		return SetsIngestResult{}, err
	}

	res := SetsIngestResult{Source: source, Sets: make([]SetIngestItem, len(rows)), UnmappedExercises: []string{}}
	err = s.inTx(ctx, func(q *db.Queries) error {
		idx, err := loadExerciseIndex(ctx, q)
		if err != nil {
			return err
		}
		for i := range rows {
			if rows[i].exerciseID, err = idx.resolve(ctx, q, ExerciseRef{Name: names[i]}, now); err != nil {
				return err
			}
		}
		keys := dedupeKeys(rows)
		for i, r := range rows {
			id, status, err := storeSet(ctx, q, source, keys[i], r, now)
			if err != nil {
				return err
			}
			ex := idx.byID[r.exerciseID]
			res.Sets[i] = SetIngestItem{ID: id, ExerciseID: r.exerciseID, Exercise: ex.Name, Status: status}
			res.count(status)
			if len(idx.muscles[r.exerciseID]) == 0 && !containsString(res.UnmappedExercises, ex.Name) {
				res.UnmappedExercises = append(res.UnmappedExercises, ex.Name)
			}
		}
		return nil
	})
	if err != nil {
		return SetsIngestResult{}, err
	}
	return res, nil
}

func (r *SetsIngestResult) count(status string) {
	switch status {
	case StatusInserted:
		r.Inserted++
	case StatusUpdated:
		r.Updated++
	default:
		r.Unchanged++
	}
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// when resolves an ingested moment and day like nutrition entries do: the
// day defaults to the moment's local day, the moment to noon of the day or now.
func when(v *domain.Validator, prefix, at, date string, loc *time.Location, now time.Time, today domain.Date) (time.Time, domain.Date) {
	var d domain.Date
	if date != "" {
		var err error
		if d, err = domain.ParseDate(date); err != nil {
			v.Add(prefix+"date", err.Error())
		}
	}
	var t time.Time
	switch {
	case at != "":
		var err error
		if t, err = time.Parse(time.RFC3339Nano, at); err != nil {
			v.Add(prefix+"performed_at", "must be an RFC 3339 date and time, such as 2026-12-03T18:30:00-06:00")
		}
	case !d.IsZero():
		t = d.At(12, loc)
	default:
		t = now
	}
	if d.IsZero() && !t.IsZero() {
		d = domain.DateOf(t, loc)
	}
	if !d.IsZero() && d.After(today.AddDays(1)) {
		v.Add(prefix+"date", fmt.Sprintf("%s is in the future (today is %s)", d, today))
	}
	return t, d
}

// storeSet inserts or updates one set by its dedupe key.
func storeSet(ctx context.Context, q *db.Queries, source, key string, r setRow, now time.Time) (int64, string, error) {
	want := db.Set{
		PerformedAt: db.FormatTime(r.performedAt), LocalDate: r.date.String(), ExerciseID: r.exerciseID,
		Reps: r.reps, WeightLb: r.weightLb, IsWarmup: boolInt(r.warmup), SessionID: nullString(r.sessionID),
	}
	got, err := q.GetSetByKey(ctx, db.GetSetByKeyParams{Source: source, DedupeKey: key})
	switch {
	case errNoRows(err):
		id, err := q.InsertSet(ctx, db.InsertSetParams{
			PerformedAt: want.PerformedAt, LocalDate: want.LocalDate, ExerciseID: want.ExerciseID, Reps: want.Reps,
			WeightLb: want.WeightLb, IsWarmup: want.IsWarmup, Source: source, ExternalID: nullString(r.externalID),
			SessionID: want.SessionID, DedupeKey: key, CreatedAt: db.FormatTime(now),
		})
		if err != nil {
			return 0, "", fmt.Errorf("store set: %w", err)
		}
		return id, StatusInserted, nil
	case err != nil:
		return 0, "", fmt.Errorf("look up set: %w", err)
	case got.PerformedAt == want.PerformedAt && got.LocalDate == want.LocalDate && got.ExerciseID == want.ExerciseID &&
		got.Reps == want.Reps && got.WeightLb == want.WeightLb && got.IsWarmup == want.IsWarmup && got.SessionID == want.SessionID:
		return got.ID, StatusUnchanged, nil
	}
	if err := q.UpdateSet(ctx, db.UpdateSetParams{
		PerformedAt: want.PerformedAt, LocalDate: want.LocalDate, ExerciseID: want.ExerciseID, Reps: want.Reps,
		WeightLb: want.WeightLb, IsWarmup: want.IsWarmup, SessionID: want.SessionID, ID: got.ID,
	}); err != nil {
		return 0, "", fmt.Errorf("update set: %w", err)
	}
	return got.ID, StatusUpdated, nil
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// SessionSet is one set of a synced workout.
type SessionSet struct {
	ExternalID string // unique within the source
	// PerformedAt defaults to noon of Date in the configured time zone; Date
	// to PerformedAt's local day. At least one must be set.
	PerformedAt time.Time
	Date        domain.Date
	Exercise    ExerciseRef
	Reps        int64
	WeightLb    float64
	Warmup      bool
}

// Session is one workout from a pull source, with all of its sets.
type Session struct {
	ID   string
	Sets []SessionSet
}

// SessionSync is a pull source's workouts.
type SessionSync struct {
	Source   string
	Sessions []Session
	// Prune removes the stored sessions of this source that are in neither
	// Sessions nor Keep: workouts deleted at the source. Pass every session
	// the source has.
	Prune bool
	// Keep names sessions the source still has but that couldn't be read
	// this time; their stored sets are left as they are.
	Keep []string
}

// SyncResult is the outcome of SyncSessions.
type SyncResult struct {
	Sessions  int
	Inserted  int
	Updated   int
	Unchanged int
	Deleted   int
}

// SyncSessions makes the stored sets of each session exactly the given ones:
// new sets are added, changed ones updated and sets the session no longer has
// removed. It runs in one transaction.
func (s *Service) SyncSessions(ctx context.Context, in SessionSync) (SyncResult, error) {
	source, err := domain.NormalizeSource(in.Source)
	if err != nil {
		return SyncResult{}, err
	}
	set, err := loadSettings(ctx, s.q)
	if err != nil {
		return SyncResult{}, err
	}
	now := s.clock.Now()
	res := SyncResult{Sessions: len(in.Sessions)}
	err = s.inTx(ctx, func(q *db.Queries) error {
		idx, err := loadExerciseIndex(ctx, q)
		if err != nil {
			return err
		}
		keep := map[string]bool{}
		for _, id := range in.Keep {
			keep[id] = true
		}
		for _, sess := range in.Sessions {
			keep[sess.ID] = true
			wanted := map[string]bool{}
			for _, st := range sess.Sets {
				at, day := st.PerformedAt, st.Date
				switch {
				case at.IsZero() && day.IsZero():
					return fmt.Errorf("session %s: set %s has no time or date", sess.ID, st.ExternalID)
				case at.IsZero():
					at = day.At(12, set.Location)
				case day.IsZero():
					day = domain.DateOf(at, set.Location)
				}
				exID, err := idx.resolve(ctx, q, st.Exercise, now)
				if err != nil {
					return err
				}
				key := "id:" + st.ExternalID
				wanted[key] = true
				_, status, err := storeSet(ctx, q, source, key, setRow{
					performedAt: at, date: day, exerciseID: exID, reps: st.Reps,
					weightLb: st.WeightLb, warmup: st.Warmup, externalID: st.ExternalID, sessionID: sess.ID,
				}, now)
				if err != nil {
					return err
				}
				switch status {
				case StatusInserted:
					res.Inserted++
				case StatusUpdated:
					res.Updated++
				default:
					res.Unchanged++
				}
			}
			stored, err := q.ListSessionSetKeys(ctx, db.ListSessionSetKeysParams{Source: source, SessionID: nullString(sess.ID)})
			if err != nil {
				return fmt.Errorf("list session sets: %w", err)
			}
			for _, st := range stored {
				if !wanted[st.DedupeKey] {
					if err := q.DeleteSet(ctx, st.ID); err != nil {
						return fmt.Errorf("delete set: %w", err)
					}
					res.Deleted++
				}
			}
		}
		if !in.Prune {
			return nil
		}
		ids, err := q.ListSourceSessions(ctx, source)
		if err != nil {
			return fmt.Errorf("list sessions: %w", err)
		}
		for _, id := range ids {
			if keep[id.String] {
				continue
			}
			n, err := q.DeleteSessionSets(ctx, db.DeleteSessionSetsParams{Source: source, SessionID: id})
			if err != nil {
				return fmt.Errorf("delete session: %w", err)
			}
			res.Deleted += int(n)
		}
		return nil
	})
	return res, err
}

// SetsQuery selects sets. Empty values use the defaults.
type SetsQuery struct {
	From     string
	To       string
	Exercise string
}

// SetView is a stored set.
type SetView struct {
	ID          int64     `json:"id"`
	PerformedAt time.Time `json:"performed_at" doc:"When the set was done, in the configured time zone."`
	Date        string    `json:"date" format:"date" doc:"Local day the set counts towards."`
	ExerciseID  int64     `json:"exercise_id"`
	Exercise    string    `json:"exercise" doc:"Exercise name."`
	Reps        int64     `json:"reps" doc:"Repetitions."`
	WeightLb    float64   `json:"weight_lb" doc:"External load in lb."`
	IsWarmup    bool      `json:"is_warmup" doc:"Whether it was a warm-up set; warm-ups add no volume."`
	Volume      float64   `json:"volume" doc:"reps * weight_lb, 0 for warm-ups."`
	Source      string    `json:"source" doc:"Where the set came from."`
	SessionID   *string   `json:"session_id" doc:"The workout the set belongs to, when the source gave one; null otherwise."`
}

// SetsRange is the sets of a date range.
type SetsRange struct {
	From        string    `json:"from" format:"date"`
	To          string    `json:"to" format:"date"`
	Exercise    *string   `json:"exercise" doc:"The exercise the sets were filtered by; null for all."`
	Sets        []SetView `json:"sets" nullable:"false" doc:"Oldest first."`
	WorkingSets int       `json:"working_sets" doc:"Sets that are not warm-ups."`
	TotalVolume float64   `json:"total_volume" doc:"Sum of volume in lb, rounded to 1 decimal."`
}

// QuerySets returns the sets of a local date range, optionally for one
// exercise. The default range is the 7 days ending today; at most 366 days.
func (s *Service) QuerySets(ctx context.Context, in SetsQuery) (SetsRange, error) {
	set, err := loadSettings(ctx, s.q)
	if err != nil {
		return SetsRange{}, err
	}
	from, to, err := dateRange(in.From, in.To, domain.DateOf(s.clock.Now(), set.Location), 7, maxSetsRangeDays)
	if err != nil {
		return SetsRange{}, err
	}
	idx, err := loadExerciseIndex(ctx, s.q)
	if err != nil {
		return SetsRange{}, err
	}
	out := SetsRange{From: from.String(), To: to.String(), Sets: []SetView{}}
	filter := int64(0)
	if in.Exercise != "" {
		id, ok := idx.lookup(in.Exercise)
		if !ok {
			return SetsRange{}, fmt.Errorf("%w: no exercise named %q", ErrNotFound, in.Exercise)
		}
		filter = id
		name := idx.byID[id].Name
		out.Exercise = &name
	}
	rows, err := s.q.ListSetsDateRange(ctx, db.ListSetsDateRangeParams{FromDate: from.String(), ToDate: to.String()})
	if err != nil {
		return SetsRange{}, fmt.Errorf("load sets: %w", err)
	}
	var total float64
	for _, r := range rows {
		if filter != 0 && r.ExerciseID != filter {
			continue
		}
		at, err := db.ParseTime(r.PerformedAt)
		if err != nil {
			return SetsRange{}, err
		}
		ls := domain.LiftSet{Reps: r.Reps, WeightLb: r.WeightLb, Warmup: r.IsWarmup == 1}
		v := SetView{
			ID: r.ID, PerformedAt: at.In(set.Location), Date: r.LocalDate, ExerciseID: r.ExerciseID,
			Exercise: idx.byID[r.ExerciseID].Name, Reps: r.Reps, WeightLb: r.WeightLb, IsWarmup: ls.Warmup,
			Volume: round(ls.Volume(), 1), Source: r.Source,
		}
		if r.SessionID.Valid {
			v.SessionID = &r.SessionID.String
		}
		if !ls.Warmup {
			out.WorkingSets++
		}
		total += ls.Volume()
		out.Sets = append(out.Sets, v)
	}
	out.TotalVolume = round(total, 1)
	return out, nil
}
