// SPDX-License-Identifier: AGPL-3.0-or-later

// Package seed holds the exercises Healthbase starts with: about 100 common
// lifts with the muscles they train, in exercises.json. Edit that file to add
// or correct one; changes apply on the next start to exercises that don't
// have muscles yet, and never overwrite a mapping made through the API.
package seed

import (
	_ "embed"
	"encoding/json"
	"fmt"
)

//go:embed exercises.json
var exercisesJSON []byte

// Exercise is one seeded exercise. Muscles are Healthbase muscle groups.
type Exercise struct {
	Name      string   `json:"name"`
	Aliases   []string `json:"aliases"`
	Primary   []string `json:"primary"`
	Secondary []string `json:"secondary"`
}

// Exercises returns the seed list.
func Exercises() ([]Exercise, error) {
	var out []Exercise
	if err := json.Unmarshal(exercisesJSON, &out); err != nil {
		return nil, fmt.Errorf("parse seed/exercises.json: %w", err)
	}
	return out, nil
}
