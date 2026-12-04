// SPDX-License-Identifier: AGPL-3.0-or-later

package domain

import "slices"

// SourceSteps is one source's step count for a day.
type SourceSteps struct {
	Source string
	Steps  int64
}

// EffectiveSteps picks the day's step count from per-source counts. The first
// source in priority that has a count wins; otherwise the highest count wins,
// ties going to the alphabetically first source. It returns "" as the source
// when there are no counts.
func EffectiveSteps(counts []SourceSteps, priority []string) (int64, string) {
	for _, p := range priority {
		if i := slices.IndexFunc(counts, func(c SourceSteps) bool { return c.Source == p }); i >= 0 {
			return counts[i].Steps, p
		}
	}
	var best SourceSteps
	for _, c := range counts {
		if best.Source == "" || c.Steps > best.Steps || (c.Steps == best.Steps && c.Source < best.Source) {
			best = c
		}
	}
	return best.Steps, best.Source
}
