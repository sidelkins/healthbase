// SPDX-License-Identifier: AGPL-3.0-or-later

package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/sidelkins/healthbase/internal/db"
	"github.com/sidelkins/healthbase/internal/domain"
	"github.com/sidelkins/healthbase/seed"
)

const maxExerciseNameLen = 100

// ExerciseView is an exercise with its aliases and muscles.
type ExerciseView struct {
	ID        int64    `json:"id"`
	Name      string   `json:"name"`
	Aliases   []string `json:"aliases" nullable:"false" doc:"Other names that resolve to this exercise on ingest, matched ignoring case and extra spaces."`
	Primary   []string `json:"primary" nullable:"false" doc:"Muscle groups credited with a set's full volume."`
	Secondary []string `json:"secondary" nullable:"false" doc:"Muscle groups credited with secondary_muscle_credit of a set's volume."`
	Mapped    bool     `json:"mapped" doc:"Whether any muscles are set. Sets of an unmapped exercise count only towards the all row of week-delta."`
}

// UnmappedExercise is an exercise without muscles, with how much it is used.
type UnmappedExercise struct {
	ID              int64      `json:"id"`
	Name            string     `json:"name"`
	Aliases         []string   `json:"aliases" nullable:"false"`
	Sets            int64      `json:"sets" doc:"Sets logged with it."`
	LastPerformedAt *time.Time `json:"last_performed_at" doc:"When it was last done; null when no set uses it."`
}

// ExerciseMusclesInput replaces an exercise's muscles.
type ExerciseMusclesInput struct {
	Primary   []string `json:"primary" nullable:"false" minItems:"1" uniqueItems:"true" doc:"Muscle groups the exercise mainly trains: chest, back, shoulders, biceps, triceps, forearms, quads, hamstrings, glutes, calves, abs, traps."`
	Secondary []string `json:"secondary,omitempty" uniqueItems:"true" doc:"Muscle groups it trains less; credited with secondary_muscle_credit of the volume."`
}

// exerciseIndex resolves names and aliases to exercises.
type exerciseIndex struct {
	byKey   map[string]int64
	byID    map[int64]*db.Exercise
	aliases map[int64][]string
	muscles map[int64][]domain.MuscleRole
}

func loadExerciseIndex(ctx context.Context, q *db.Queries) (*exerciseIndex, error) {
	rows, err := q.ListExercises(ctx)
	if err != nil {
		return nil, fmt.Errorf("load exercises: %w", err)
	}
	idx := &exerciseIndex{
		byKey: map[string]int64{}, byID: map[int64]*db.Exercise{},
		aliases: map[int64][]string{}, muscles: map[int64][]domain.MuscleRole{},
	}
	for i := range rows {
		ex := &rows[i]
		idx.byID[ex.ID] = ex
		idx.byKey[ex.NameKey] = ex.ID
		var aliases []string
		if err := json.Unmarshal([]byte(ex.AliasesJson), &aliases); err != nil {
			return nil, fmt.Errorf("exercise %d aliases: %w", ex.ID, err)
		}
		idx.aliases[ex.ID] = aliases
		for _, a := range aliases {
			if _, taken := idx.byKey[domain.ExerciseKey(a)]; !taken {
				idx.byKey[domain.ExerciseKey(a)] = ex.ID
			}
		}
	}
	ms, err := q.ListExerciseMuscles(ctx)
	if err != nil {
		return nil, fmt.Errorf("load exercise muscles: %w", err)
	}
	for _, m := range ms {
		idx.muscles[m.ExerciseID] = append(idx.muscles[m.ExerciseID], domain.MuscleRole{Muscle: domain.Muscle(m.Muscle), Role: domain.Role(m.Role)})
	}
	return idx, nil
}

func (idx *exerciseIndex) lookup(name string) (int64, bool) {
	id, ok := idx.byKey[domain.ExerciseKey(name)]
	return id, ok
}

func (idx *exerciseIndex) view(id int64) ExerciseView {
	ex := idx.byID[id]
	v := ExerciseView{ID: id, Name: ex.Name, Aliases: nonNil(idx.aliases[id]), Primary: []string{}, Secondary: []string{}}
	for _, m := range idx.muscles[id] {
		if m.Role == domain.RolePrimary {
			v.Primary = append(v.Primary, string(m.Muscle))
		} else {
			v.Secondary = append(v.Secondary, string(m.Muscle))
		}
	}
	v.Mapped = len(idx.muscles[id]) > 0
	return v
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// createExercise inserts an exercise and adds it to the index.
func (idx *exerciseIndex) create(ctx context.Context, q *db.Queries, name string, aliases []string, now time.Time) (int64, error) {
	name = strings.Join(strings.Fields(name), " ")
	var keep []string
	for _, a := range aliases {
		if _, taken := idx.lookup(a); !taken && domain.ExerciseKey(a) != domain.ExerciseKey(name) && !slices.Contains(keep, a) {
			keep = append(keep, a)
		}
	}
	raw, err := json.Marshal(nonNil(keep))
	if err != nil {
		return 0, fmt.Errorf("encode aliases: %w", err)
	}
	key := domain.ExerciseKey(name)
	id, err := q.InsertExercise(ctx, db.InsertExerciseParams{Name: name, NameKey: key, AliasesJson: string(raw), CreatedAt: db.FormatTime(now)})
	if err != nil {
		return 0, fmt.Errorf("create exercise %q: %w", name, err)
	}
	idx.byID[id] = &db.Exercise{ID: id, Name: name, NameKey: key, AliasesJson: string(raw)}
	idx.byKey[key] = id
	idx.aliases[id] = keep
	for _, a := range keep {
		idx.byKey[domain.ExerciseKey(a)] = id
	}
	return id, nil
}

// addAliases adds the aliases not yet used by any exercise.
func (idx *exerciseIndex) addAliases(ctx context.Context, q *db.Queries, id int64, aliases ...string) error {
	current := idx.aliases[id]
	added := false
	for _, a := range aliases {
		a = strings.Join(strings.Fields(a), " ")
		if _, taken := idx.lookup(a); taken || a == "" {
			continue
		}
		current = append(current, a)
		idx.byKey[domain.ExerciseKey(a)] = id
		added = true
	}
	if !added {
		return nil
	}
	raw, err := json.Marshal(current)
	if err != nil {
		return fmt.Errorf("encode aliases: %w", err)
	}
	if err := q.SetExerciseAliases(ctx, db.SetExerciseAliasesParams{AliasesJson: string(raw), ID: id}); err != nil {
		return fmt.Errorf("store aliases: %w", err)
	}
	idx.aliases[id] = current
	idx.byID[id].AliasesJson = string(raw)
	return nil
}

// setMuscles replaces an exercise's muscles.
func (idx *exerciseIndex) setMuscles(ctx context.Context, q *db.Queries, id int64, muscles []domain.MuscleRole) error {
	if err := q.DeleteExerciseMuscles(ctx, id); err != nil {
		return fmt.Errorf("clear muscles: %w", err)
	}
	for _, m := range muscles {
		if err := q.InsertExerciseMuscle(ctx, db.InsertExerciseMuscleParams{ExerciseID: id, Muscle: string(m.Muscle), Role: string(m.Role)}); err != nil {
			return fmt.Errorf("store muscle: %w", err)
		}
	}
	idx.muscles[id] = muscles
	return nil
}

// ExerciseRef names the exercise of an incoming set. Sources that know more
// than a name (an adapter with its own exercise catalogue) also give a stable
// alias and the muscles to use for a new exercise.
type ExerciseRef struct {
	Name string
	// Alias, such as "opengym:0025", is looked up before Name and added to
	// the exercise it resolves to, so a later rename at the source still
	// resolves to the same exercise.
	Alias string
	// Muscles are applied when the exercise is created, or when it exists but
	// has no muscles yet. They never replace muscles already set.
	Muscles []domain.MuscleRole
}

// resolve returns the exercise for ref, creating it when nothing matches.
func (idx *exerciseIndex) resolve(ctx context.Context, q *db.Queries, ref ExerciseRef, now time.Time) (int64, error) {
	id, ok := int64(0), false
	if ref.Alias != "" {
		id, ok = idx.lookup(ref.Alias)
	}
	if !ok {
		id, ok = idx.lookup(ref.Name)
	}
	var err error
	if !ok {
		var aliases []string
		if ref.Alias != "" {
			aliases = []string{ref.Alias}
		}
		if id, err = idx.create(ctx, q, ref.Name, aliases, now); err != nil {
			return 0, err
		}
	} else if ref.Alias != "" {
		if err := idx.addAliases(ctx, q, id, ref.Alias); err != nil {
			return 0, err
		}
	}
	if len(ref.Muscles) > 0 && len(idx.muscles[id]) == 0 {
		if err := idx.setMuscles(ctx, q, id, ref.Muscles); err != nil {
			return 0, err
		}
	}
	return id, nil
}

// EnsureSeedExercises adds the seed exercises that are missing, their missing
// aliases, and their muscles where an exercise has none. It never changes
// muscles that are already set, so mappings made through the API survive.
func (s *Service) EnsureSeedExercises(ctx context.Context) error {
	exs, err := seed.Exercises()
	if err != nil {
		return err
	}
	now := s.clock.Now()
	return s.inTx(ctx, func(q *db.Queries) error {
		idx, err := loadExerciseIndex(ctx, q)
		if err != nil {
			return err
		}
		for _, e := range exs {
			muscles, err := muscleRoles(e.Primary, e.Secondary, "")
			if err != nil {
				return fmt.Errorf("seed exercise %q: %w", e.Name, err)
			}
			id, ok := idx.lookup(e.Name)
			for _, a := range e.Aliases {
				if ok {
					break
				}
				id, ok = idx.lookup(a)
			}
			if !ok {
				if id, err = idx.create(ctx, q, e.Name, e.Aliases, now); err != nil {
					return err
				}
			} else if err := idx.addAliases(ctx, q, id, append([]string{e.Name}, e.Aliases...)...); err != nil {
				return err
			}
			if len(idx.muscles[id]) == 0 {
				if err := idx.setMuscles(ctx, q, id, muscles); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// muscleRoles validates muscle names. Errors are reported on prefix+"primary"
// and prefix+"secondary".
func muscleRoles(primary, secondary []string, prefix string) ([]domain.MuscleRole, error) {
	var v domain.Validator
	var out []domain.MuscleRole
	seen := map[domain.Muscle]bool{}
	add := func(field string, names []string, role domain.Role) {
		for _, n := range names {
			m := domain.Muscle(strings.ToLower(strings.TrimSpace(n)))
			switch {
			case !m.Valid():
				v.Add(prefix+field, fmt.Sprintf("%q is not a muscle group (use one of: %s)", n, muscleList()))
			case seen[m]:
				v.Add(prefix+field, fmt.Sprintf("%s is listed more than once", m))
			default:
				seen[m] = true
				out = append(out, domain.MuscleRole{Muscle: m, Role: role})
			}
		}
	}
	add("primary", primary, domain.RolePrimary)
	add("secondary", secondary, domain.RoleSecondary)
	v.Check(len(primary) > 0, prefix+"primary", "give at least one primary muscle group")
	return out, v.Err()
}

func muscleList() string {
	s := make([]string, len(domain.AllMuscles))
	for i, m := range domain.AllMuscles {
		s[i] = string(m)
	}
	return strings.Join(s, ", ")
}

// ListExercises returns every exercise, alphabetically.
func (s *Service) ListExercises(ctx context.Context) ([]ExerciseView, error) {
	idx, err := loadExerciseIndex(ctx, s.q)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListExercises(ctx)
	if err != nil {
		return nil, fmt.Errorf("load exercises: %w", err)
	}
	out := make([]ExerciseView, len(rows))
	for i, r := range rows {
		out[i] = idx.view(r.ID)
	}
	return out, nil
}

// UnmappedExercises returns exercises without muscles, most used first.
func (s *Service) UnmappedExercises(ctx context.Context) ([]UnmappedExercise, error) {
	set, err := loadSettings(ctx, s.q)
	if err != nil {
		return nil, err
	}
	idx, err := loadExerciseIndex(ctx, s.q)
	if err != nil {
		return nil, err
	}
	stats, err := s.q.ExerciseSetStats(ctx)
	if err != nil {
		return nil, fmt.Errorf("load exercise use: %w", err)
	}
	byID := map[int64]db.ExerciseSetStatsRow{}
	for _, st := range stats {
		byID[st.ExerciseID] = st
	}
	out := []UnmappedExercise{}
	for id, ex := range idx.byID {
		if len(idx.muscles[id]) > 0 {
			continue
		}
		u := UnmappedExercise{ID: id, Name: ex.Name, Aliases: nonNil(idx.aliases[id]), Sets: byID[id].SetCount}
		if last := byID[id].LastPerformedAt; last != "" {
			t, err := db.ParseTime(last)
			if err != nil {
				return nil, err
			}
			t = t.In(set.Location)
			u.LastPerformedAt = &t
		}
		out = append(out, u)
	}
	slices.SortFunc(out, func(a, b UnmappedExercise) int {
		if a.Sets != b.Sets {
			return int(b.Sets - a.Sets)
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out, nil
}

// SetExerciseMuscles replaces an exercise's muscles and records the change.
func (s *Service) SetExerciseMuscles(ctx context.Context, actor Actor, id int64, in ExerciseMusclesInput) (ExerciseView, error) {
	muscles, err := muscleRoles(in.Primary, in.Secondary, "")
	if err != nil {
		return ExerciseView{}, err
	}
	var out ExerciseView
	err = s.inTx(ctx, func(q *db.Queries) error {
		idx, err := loadExerciseIndex(ctx, q)
		if err != nil {
			return err
		}
		if _, ok := idx.byID[id]; !ok {
			return fmt.Errorf("%w: no exercise with id %d", ErrNotFound, id)
		}
		before := idx.view(id)
		if err := idx.setMuscles(ctx, q, id, muscles); err != nil {
			return err
		}
		out = idx.view(id)
		return recordChange(ctx, q, s.clock.Now(), actor, "exercise_muscles", before.Name,
			map[string]any{"primary": before.Primary, "secondary": before.Secondary},
			map[string]any{"primary": out.Primary, "secondary": out.Secondary})
	})
	return out, err
}

// AddExerciseAlias adds another name for an exercise, so sets logged under
// that name count for it. An alias already naming another exercise is
// refused; adding an alias the exercise already has changes nothing.
func (s *Service) AddExerciseAlias(ctx context.Context, actor Actor, id int64, alias string) (ExerciseView, error) {
	alias = strings.Join(strings.Fields(alias), " ")
	var v domain.Validator
	v.Check(alias != "", "alias", "must not be empty")
	v.Check(len(alias) <= maxExerciseNameLen, "alias", fmt.Sprintf("must be at most %d characters", maxExerciseNameLen))
	if err := v.Err(); err != nil {
		return ExerciseView{}, err
	}
	var out ExerciseView
	err := s.inTx(ctx, func(q *db.Queries) error {
		idx, err := loadExerciseIndex(ctx, q)
		if err != nil {
			return err
		}
		if _, ok := idx.byID[id]; !ok {
			return fmt.Errorf("%w: no exercise with id %d", ErrNotFound, id)
		}
		if other, taken := idx.lookup(alias); taken {
			if other == id {
				out = idx.view(id)
				return nil
			}
			v.Add("alias", fmt.Sprintf("%q already names exercise %d (%s)", alias, other, idx.byID[other].Name))
			return v.Err()
		}
		before := idx.view(id)
		if err := idx.addAliases(ctx, q, id, alias); err != nil {
			return err
		}
		out = idx.view(id)
		return recordChange(ctx, q, s.clock.Now(), actor, "exercise_aliases", before.Name, before.Aliases, out.Aliases)
	})
	return out, err
}

// errNoRows reports whether err is sql.ErrNoRows.
func errNoRows(err error) bool { return errors.Is(err, sql.ErrNoRows) }

// Exercise returns one exercise.
func (s *Service) Exercise(ctx context.Context, id int64) (ExerciseView, error) {
	idx, err := loadExerciseIndex(ctx, s.q)
	if err != nil {
		return ExerciseView{}, err
	}
	if _, ok := idx.byID[id]; !ok {
		return ExerciseView{}, fmt.Errorf("%w: no exercise with id %d", ErrNotFound, id)
	}
	return idx.view(id), nil
}

// RemoveExerciseAlias removes one of an exercise's aliases, matched ignoring
// case and extra spaces. Sets already stored keep their exercise; sets sent
// later under that name create a new, unmapped exercise.
func (s *Service) RemoveExerciseAlias(ctx context.Context, actor Actor, id int64, alias string) (ExerciseView, error) {
	var out ExerciseView
	err := s.inTx(ctx, func(q *db.Queries) error {
		idx, err := loadExerciseIndex(ctx, q)
		if err != nil {
			return err
		}
		if _, ok := idx.byID[id]; !ok {
			return fmt.Errorf("%w: no exercise with id %d", ErrNotFound, id)
		}
		before := idx.view(id)
		key := domain.ExerciseKey(alias)
		kept := slices.DeleteFunc(slices.Clone(idx.aliases[id]), func(a string) bool { return domain.ExerciseKey(a) == key })
		if len(kept) == len(idx.aliases[id]) {
			return fmt.Errorf("%w: exercise %d has no alias %q", ErrNotFound, id, alias)
		}
		raw, err := json.Marshal(nonNil(kept))
		if err != nil {
			return fmt.Errorf("encode aliases: %w", err)
		}
		if err := q.SetExerciseAliases(ctx, db.SetExerciseAliasesParams{AliasesJson: string(raw), ID: id}); err != nil {
			return fmt.Errorf("store aliases: %w", err)
		}
		idx.aliases[id] = kept
		out = idx.view(id)
		return recordChange(ctx, q, s.clock.Now(), actor, "exercise_aliases", before.Name, before.Aliases, out.Aliases)
	})
	return out, err
}
