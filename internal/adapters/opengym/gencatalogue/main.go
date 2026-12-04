// SPDX-License-Identifier: AGPL-3.0-or-later

// Command gencatalogue extracts exercise names and muscles from an openGym
// checkout into catalogue.json, which the openGym adapter embeds to name the
// exercises in synced workouts (the token API carries only their ids).
//
//	git clone --depth 1 --filter=blob:none --sparse https://github.com/DuarteSantos8/openGym
//	git -C openGym sparse-checkout set catalogue/exercises
//	go run ./internal/adapters/opengym/gencatalogue -src openGym > internal/adapters/opengym/catalogue.json
//
// Only names and muscle names are taken, never descriptions, instructions or
// media. See THIRD_PARTY_LICENSES.md for their licenses.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

type rawExercise struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	VariantOf        string   `json:"variantOf"`
	Target           string   `json:"target"`
	SecondaryMuscles []string `json:"secondaryMuscles"`
	MuscleMap        *struct {
		Primaries   []string           `json:"primaries"`
		Secondaries []string           `json:"secondaries"`
		Weights     map[string]float64 `json:"weights"`
	} `json:"muscleMap"`
}

// entry is one line of catalogue.json: the name, then primary and secondary
// muscles in openGym's own words.
type entry struct {
	N string   `json:"n"`
	P []string `json:"p"`
	S []string `json:"s,omitempty"`
}

func main() {
	src := flag.String("src", "", "path to an openGym checkout")
	flag.Parse()
	if err := run(*src); err != nil {
		fmt.Fprintln(os.Stderr, "gencatalogue:", err)
		os.Exit(1)
	}
}

func run(src string) error {
	if src == "" {
		return errors.New("-src is required")
	}
	files, err := filepath.Glob(filepath.Join(src, "catalogue", "exercises", "*.json"))
	if err != nil || len(files) == 0 {
		return fmt.Errorf("no catalogue/exercises/*.json under %s", src)
	}
	raw := map[string]rawExercise{}
	for _, f := range files {
		b, err := os.ReadFile(f) //nolint:gosec // a path the developer passed
		if err != nil {
			return err
		}
		var e rawExercise
		if err := json.Unmarshal(b, &e); err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		if e.ID == "" {
			return fmt.Errorf("%s: no id", f)
		}
		raw[e.ID] = e
	}
	out := map[string]entry{}
	for id, e := range raw {
		base := e
		for hops := 0; base.Name == "" && base.VariantOf != "" && hops < 5; hops++ {
			base = raw[base.VariantOf]
		}
		if base.Name == "" {
			return fmt.Errorf("exercise %s: no name and no usable variantOf", id)
		}
		out[id] = entryOf(base)
	}

	commit := "unknown"
	if b, err := exec.CommandContext(context.Background(), "git", "-C", src, "rev-parse", "--short", "HEAD").Output(); err == nil { //nolint:gosec // developer tool
		commit = strings.TrimSpace(string(b))
	}
	ids := make([]string, 0, len(out))
	for id := range out {
		ids = append(ids, id)
	}
	slices.Sort(ids)

	w := bufio.NewWriter(os.Stdout)
	fmt.Fprintf(w, "{\"source\": \"https://github.com/DuarteSantos8/openGym\", \"commit\": %q, \"exercises\": {\n", commit)
	for i, id := range ids {
		b, err := json.Marshal(out[id])
		if err != nil {
			return err
		}
		sep := ","
		if i == len(ids)-1 {
			sep = ""
		}
		fmt.Fprintf(w, "%q: %s%s\n", id, b, sep)
	}
	fmt.Fprintln(w, "}}")
	return w.Flush()
}

// entryOf prefers the muscle map openGym corrected by hand, without muscles
// it weights 0, over the dataset's target and secondary muscles.
func entryOf(e rawExercise) entry {
	out := entry{N: titleCase(e.Name)}
	if mm := e.MuscleMap; mm != nil && len(mm.Primaries) > 0 {
		keep := func(m string) bool { w, ok := mm.Weights[m]; return !ok || w > 0 }
		for _, m := range mm.Primaries {
			if keep(m) {
				out.P = append(out.P, m)
			}
		}
		for _, m := range mm.Secondaries {
			if keep(m) && !slices.Contains(out.P, m) {
				out.S = append(out.S, m)
			}
		}
		if len(out.P) > 0 {
			return out
		}
		out.S = nil
	}
	if e.Target != "" {
		out.P = []string{e.Target}
	}
	for _, m := range e.SecondaryMuscles {
		if !slices.Contains(out.P, m) && !slices.Contains(out.S, m) {
			out.S = append(out.S, m)
		}
	}
	return out
}

// titleCase upper-cases the first letter of each word: the catalogue's names
// are all lowercase.
func titleCase(s string) string {
	words := strings.Fields(s)
	for i, w := range words {
		r, n := utf8.DecodeRuneInString(w)
		if r == '(' && len(w) > 1 {
			r2, n2 := utf8.DecodeRuneInString(w[1:])
			words[i] = "(" + string(unicode.ToUpper(r2)) + w[1+n2:]
			continue
		}
		words[i] = string(unicode.ToUpper(r)) + w[n:]
	}
	return strings.Join(words, " ")
}
