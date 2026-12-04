// SPDX-License-Identifier: AGPL-3.0-or-later

package domain

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Setting keys as stored in the settings table.
const (
	SettingTimezone              = "timezone"
	SettingWeekStart             = "week_start"
	SettingDayEndHour            = "day_end_hour"
	SettingSecondaryMuscleCredit = "secondary_muscle_credit"
	SettingStepsSourcePriority   = "steps_source_priority"
)

// DefaultTimezone is used when no time zone is configured.
const DefaultTimezone = "America/Chicago"

var sourceRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,63}$`)

// Settings are the user-adjustable runtime settings.
type Settings struct {
	Location              *time.Location
	WeekStart             time.Weekday
	DayEndHour            int     // 1-24; "time left today" counts down to this hour
	SecondaryMuscleCredit float64 // 0-1; fraction of a set's volume credited to secondary muscles
	StepsSourcePriority   []string
}

// DefaultSettings returns the defaults, using loc as the time zone.
func DefaultSettings(loc *time.Location) Settings {
	return Settings{
		Location:              loc,
		WeekStart:             time.Monday,
		DayEndHour:            22,
		SecondaryMuscleCredit: 0.5,
	}
}

// Encode returns the stored string form of every setting.
func (s Settings) Encode() map[string]string {
	return map[string]string{
		SettingTimezone:              s.Location.String(),
		SettingWeekStart:             strings.ToLower(s.WeekStart.String()),
		SettingDayEndHour:            strconv.Itoa(s.DayEndHour),
		SettingSecondaryMuscleCredit: strconv.FormatFloat(s.SecondaryMuscleCredit, 'f', -1, 64),
		SettingStepsSourcePriority:   strings.Join(s.StepsSourcePriority, ","),
	}
}

// DecodeSettings parses stored settings. Missing keys keep their value from
// base; unknown keys are ignored.
func DecodeSettings(stored map[string]string, base Settings) (Settings, error) {
	s := base
	var v Validator
	if raw, ok := stored[SettingTimezone]; ok {
		loc, err := ParseTimezone(raw)
		if err != nil {
			v.Add(SettingTimezone, err.Error())
		}
		s.Location = loc
	}
	if raw, ok := stored[SettingWeekStart]; ok {
		wd, err := ParseWeekday(raw)
		if err != nil {
			v.Add(SettingWeekStart, err.Error())
		}
		s.WeekStart = wd
	}
	if raw, ok := stored[SettingDayEndHour]; ok {
		h, err := strconv.Atoi(raw)
		if err == nil {
			err = ValidateDayEndHour(h)
		}
		if err != nil {
			v.Add(SettingDayEndHour, "must be a whole hour from 1 to 24")
		}
		s.DayEndHour = h
	}
	if raw, ok := stored[SettingSecondaryMuscleCredit]; ok {
		c, err := strconv.ParseFloat(raw, 64)
		if err == nil {
			err = ValidateSecondaryMuscleCredit(c)
		}
		if err != nil {
			v.Add(SettingSecondaryMuscleCredit, "must be a number from 0 to 1")
		}
		s.SecondaryMuscleCredit = c
	}
	if raw, ok := stored[SettingStepsSourcePriority]; ok {
		var list []string
		if raw != "" {
			list = strings.Split(raw, ",")
		}
		p, err := NormalizeSourceList(list)
		if err != nil {
			v.Add(SettingStepsSourcePriority, err.Error())
		}
		s.StepsSourcePriority = p
	}
	return s, v.Err()
}

// ParseTimezone loads an IANA zone name. "Local" and "" are rejected so the
// result never depends on the host.
func ParseTimezone(name string) (*time.Location, error) {
	if name == "" || name == "Local" {
		return nil, fmt.Errorf("%q is not an IANA time zone name", name)
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("%q is not an IANA time zone name", name)
	}
	return loc, nil
}

// ParseWeekday accepts an English day name, case-insensitive ("monday").
func ParseWeekday(s string) (time.Weekday, error) {
	for d := time.Sunday; d <= time.Saturday; d++ {
		if strings.EqualFold(s, d.String()) {
			return d, nil
		}
	}
	return time.Monday, fmt.Errorf("%q is not a day of the week (monday ... sunday)", s)
}

// ValidateDayEndHour accepts 1-24.
func ValidateDayEndHour(h int) error {
	if h < 1 || h > 24 {
		return fmt.Errorf("must be from 1 to 24, got %d", h)
	}
	return nil
}

// ValidateSecondaryMuscleCredit accepts 0-1.
func ValidateSecondaryMuscleCredit(c float64) error {
	if math.IsNaN(c) || c < 0 || c > 1 {
		return fmt.Errorf("must be from 0 to 1")
	}
	return nil
}

// NormalizeSource lowercases and validates a data source name.
func NormalizeSource(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if !sourceRe.MatchString(s) {
		return "", fmt.Errorf("%q is not a valid source name (lowercase letters, digits, '_', '.', '-'; up to 64 characters)", s)
	}
	return s, nil
}

// NormalizeSourceList normalises each name and rejects duplicates.
func NormalizeSourceList(list []string) ([]string, error) {
	out := make([]string, 0, len(list))
	for _, raw := range list {
		s, err := NormalizeSource(raw)
		if err != nil {
			return nil, err
		}
		if slices.Contains(out, s) {
			return nil, fmt.Errorf("source %q is listed twice", s)
		}
		out = append(out, s)
	}
	return out, nil
}
