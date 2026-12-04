// SPDX-License-Identifier: AGPL-3.0-or-later

package domain

import (
	"fmt"
	"math"
	"time"
)

// Meal is the meal slot a nutrition entry was logged under.
type Meal string

// Meal slots.
const (
	MealBreakfast Meal = "breakfast"
	MealLunch     Meal = "lunch"
	MealDinner    Meal = "dinner"
	MealSnack     Meal = "snack"
)

// AllMeals lists every meal slot.
var AllMeals = []Meal{MealBreakfast, MealLunch, MealDinner, MealSnack}

// Valid reports whether m is a known meal slot.
func (m Meal) Valid() bool {
	switch m {
	case MealBreakfast, MealLunch, MealDinner, MealSnack:
		return true
	}
	return false
}

// Upper bounds for one entry, to catch unit mistakes (grams typed as kcal,
// a kJ value as kcal) rather than to judge anyone's diet.
const (
	MaxEntryCalories = 20_000
	MaxEntryGrams    = 2_000
)

// Nutrients are an entry's energy (kcal) and macronutrients (g). nil means
// the source did not report the value.
type Nutrients struct {
	Calories *float64
	ProteinG *float64
	CarbsG   *float64
	FatG     *float64
}

// Empty reports whether no value is set.
func (n Nutrients) Empty() bool {
	return n.Calories == nil && n.ProteinG == nil && n.CarbsG == nil && n.FatG == nil
}

// Validate records out-of-range values on v. Field names are prefixed with
// prefix (for example "entries[2]."). With requireOne, an entry without any
// value is an error too.
func (n Nutrients) Validate(v *Validator, prefix string, requireOne bool) {
	check := func(field string, x *float64, maxValue float64) {
		if x == nil {
			return
		}
		v.Check(!math.IsNaN(*x) && *x >= 0 && *x <= maxValue, prefix+field, fmt.Sprintf("must be from 0 to %g", maxValue))
	}
	check("calories", n.Calories, MaxEntryCalories)
	check("protein_g", n.ProteinG, MaxEntryGrams)
	check("carbs_g", n.CarbsG, MaxEntryGrams)
	check("fat_g", n.FatG, MaxEntryGrams)
	if requireOne && n.Empty() {
		v.Add(prefix+"calories", "give at least one of calories, protein_g, carbs_g or fat_g")
	}
}

// NutritionTotals sums entries. Values a source did not report count as 0.
type NutritionTotals struct {
	Calories float64
	ProteinG float64
	CarbsG   float64
	FatG     float64
	Entries  int
}

// Add counts one entry.
func (t *NutritionTotals) Add(n Nutrients) {
	val := func(x *float64) float64 {
		if x == nil {
			return 0
		}
		return *x
	}
	t.Calories += val(n.Calories)
	t.ProteinG += val(n.ProteinG)
	t.CarbsG += val(n.CarbsG)
	t.FatG += val(n.FatG)
	t.Entries++
}

// LogicalDate is the day an entry logged at wall-clock time t counts towards
// when the day starts dayStartMinutes after midnight: anything logged before
// that time belongs to the previous calendar day. It compares wall-clock
// times, so a DST change cannot move an entry across the boundary.
func LogicalDate(t time.Time, loc *time.Location, dayStartMinutes int) Date {
	t = t.In(loc)
	d := DateOf(t, loc)
	if t.Hour()*60+t.Minute() < dayStartMinutes {
		return d.AddDays(-1)
	}
	return d
}
