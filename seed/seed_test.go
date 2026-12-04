// SPDX-License-Identifier: AGPL-3.0-or-later

package seed

import (
	"slices"
	"testing"

	"github.com/sidelkins/healthbase/internal/domain"
)

func TestSeedIsValid(t *testing.T) {
	exs, err := Exercises()
	if err != nil {
		t.Fatal(err)
	}
	if len(exs) < 90 {
		t.Errorf("only %d exercises", len(exs))
	}
	seen := map[string]string{}
	for _, e := range exs {
		for _, n := range append([]string{e.Name}, e.Aliases...) {
			k := domain.ExerciseKey(n)
			if k == "" {
				t.Errorf("%s: empty name or alias", e.Name)
			}
			if other, dup := seen[k]; dup {
				t.Errorf("%q is used by both %s and %s", k, other, e.Name)
			}
			seen[k] = e.Name
		}
		if len(e.Primary) == 0 {
			t.Errorf("%s: no primary muscle", e.Name)
		}
		for _, m := range append(slices.Clone(e.Primary), e.Secondary...) {
			if !domain.Muscle(m).Valid() {
				t.Errorf("%s: unknown muscle %q", e.Name, m)
			}
		}
		for _, m := range e.Secondary {
			if slices.Contains(e.Primary, m) {
				t.Errorf("%s: %s is both primary and secondary", e.Name, m)
			}
		}
	}
}
