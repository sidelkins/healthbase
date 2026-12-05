// SPDX-License-Identifier: AGPL-3.0-or-later

package webui

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/sidelkins/healthbase/internal/domain"
	"github.com/sidelkins/healthbase/internal/service"
)

// option is a <select> choice.
type option struct {
	Value, Label string
}

var metricOptions = []option{
	{string(domain.MetricStepsDaily), "Steps per day (steps)"},
	{string(domain.MetricCaloriesDaily), "Calories per day (kcal)"},
	{string(domain.MetricProteinDaily), "Protein per day (g)"},
	{string(domain.MetricLiftingVolumeWeekly), "Lifting volume per week (lb)"},
}

var kindOptions = []option{
	{string(domain.KindMin), "At least (min)"},
	{string(domain.KindMax), "At most (max)"},
	{string(domain.KindRange), "Between (range)"},
	{string(domain.KindBeatPrevious), "Beat last week (lifting only)"},
}

var weekdays = []string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"}

func muscleNames() []string {
	out := make([]string, len(domain.AllMuscles))
	for i, m := range domain.AllMuscles {
		out[i] = string(m)
	}
	return out
}

// ---- Dashboard ----

type metricRow struct {
	Label  string
	Status service.MetricStatus
	// Meter attributes: the bar runs from 0 to Max.
	Max, Value, Low, High, Optimum float64
}

func newMetricRow(label string, st service.MetricStatus) metricRow {
	row := metricRow{Label: label, Status: st, Value: st.Current}
	goal := 0.0
	if st.Goal != nil {
		goal = *st.Goal
	}
	if st.GoalMax != nil {
		goal = *st.GoalMax
	}
	row.Max = max(goal, st.Current, 1)
	row.Low, row.High, row.Optimum = row.Max, row.Max, row.Max
	if st.Kind != nil && (*st.Kind == string(domain.KindMax) || *st.Kind == string(domain.KindRange)) {
		// Green up to the ceiling, warning above it.
		row.Low, row.High, row.Optimum = 0, goal, 0
		if *st.Kind == string(domain.KindRange) {
			row.Low, row.Optimum = *st.Goal, *st.Goal
		}
	} else if st.Goal != nil {
		row.Low, row.Optimum = *st.Goal*0.999, *st.Goal
	}
	return row
}

type weekRow struct {
	service.MuscleWeekDelta
	Max float64
}

type dashboardData struct {
	Status   service.StatusToday
	Metrics  []metricRow
	Week     service.WeekDeltaView
	WeekRows []weekRow
	Sync     []service.SyncStatus
}

func (u *ui) dashboard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	st, err := u.Service.StatusToday(ctx)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	wd, err := u.Service.WeekDelta(ctx, service.WeekCurrent)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	syncs, err := u.Service.SyncStatuses(ctx)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	d := dashboardData{Status: st, Week: wd, Sync: syncs, Metrics: []metricRow{
		newMetricRow("Steps", st.Steps), newMetricRow("Calories", st.Calories), newMetricRow("Protein", st.Protein),
	}}
	for _, row := range wd.Rows {
		d.WeekRows = append(d.WeekRows, weekRow{MuscleWeekDelta: row, Max: max(row.ThisWeekSoFar, row.LastWeekTotal, 1)})
	}
	u.render(w, http.StatusOK, "dashboard", u.newPage(r, "Dashboard", "dashboard", d))
}

// ---- Goals ----

type goalForm struct {
	Metric, Kind, Target, TargetMax, Muscle, EffectiveFrom string
}

type goalsData struct {
	Today   string
	Current []service.GoalView
	History []service.GoalView
	Changes []service.ChangeEntry
	Form    goalForm
	Errors  fieldErrors
	Metrics []option
	Kinds   []option
	Muscles []string
}

const goalsPageChanges = 25

func (u *ui) goalsData(r *http.Request) (*goalsData, error) {
	gv, err := u.Service.Goals(r.Context(), true)
	if err != nil {
		return nil, err
	}
	changes, err := u.Service.ChangeLog(r.Context(), goalsPageChanges)
	if err != nil {
		return nil, err
	}
	return &goalsData{
		Today: gv.Date, Current: gv.Current, History: gv.History, Changes: changes, Errors: fieldErrors{},
		Metrics: metricOptions, Kinds: kindOptions, Muscles: muscleNames(),
		Form: goalForm{Metric: string(domain.MetricStepsDaily), Kind: string(domain.KindMin), EffectiveFrom: gv.Date},
	}, nil
}

func (u *ui) goalsPage(w http.ResponseWriter, r *http.Request) {
	d, err := u.goalsData(r)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	// ?metric=&muscle= starts the form from that goal.
	q := r.URL.Query()
	if m := q.Get("metric"); m != "" {
		d.Form.Metric, d.Form.Muscle = m, q.Get("muscle")
		for _, g := range d.Current {
			if g.Metric == m && deref(g.Muscle) == d.Form.Muscle {
				d.Form.Kind, d.Form.Target, d.Form.TargetMax = g.Kind, formNum(g.Target), formNum(g.TargetMax)
			}
		}
	}
	u.render(w, http.StatusOK, "goals", u.newPage(r, "Goals", "goals", d))
}

func (u *ui) setGoal(w http.ResponseWriter, r *http.Request) {
	f := goalForm{
		Metric: r.PostFormValue("metric"), Kind: r.PostFormValue("kind"), Target: strings.TrimSpace(r.PostFormValue("target")),
		TargetMax: strings.TrimSpace(r.PostFormValue("target_max")), Muscle: r.PostFormValue("muscle"),
		EffectiveFrom: strings.TrimSpace(r.PostFormValue("effective_from")),
	}
	in := service.GoalInput{Metric: f.Metric, Kind: f.Kind, Muscle: f.Muscle, EffectiveFrom: f.EffectiveFrom}
	fe := fieldErrors{}
	// The form always has every field; ignore the ones the kind doesn't use.
	if f.Kind != string(domain.KindBeatPrevious) {
		in.Target = parseNum(fe, "target", f.Target)
	}
	if f.Kind == string(domain.KindRange) {
		in.TargetMax = parseNum(fe, "target_max", f.TargetMax)
	}
	if f.Metric != string(domain.MetricLiftingVolumeWeekly) {
		in.Muscle = ""
	}
	if len(fe) == 0 {
		_, err := u.Service.SetGoal(r.Context(), service.ActorUI, in)
		if err == nil {
			redirect(w, r, "/ui/goals?ok=goal")
			return
		}
		var ok bool
		if fe, ok = asFieldErrors(err); !ok {
			u.fail(w, r, err)
			return
		}
	}
	d, err := u.goalsData(r)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	d.Form, d.Errors = f, fe
	p := u.newPage(r, "Goals", "goals", d)
	p.Error = "The goal was not saved. Check the highlighted fields."
	u.render(w, http.StatusUnprocessableEntity, "goals", p)
}

func (u *ui) clearGoal(w http.ResponseWriter, r *http.Request) {
	_, err := u.Service.ClearGoal(r.Context(), service.ActorUI, service.GoalClear{
		Metric: r.PostFormValue("metric"), Muscle: r.PostFormValue("muscle"), EffectiveFrom: r.PostFormValue("effective_from"),
	})
	if err == nil {
		redirect(w, r, "/ui/goals?ok=cleared")
		return
	}
	d, derr := u.goalsData(r)
	if derr != nil {
		u.fail(w, r, derr)
		return
	}
	p := u.newPage(r, "Goals", "goals", d)
	if fe, ok := asFieldErrors(err); ok {
		p.Error = "The goal was not removed: " + strings.Join(fe.messages(), "; ")
	} else if errors.Is(err, service.ErrNotFound) {
		p.Error = "The goal was not removed: there is no such goal in force."
	} else {
		u.fail(w, r, err)
		return
	}
	u.render(w, http.StatusUnprocessableEntity, "goals", p)
}

func (fe fieldErrors) messages() []string {
	out := make([]string, 0, len(fe))
	for f, m := range fe {
		out = append(out, f+" "+m)
	}
	slices.Sort(out)
	return out
}

// parseNum reads an optional number, accepting thousands separators.
func parseNum(fe fieldErrors, field, s string) *float64 {
	s = strings.NewReplacer(",", "", "_", "", " ", "").Replace(s)
	if s == "" {
		return nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		fe.add(field, "must be a number")
		return nil
	}
	return &v
}

func formNum(p *float64) string {
	if p == nil {
		return ""
	}
	return strconv.FormatFloat(*p, 'f', -1, 64)
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// ---- Settings ----

type settingsForm struct {
	Timezone, WeekStart, DayEndHour, SecondaryMuscleCredit, StepsSourcePriority string
}

type settingsData struct {
	Form     settingsForm
	Errors   fieldErrors
	Zones    []string
	Weekdays []string
}

func (u *ui) settingsData(f settingsForm, fe fieldErrors) *settingsData {
	zones := u.zones
	if f.Timezone != "" && !slices.Contains(zones, f.Timezone) {
		zones = append([]string{f.Timezone}, zones...) // keep a zone not in the list selectable
	}
	return &settingsData{Form: f, Errors: fe, Zones: zones, Weekdays: weekdays}
}

func (u *ui) settingsPage(w http.ResponseWriter, r *http.Request) {
	s, err := u.Service.Settings(r.Context())
	if err != nil {
		u.fail(w, r, err)
		return
	}
	f := settingsForm{
		Timezone: s.Timezone, WeekStart: s.WeekStart, DayEndHour: strconv.Itoa(s.DayEndHour),
		SecondaryMuscleCredit: strconv.FormatFloat(s.SecondaryMuscleCredit, 'f', -1, 64),
		StepsSourcePriority:   strings.Join(s.StepsSourcePriority, ", "),
	}
	u.render(w, http.StatusOK, "settings", u.newPage(r, "Settings", "settings", u.settingsData(f, fieldErrors{})))
}

func (u *ui) saveSettings(w http.ResponseWriter, r *http.Request) {
	f := settingsForm{
		Timezone: r.PostFormValue("timezone"), WeekStart: r.PostFormValue("week_start"),
		DayEndHour: strings.TrimSpace(r.PostFormValue("day_end_hour")), SecondaryMuscleCredit: strings.TrimSpace(r.PostFormValue("secondary_muscle_credit")),
		StepsSourcePriority: r.PostFormValue("steps_source_priority"),
	}
	fe := fieldErrors{}
	upd := service.SettingsUpdate{Timezone: &f.Timezone, WeekStart: &f.WeekStart}
	if h, err := strconv.Atoi(f.DayEndHour); err != nil {
		fe.add(domain.SettingDayEndHour, "must be a whole hour from 1 to 24")
	} else {
		upd.DayEndHour = &h
	}
	if c := parseNum(fe, domain.SettingSecondaryMuscleCredit, f.SecondaryMuscleCredit); c != nil {
		upd.SecondaryMuscleCredit = c
	} else if _, bad := fe[domain.SettingSecondaryMuscleCredit]; !bad {
		fe.add(domain.SettingSecondaryMuscleCredit, "must be a number from 0 to 1")
	}
	sources := []string{}
	for _, s := range strings.FieldsFunc(f.StepsSourcePriority, func(r rune) bool { return r == ',' || r == '\n' || r == '\r' }) {
		if s = strings.TrimSpace(s); s != "" {
			sources = append(sources, s)
		}
	}
	upd.StepsSourcePriority = &sources
	if len(fe) == 0 {
		_, err := u.Service.UpdateSettings(r.Context(), service.ActorUI, upd)
		if err == nil {
			redirect(w, r, "/ui/settings?ok=settings")
			return
		}
		var ok bool
		if fe, ok = asFieldErrors(err); !ok {
			u.fail(w, r, err)
			return
		}
	}
	p := u.newPage(r, "Settings", "settings", u.settingsData(f, fe))
	p.Error = "The settings were not saved. Check the highlighted fields."
	u.render(w, http.StatusUnprocessableEntity, "settings", p)
}

// ---- Exercises ----

type exercisesData struct {
	Query     string
	Unmapped  []service.UnmappedExercise
	Exercises []service.ExerciseView
	Total     int
}

func (u *ui) exercisesPage(w http.ResponseWriter, r *http.Request) {
	unmapped, err := u.Service.UnmappedExercises(r.Context())
	if err != nil {
		u.fail(w, r, err)
		return
	}
	all, err := u.Service.ListExercises(r.Context())
	if err != nil {
		u.fail(w, r, err)
		return
	}
	d := exercisesData{Query: strings.TrimSpace(r.URL.Query().Get("q")), Unmapped: unmapped, Total: len(all)}
	needle := domain.ExerciseKey(d.Query)
	for _, ex := range all {
		if needle == "" || strings.Contains(domain.ExerciseKey(ex.Name), needle) ||
			slices.ContainsFunc(ex.Aliases, func(a string) bool { return strings.Contains(domain.ExerciseKey(a), needle) }) {
			d.Exercises = append(d.Exercises, ex)
		}
	}
	u.render(w, http.StatusOK, "exercises", u.newPage(r, "Exercises", "exercises", d))
}

type muscleChoice struct {
	Muscle string
	Role   string // primary, secondary or ""
}

type exerciseData struct {
	Exercise service.ExerciseView
	Muscles  []muscleChoice
	Alias    string
	Errors   fieldErrors
}

func (u *ui) exerciseID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id < 1 {
		u.notFound(w, r)
		return 0, false
	}
	return id, true
}

func (u *ui) renderExercise(w http.ResponseWriter, r *http.Request, status int, id int64, d exerciseData, msg string) {
	ex, err := u.Service.Exercise(r.Context(), id)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	d.Exercise = ex
	if d.Muscles == nil {
		for _, m := range muscleNames() {
			c := muscleChoice{Muscle: m}
			switch {
			case slices.Contains(ex.Primary, m):
				c.Role = string(domain.RolePrimary)
			case slices.Contains(ex.Secondary, m):
				c.Role = string(domain.RoleSecondary)
			}
			d.Muscles = append(d.Muscles, c)
		}
	}
	if d.Errors == nil {
		d.Errors = fieldErrors{}
	}
	p := u.newPage(r, ex.Name, "exercises", d)
	p.Error = msg
	u.render(w, status, "exercise", p)
}

func (u *ui) exercisePage(w http.ResponseWriter, r *http.Request) {
	if id, ok := u.exerciseID(w, r); ok {
		u.renderExercise(w, r, http.StatusOK, id, exerciseData{}, "")
	}
}

func (u *ui) saveMuscles(w http.ResponseWriter, r *http.Request) {
	id, ok := u.exerciseID(w, r)
	if !ok {
		return
	}
	var in service.ExerciseMusclesInput
	var choices []muscleChoice
	for _, m := range muscleNames() {
		role := r.PostFormValue("m_" + m)
		switch role {
		case string(domain.RolePrimary):
			in.Primary = append(in.Primary, m)
		case string(domain.RoleSecondary):
			in.Secondary = append(in.Secondary, m)
		default:
			role = ""
		}
		choices = append(choices, muscleChoice{Muscle: m, Role: role})
	}
	_, err := u.Service.SetExerciseMuscles(r.Context(), service.ActorUI, id, in)
	if err == nil {
		redirect(w, r, "/ui/exercises/"+strconv.FormatInt(id, 10)+"?ok=muscles")
		return
	}
	fe, isValidation := asFieldErrors(err)
	if !isValidation {
		u.fail(w, r, err)
		return
	}
	u.renderExercise(w, r, http.StatusUnprocessableEntity, id, exerciseData{Muscles: choices, Errors: fe},
		"The muscles were not saved: "+strings.Join(fe.messages(), "; "))
}

func (u *ui) addAlias(w http.ResponseWriter, r *http.Request) {
	id, ok := u.exerciseID(w, r)
	if !ok {
		return
	}
	alias := r.PostFormValue("alias")
	_, err := u.Service.AddExerciseAlias(r.Context(), service.ActorUI, id, alias)
	if err == nil {
		redirect(w, r, "/ui/exercises/"+strconv.FormatInt(id, 10)+"?ok=alias")
		return
	}
	fe, isValidation := asFieldErrors(err)
	if !isValidation {
		u.fail(w, r, err)
		return
	}
	u.renderExercise(w, r, http.StatusUnprocessableEntity, id, exerciseData{Alias: alias, Errors: fe}, "The alias was not added.")
}

func (u *ui) removeAlias(w http.ResponseWriter, r *http.Request) {
	id, ok := u.exerciseID(w, r)
	if !ok {
		return
	}
	if _, err := u.Service.RemoveExerciseAlias(r.Context(), service.ActorUI, id, r.PostFormValue("alias")); err != nil {
		u.fail(w, r, err)
		return
	}
	redirect(w, r, "/ui/exercises/"+strconv.FormatInt(id, 10)+"?ok=unalias")
}

// ---- Tokens ----

type tokenRow struct {
	Name   string
	Scopes []string
}

func (u *ui) tokensPage(w http.ResponseWriter, r *http.Request) {
	var rows []tokenRow
	for _, p := range u.Tokens.Principals() {
		row := tokenRow{Name: p.Name}
		for _, s := range p.Scopes {
			row.Scopes = append(row.Scopes, string(s))
		}
		rows = append(rows, row)
	}
	u.render(w, http.StatusOK, "tokens", u.newPage(r, "Tokens", "tokens", rows))
}

// ---- Template helpers ----

// localTime formats t for tables.
func localTime(t time.Time) string {
	return t.Format("Mon 2 Jan 2006, 15:04")
}
