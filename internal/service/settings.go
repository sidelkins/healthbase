// SPDX-License-Identifier: AGPL-3.0-or-later

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/sidelkins/healthbase/internal/db"
	"github.com/sidelkins/healthbase/internal/domain"
)

// SettingsView is the current value of every setting.
type SettingsView struct {
	Timezone              string   `json:"timezone" example:"America/Chicago" doc:"IANA time zone. Defines \"today\" and week boundaries."`
	WeekStart             string   `json:"week_start" enum:"monday,tuesday,wednesday,thursday,friday,saturday,sunday" doc:"First day of the week for weekly lifting volume."`
	DayEndHour            int      `json:"day_end_hour" minimum:"1" maximum:"24" doc:"Local hour (1-24) at which the day counts as over; status time_left_hours counts down to it."`
	SecondaryMuscleCredit float64  `json:"secondary_muscle_credit" minimum:"0" maximum:"1" doc:"Fraction of a set's volume credited to its secondary muscles (primary muscles get 1.0)."`
	StepsSourcePriority   []string `json:"steps_source_priority" nullable:"false" doc:"Ordered step sources. The first one with data for a day provides that day's steps; when empty or none has data, the highest count across sources is used."`
}

// SettingsUpdate changes the settings that are present; absent ones are kept.
type SettingsUpdate struct {
	Timezone              *string   `json:"timezone,omitempty" doc:"IANA time zone name, e.g. America/Chicago."`
	WeekStart             *string   `json:"week_start,omitempty" doc:"Day name, e.g. monday or sunday."`
	DayEndHour            *int      `json:"day_end_hour,omitempty" doc:"Whole hour from 1 to 24."`
	SecondaryMuscleCredit *float64  `json:"secondary_muscle_credit,omitempty" doc:"Number from 0 to 1."`
	StepsSourcePriority   *[]string `json:"steps_source_priority,omitempty" doc:"Ordered list of source names; [] clears it."`
}

func settingsView(s domain.Settings) SettingsView {
	return SettingsView{
		Timezone:              s.Location.String(),
		WeekStart:             strings.ToLower(s.WeekStart.String()),
		DayEndHour:            s.DayEndHour,
		SecondaryMuscleCredit: s.SecondaryMuscleCredit,
		StepsSourcePriority:   append([]string{}, s.StepsSourcePriority...),
	}
}

// loadSettings reads the stored settings, falling back to the defaults for
// any key that is missing.
func loadSettings(ctx context.Context, q *db.Queries) (domain.Settings, error) {
	rows, err := q.ListSettings(ctx)
	if err != nil {
		return domain.Settings{}, fmt.Errorf("load settings: %w", err)
	}
	stored := make(map[string]string, len(rows))
	for _, r := range rows {
		stored[r.Key] = r.Value
	}
	defLoc, err := time.LoadLocation(domain.DefaultTimezone)
	if err != nil {
		return domain.Settings{}, fmt.Errorf("load default time zone: %w", err)
	}
	s, err := domain.DecodeSettings(stored, domain.DefaultSettings(defLoc))
	if err != nil {
		return domain.Settings{}, fmt.Errorf("stored settings are invalid: %w", err)
	}
	return s, nil
}

// Settings returns the current settings.
func (s *Service) Settings(ctx context.Context) (SettingsView, error) {
	set, err := loadSettings(ctx, s.q)
	if err != nil {
		return SettingsView{}, err
	}
	return settingsView(set), nil
}

// UpdateSettings validates and applies upd, recording each changed setting in
// the change log.
func (s *Service) UpdateSettings(ctx context.Context, actor Actor, upd SettingsUpdate) (SettingsView, error) {
	var view SettingsView
	err := s.inTx(ctx, func(q *db.Queries) error {
		cur, err := loadSettings(ctx, q)
		if err != nil {
			return err
		}
		next, err := applySettingsUpdate(cur, upd)
		if err != nil {
			return err
		}

		now := s.clock.Now()
		before, after := cur.Encode(), next.Encode()
		beforeView, afterView := fieldMap(settingsView(cur)), fieldMap(settingsView(next))
		keys := make([]string, 0, len(after))
		for k := range after {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			if before[k] == after[k] {
				continue
			}
			if err := q.UpsertSetting(ctx, db.UpsertSettingParams{Key: k, Value: after[k], UpdatedAt: db.FormatTime(now)}); err != nil {
				return fmt.Errorf("save setting %s: %w", k, err)
			}
			if err := recordChange(ctx, q, now, actor, "setting", k, beforeView[k], afterView[k]); err != nil {
				return err
			}
		}
		view = settingsView(next)
		return nil
	})
	return view, err
}

func applySettingsUpdate(s domain.Settings, upd SettingsUpdate) (domain.Settings, error) {
	var v domain.Validator
	if upd.Timezone != nil {
		loc, err := domain.ParseTimezone(*upd.Timezone)
		if err != nil {
			v.Add(domain.SettingTimezone, err.Error())
		} else {
			s.Location = loc
		}
	}
	if upd.WeekStart != nil {
		wd, err := domain.ParseWeekday(*upd.WeekStart)
		if err != nil {
			v.Add(domain.SettingWeekStart, err.Error())
		} else {
			s.WeekStart = wd
		}
	}
	if upd.DayEndHour != nil {
		if err := domain.ValidateDayEndHour(*upd.DayEndHour); err != nil {
			v.Add(domain.SettingDayEndHour, err.Error())
		} else {
			s.DayEndHour = *upd.DayEndHour
		}
	}
	if upd.SecondaryMuscleCredit != nil {
		if err := domain.ValidateSecondaryMuscleCredit(*upd.SecondaryMuscleCredit); err != nil {
			v.Add(domain.SettingSecondaryMuscleCredit, err.Error())
		} else {
			s.SecondaryMuscleCredit = *upd.SecondaryMuscleCredit
		}
	}
	if upd.StepsSourcePriority != nil {
		list, err := domain.NormalizeSourceList(*upd.StepsSourcePriority)
		if err != nil {
			v.Add(domain.SettingStepsSourcePriority, err.Error())
		} else {
			s.StepsSourcePriority = list
		}
	}
	return s, v.Err()
}

// fieldMap returns v's JSON fields by name, so change-log entries hold typed
// values ("22" stays a number, lists stay lists).
func fieldMap(v any) map[string]any {
	out := map[string]any{}
	rv := reflect.ValueOf(v)
	for i := range rv.NumField() {
		name, _, _ := strings.Cut(rv.Type().Field(i).Tag.Get("json"), ",")
		out[name] = rv.Field(i).Interface()
	}
	// Round-trip through JSON so values compare and encode consistently.
	b, _ := json.Marshal(out)
	_ = json.Unmarshal(b, &out)
	return out
}
