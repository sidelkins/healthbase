// SPDX-License-Identifier: AGPL-3.0-or-later

package opengym

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/sidelkins/healthbase/internal/domain"
	"github.com/sidelkins/healthbase/internal/service"
)

// The shapes below follow what openGym's frontend and MCP server read from
// the profile document (frontend/src/lib/workout-model.js, history.js,
// muscles.js, dumbbells.js); the OpenAPI spec leaves `state` untyped. Values
// are read as leniently as openGym reads them (Number(x) || 0).

// State is the part of the profile document the adapter reads.
type State struct {
	Unit     flexString                 `json:"unit"` // "kg" (default) or "lb": every stored weight is in it
	Workouts []json.RawMessage          `json:"workouts"`
	CustomEx []json.RawMessage          `json:"customEx"`
	ExMerged map[string]json.RawMessage `json:"exMerged"`
}

type workout struct {
	ID      flexString        `json:"id"`
	D       flexString        `json:"d"`     // local calendar day, YYYY-MM-DD
	Start   json.RawMessage   `json:"start"` // epoch ms
	Entries []json.RawMessage `json:"entries"`
}

type entry struct {
	ID     flexString        `json:"id"`
	Target json.RawMessage   `json:"target"`
	Sets   []json.RawMessage `json:"sets"`
	exerciseMeta
}

type setRow struct {
	Done   json.RawMessage `json:"done"`
	W      num             `json:"w"`
	R      num             `json:"r"`
	Phase  json.RawMessage `json:"phase"`
	Warmup json.RawMessage `json:"warmup"`
	Type   json.RawMessage `json:"type"`
	Drops  json.RawMessage `json:"drops"`
	Sides  *struct {
		L *setRow `json:"L"`
		R *setRow `json:"R"`
	} `json:"sides"`
}

// exerciseMeta is what a custom exercise, or the snapshot a finished workout
// entry keeps of one, says about its name and muscles.
type exerciseMeta struct {
	N                flexString     `json:"n"`
	BP               flexString     `json:"bp"`
	TG               flexString     `json:"tg"`
	MG               flexString     `json:"mg"`
	SM               flexList       `json:"sm"`
	Primaries        *flexList      `json:"primaries"`
	PrimaryMuscles   *flexList      `json:"primaryMuscles"`
	Primary          *flexList      `json:"primary"`
	Secondaries      *flexList      `json:"secondaries"`
	SecondaryMuscles *flexList      `json:"secondaryMuscles"`
	Secondary        *flexList      `json:"secondary"`
	MuscleGroups     *flexList      `json:"muscleGroups"`
	Muscles          *flexList      `json:"muscles"`
	TargetMuscles    *flexList      `json:"targetMuscles"`
	MuscleWeights    map[string]num `json:"muscleWeights"`
	MuscleSnapshot   *exerciseMeta  `json:"muscleSnapshot"`
}

func firstList(ls ...*flexList) []string {
	for _, l := range ls {
		if l != nil {
			return *l
		}
	}
	return nil
}

func (m *exerciseMeta) hasMuscleData() bool {
	return m.Primaries != nil || m.PrimaryMuscles != nil || m.Primary != nil || m.Secondaries != nil ||
		m.SecondaryMuscles != nil || m.Secondary != nil || m.MuscleGroups != nil || m.Muscles != nil ||
		m.TargetMuscles != nil || m.MuscleWeights != nil || m.TG != "" || m.MG != "" || len(m.SM) > 0
}

// muscles resolves the muscles in openGym's order of precedence: explicit
// primary/secondary lists, muscle groups, weights, target and secondary
// muscles, then a body part that is a single muscle group.
func (m *exerciseMeta) muscles() []domain.MuscleRole {
	if m == nil {
		return nil
	}
	if !m.hasMuscleData() && m.MuscleSnapshot != nil {
		return m.MuscleSnapshot.muscles()
	}
	if p, s := firstList(m.Primaries, m.PrimaryMuscles, m.Primary), firstList(m.Secondaries, m.SecondaryMuscles, m.Secondary); len(p)+len(s) > 0 {
		if out := musclesOf(p, s); out != nil {
			return out
		}
	}
	if g := firstList(m.MuscleGroups, m.Muscles, m.TargetMuscles); len(g) > 0 {
		if out := musclesOf(g, nil); out != nil {
			return out
		}
	}
	if len(m.MuscleWeights) > 0 {
		if out := musclesOfWeights(m.MuscleWeights); out != nil {
			return out
		}
	}
	if m.TG != "" {
		if out := musclesOf([]string{string(m.TG)}, append([]string{string(m.MG)}, m.SM...)); out != nil {
			return out
		}
	}
	if g, ok := bodyPartMuscle[strings.ToLower(strings.TrimSpace(string(m.BP)))]; ok {
		return []domain.MuscleRole{{Muscle: g, Role: domain.RolePrimary}}
	}
	return nil
}

// musclesOfWeights reads openGym's 0-1 muscle weights: the most-weighted
// muscles are primary, the rest above 0 secondary.
func musclesOfWeights(w map[string]num) []domain.MuscleRole {
	top := 0.0
	for _, v := range w {
		top = math.Max(top, float64(v))
	}
	if top <= 0 {
		return nil
	}
	var p, s []string
	for name, v := range w {
		switch {
		case float64(v) >= top:
			p = append(p, name)
		case v > 0:
			s = append(s, name)
		}
	}
	sortStrings(p)
	sortStrings(s)
	return musclesOf(p, s)
}

// modeFields are the keys openGym infers a set's logging mode from.
type modeFields struct {
	Mode, Unit, Min, Speed, Sec, Seconds, DurationSec, M, R, Reps, ActualReps json.RawMessage
}

func (f *modeFields) UnmarshalJSON(b []byte) error {
	var raw map[string]json.RawMessage
	if json.Unmarshal(b, &raw) != nil {
		return nil // not an object: no mode information
	}
	*f = modeFields{
		Mode: raw["mode"], Unit: raw["unit"], Min: raw["min"], Speed: raw["speed"], Sec: raw["sec"],
		Seconds: raw["seconds"], DurationSec: raw["durationSec"], M: raw["m"], R: raw["r"],
		Reps: raw["reps"], ActualReps: raw["actualReps"],
	}
	return nil
}

func present(v json.RawMessage) bool { return len(v) > 0 && !bytes.Equal(v, []byte("null")) }

func jsonString(v json.RawMessage) string {
	var s string
	if json.Unmarshal(v, &s) != nil {
		return ""
	}
	return s
}

const (
	modeReps   = "reps"
	modeTime   = "time"
	modeCardio = "cardio"
	modeDist   = "distance"
)

func explicitMode(f modeFields) string {
	switch t := strings.ToLower(strings.TrimSpace(jsonString(f.Mode))); t {
	case modeReps, modeTime, modeCardio, modeDist:
		return t
	}
	switch strings.ToLower(strings.TrimSpace(jsonString(f.Unit))) {
	case "rep", "reps", "repetition", "repetitions":
		return modeReps
	case "sec", "secs", "second", "seconds":
		return modeTime
	case "min", "mins", "minute", "minutes":
		return modeCardio
	}
	return ""
}

func inferredMode(f modeFields) string {
	switch {
	case explicitMode(f) != "":
		return explicitMode(f)
	case strings.ToLower(strings.TrimSpace(jsonString(f.Mode))) == "amrap":
		return modeReps
	case present(f.Min) || present(f.Speed):
		return modeCardio
	case present(f.Sec) || present(f.Seconds) || present(f.DurationSec):
		return modeTime
	case present(f.M) && !present(f.R):
		return modeDist
	case present(f.R) || present(f.Reps) || present(f.ActualReps):
		return modeReps
	}
	return ""
}

// modeForSet is workout-model.js modeForSet: the row's own mode, else the
// entry's target, else what the row carries.
func modeForSet(set, target modeFields) string {
	for _, m := range []string{explicitMode(set), inferredMode(target), inferredMode(set)} {
		if m != "" {
			return m
		}
	}
	return modeReps
}

func isTrue(v json.RawMessage) bool { return bytes.Equal(bytes.TrimSpace(v), []byte("true")) }

// truthy is JavaScript's !!v for a JSON value.
func truthy(v json.RawMessage) bool {
	switch s := string(bytes.TrimSpace(v)); s {
	case "", "null", "false", "0", `""`:
		return false
	default:
		return s != "-0"
	}
}

func (s *setRow) warmup() bool {
	if present(s.Phase) && !bytes.Equal(s.Phase, []byte(`""`)) {
		switch strings.ToLower(strings.TrimSpace(jsonString(s.Phase))) {
		case "warmup", "warm-up", "warm_up":
			return true
		}
		return false
	}
	return isTrue(s.Warmup)
}

func (s *setRow) isSide() bool { return s.Sides != nil && s.Sides.L != nil && s.Sides.R != nil }

type load struct {
	suffix string
	w, r   float64
}

// loads are the completed weight x reps parts of a row, as completedVolumeOf
// counts them: each completed side on its own, and a drop-set's drops. A
// rest-pause row's reps already include its bursts.
func (s *setRow) loads(suffix string) []load {
	if s.isSide() {
		return append(s.Sides.L.loads(suffix+"/L"), s.Sides.R.loads(suffix+"/R")...)
	}
	if !isTrue(s.Done) {
		return nil
	}
	out := []load{{suffix, float64(s.W), float64(s.R)}}
	if jsonString(s.Type) == "dropset" {
		var drops []struct {
			W num `json:"w"`
			R num `json:"r"`
		}
		if json.Unmarshal(s.Drops, &drops) == nil {
			for i, d := range drops {
				out = append(out, load{fmt.Sprintf("%s/drop%d", suffix, i+1), float64(d.W), float64(d.R)})
			}
		}
	}
	return out
}

var oneArm = regexp.MustCompile(`(?i)\b(one|single)[- ]?(arm|hand|handed)\b`)

// Converted is a profile document turned into sessions.
type Converted struct {
	Sessions []service.Session
	// Unreadable counts workouts that couldn't be read; their stored sets are
	// kept (KeepIDs) rather than replaced.
	Unreadable int
	KeepIDs    []string
	// UnknownExercises counts entries whose exercise id is in neither the
	// catalogue nor the profile's own exercises.
	UnknownExercises int
}

// Convert turns the workouts in st into sessions of completed rep sets, with
// weights in lb. A dumbbell entry logged per bell counts both bells, as
// openGym's own volume does; time, cardio and distance sets are left out.
func Convert(st *State) (Converted, error) {
	var out Converted
	if st == nil {
		return out, nil
	}
	cat, err := loadCatalogue()
	if err != nil {
		return out, err
	}
	unit := domain.UnitKg
	if strings.EqualFold(strings.TrimSpace(string(st.Unit)), domain.UnitLb) {
		unit = domain.UnitLb
	}
	custom := map[string]*exerciseMeta{}
	for _, raw := range st.CustomEx {
		var c struct {
			ID flexString `json:"id"`
			exerciseMeta
		}
		if json.Unmarshal(raw, &c) == nil && c.ID != "" {
			custom[string(c.ID)] = &c.exerciseMeta
		}
	}
	ex := exercises{cat: cat, custom: custom, merged: mergedOf(st.ExMerged)}
	seen := map[string]int{}
	for i, raw := range st.Workouts {
		var w workout
		if err := json.Unmarshal(raw, &w); err != nil {
			out.Unreadable++
			var idOnly struct {
				ID flexString `json:"id"`
			}
			if json.Unmarshal(raw, &idOnly) == nil && idOnly.ID != "" {
				out.KeepIDs = append(out.KeepIDs, string(idOnly.ID))
			}
			continue
		}
		id := string(w.ID)
		if id == "" {
			// Older workouts may lack an id: name them by day and position.
			id = fmt.Sprintf("%s#%d", w.D, i)
		}
		if seen[id]++; seen[id] > 1 {
			id = fmt.Sprintf("%s#%d", id, seen[id])
		}
		sess, unknown := convertWorkout(w, id, unit, &ex)
		out.UnknownExercises += unknown
		out.Sessions = append(out.Sessions, sess)
	}
	return out, nil
}

func convertWorkout(w workout, id, unit string, ex *exercises) (service.Session, int) {
	sess := service.Session{ID: id, Sets: []service.SessionSet{}}
	var at time.Time
	if ms, err := strconv.ParseFloat(string(bytes.TrimSpace(w.Start)), 64); err == nil && !math.IsInf(ms, 0) && !math.IsNaN(ms) {
		at = time.UnixMilli(int64(ms))
	}
	day, _ := domain.ParseDate(string(w.D))
	if at.IsZero() && day.IsZero() {
		return sess, 0 // no time at all: nothing to place the sets on
	}
	unknown := 0
	for ei, raw := range w.Entries {
		var e entry
		if json.Unmarshal(raw, &e) != nil {
			continue
		}
		var target modeFields
		_ = json.Unmarshal(e.Target, &target)
		ref, known := ex.ref(string(e.ID), &e.exerciseMeta)
		if !known {
			unknown++
		}
		factor := 1.0
		if dbLoadOf(e.Target) == "each" && !oneArm.MatchString(ref.Name) && !targetSide(e.Target) {
			factor = 2
		}
		for si, rawSet := range e.Sets {
			var s setRow
			if json.Unmarshal(rawSet, &s) != nil {
				continue
			}
			var mf modeFields
			_ = json.Unmarshal(rawSet, &mf)
			if modeForSet(mf, target) != modeReps {
				continue
			}
			warm := s.warmup()
			for _, l := range s.loads(fmt.Sprintf("%s/%d/%d", id, ei, si)) {
				reps := math.Round(l.r)
				if reps <= 0 || math.IsNaN(reps) || math.IsInf(reps, 0) {
					continue
				}
				wt := l.w * factor
				if wt < 0 || math.IsNaN(wt) || math.IsInf(wt, 0) {
					wt = 0
				}
				sess.Sets = append(sess.Sets, service.SessionSet{
					ExternalID: l.suffix, PerformedAt: at, Date: day, Exercise: ref,
					Reps: int64(reps), WeightLb: domain.ToLb(wt, unit), Warmup: warm,
				})
			}
		}
	}
	return sess, unknown
}

func dbLoadOf(target json.RawMessage) string {
	var t struct {
		DBLoad json.RawMessage `json:"dbLoad"`
	}
	if json.Unmarshal(target, &t) != nil {
		return ""
	}
	if m := jsonString(t.DBLoad); m != "" {
		return m
	}
	var obj struct {
		Mode string `json:"mode"`
	}
	if json.Unmarshal(t.DBLoad, &obj) == nil {
		return obj.Mode
	}
	return ""
}

func targetSide(target json.RawMessage) bool {
	var t struct {
		Side json.RawMessage `json:"side"`
	}
	return json.Unmarshal(target, &t) == nil && truthy(t.Side)
}

// mergedOf reads exMerged: {id: {into: otherID}}, an exercise merged into
// another in the app.
func mergedOf(raw map[string]json.RawMessage) map[string]string {
	out := map[string]string{}
	for id, v := range raw {
		var m struct {
			Into flexString `json:"into"`
		}
		if json.Unmarshal(v, &m) == nil && m.Into != "" {
			out[id] = string(m.Into)
		}
	}
	return out
}

// exercises resolves openGym exercise ids.
type exercises struct {
	cat    map[string]catalogueEntry
	custom map[string]*exerciseMeta
	merged map[string]string
}

// AliasPrefix starts the alias that ties a Healthbase exercise to an openGym
// exercise id.
const AliasPrefix = "opengym:"

const maxNameLen = 100

// ref names the exercise of an entry: the profile's own exercise with that id,
// else the catalogue's, else the snapshot the entry kept. known is false when
// only the snapshot or nothing named it.
func (x *exercises) ref(id string, snap *exerciseMeta) (service.ExerciseRef, bool) {
	for hops := 0; hops < 5 && x.merged[id] != ""; hops++ {
		id = x.merged[id]
	}
	ref := service.ExerciseRef{Alias: AliasPrefix + id}
	if c, ok := x.custom[id]; ok && strings.TrimSpace(string(c.N)) != "" {
		ref.Name, ref.Muscles = string(c.N), c.muscles()
		return clip(ref), true
	}
	if c, ok := x.cat[id]; ok {
		p, s := c.Primary, c.Secondary
		ref.Name, ref.Muscles = c.Name, musclesOf(p, s)
		return clip(ref), true
	}
	if strings.TrimSpace(string(snap.N)) != "" {
		ref.Name, ref.Muscles = string(snap.N), snap.muscles()
		return clip(ref), false
	}
	ref.Name = "openGym exercise " + id
	return clip(ref), false
}

func clip(r service.ExerciseRef) service.ExerciseRef {
	r.Name = strings.Join(strings.Fields(r.Name), " ")
	if len(r.Name) > maxNameLen {
		r.Name = strings.TrimSpace(truncateUTF8(r.Name, maxNameLen))
	}
	if len(r.Alias) > maxNameLen {
		r.Alias = truncateUTF8(r.Alias, maxNameLen)
	}
	return r
}

func truncateUTF8(s string, n int) string {
	for n > 0 && n < len(s) && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}
