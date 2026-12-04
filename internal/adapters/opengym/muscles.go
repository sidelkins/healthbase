// SPDX-License-Identifier: AGPL-3.0-or-later

package opengym

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/sidelkins/healthbase/internal/domain"
)

// openGym names muscles in its own slugs (front-delts, gluteal, ...) and, in
// the exercise dataset and older data, in free text. canonical follows
// frontend/src/lib/muscles.js: every spelling is folded onto a slug, and the
// slug onto one of Healthbase's muscle groups. Muscles Healthbase doesn't
// track (adductors, hip flexors, serratus, shins, cardio) map to "" and are
// dropped.

// slugMuscle maps openGym's muscle slugs to Healthbase muscle groups.
var slugMuscle = map[string]domain.Muscle{
	"trapezius": "traps", "deltoids": "shoulders", "front-delts": "shoulders", "side-delts": "shoulders",
	"rear-delts": "shoulders", "chest": "chest", "lats": "back", "upper-back": "back", "serratus": "",
	"biceps": "biceps", "triceps": "triceps", "forearm": "forearms", "abs": "abs", "obliques": "abs",
	"lower-back": "back", "gluteal": "glutes", "quadriceps": "quads", "hamstring": "hamstrings",
	"adductors": "", "hip-flexors": "", "calves": "calves", "tibialis": "", "cardiovascular system": "",
}

// aliasSlug is openGym's ALIAS table: the dataset's spellings. A value of ""
// is a body part openGym doesn't draw either (hands, feet).
var aliasSlug = map[string]string{
	"abs": "abs", "pectorals": "chest", "biceps": "biceps", "glutes": "gluteal", "delts": "deltoids",
	"front delts": "front-delts", "side delts": "side-delts", "rear delts": "rear-delts",
	"triceps": "triceps", "upper back": "upper-back", "lats": "lats", "calves": "calves",
	"quads": "quadriceps", "forearms": "forearm", "hamstrings": "hamstring", "spine": "lower-back",
	"traps": "trapezius", "adductors": "adductors", "serratus anterior": "serratus",
	"abductors": "gluteal", "levator scapulae": "trapezius", "cardiovascular system": "cardiovascular system",
	"shoulders": "deltoids", "deltoids": "deltoids", "rear deltoids": "rear-delts", "rotator cuff": "rear-delts",
	"quadriceps": "quadriceps", "core": "abs", "abdominals": "abs", "lower abs": "abs", "chest": "chest",
	"upper chest": "chest", "hip flexors": "hip-flexors", "obliques": "obliques", "lower back": "lower-back",
	"rhomboids": "upper-back", "trapezius": "trapezius", "back": "upper-back", "latissimus dorsi": "lats",
	"brachialis": "biceps", "soleus": "calves", "shins": "tibialis", "wrists": "forearm",
	"wrist flexors": "forearm", "wrist extensors": "forearm", "grip muscles": "forearm",
	"groin": "adductors", "inner thighs": "adductors",
	"ankles": "", "feet": "", "hands": "", "ankle stabilizers": "", "sternocleidomastoid": "",
}

// muscleOf returns the Healthbase muscle group for an openGym muscle name,
// and whether the name is known at all.
func muscleOf(name string) (domain.Muscle, bool) {
	n := strings.ToLower(strings.TrimSpace(name))
	if m, ok := slugMuscle[n]; ok {
		return m, true
	}
	if slug, ok := aliasSlug[n]; ok {
		return slugMuscle[slug], true
	}
	return "", false
}

// musclesOf maps primary and secondary muscle names to Healthbase roles. A
// group named as both is primary; unknown and untracked names are dropped.
// It returns nil when no primary muscle is left, so the exercise stays
// unmapped rather than being credited to a guess.
func musclesOf(primary, secondary []string) []domain.MuscleRole {
	var out []domain.MuscleRole
	seen := map[domain.Muscle]bool{}
	add := func(names []string, role domain.Role) {
		for _, n := range names {
			if m, _ := muscleOf(n); m != "" && !seen[m] {
				seen[m] = true
				out = append(out, domain.MuscleRole{Muscle: m, Role: role})
			}
		}
	}
	add(primary, domain.RolePrimary)
	if len(out) == 0 {
		return nil
	}
	add(secondary, domain.RoleSecondary)
	return out
}

// bodyPartMuscle is the fallback for a custom exercise that names only a body
// part, for the body parts that are a single Healthbase group.
var bodyPartMuscle = map[string]domain.Muscle{
	"chest": "chest", "back": "back", "shoulders": "shoulders", "lower arms": "forearms",
	"waist": "abs", "lower legs": "calves", "neck": "traps",
}

//go:embed catalogue.json
var catalogueJSON []byte

type catalogueEntry struct {
	Name      string   `json:"n"`
	Primary   []string `json:"p"`
	Secondary []string `json:"s"`
}

var loadCatalogue = sync.OnceValues(func() (map[string]catalogueEntry, error) {
	var c struct {
		Exercises map[string]catalogueEntry `json:"exercises"`
	}
	if err := json.Unmarshal(catalogueJSON, &c); err != nil {
		return nil, fmt.Errorf("parse embedded openGym catalogue: %w", err)
	}
	return c.Exercises, nil
})
