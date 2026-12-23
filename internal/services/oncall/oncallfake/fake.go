// Package oncallfake mirrors the `/v1/on-call/schedules` API (contract §5,
// ADR 0041) inside acctest.FakeAPI: a schedule and its rotations.
//
// It is an independent reading of the contract: it does not import the oncall
// package, so a wire mistake in the provider (a json tag, a field it forgets
// to send, a key /v1 does not accept) fails the tests. Request bodies are
// parsed strictly: unknown keys answer 400, at every level — a rotation
// field at the top level with the platform's "moved into rotations[]", the
// derived `handoffTime` and `rotationLengthDays` too. A write of
// `rotations` replaces them all; a rotation without an id keeps the id of
// the stored rotation with the same name. A calendar rotation (calendar.go)
// keeps its feed's address, never returned.
//
// Who is on call is not the fake's to compute: the provider only copies it.
// `respondersNow` lists the holder of each rotation, its active windows,
// team members and vacations left out, and `nextChangeAt` is null.
package oncallfake

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mihari-inc/terraform-provider-mihari/internal/acctest"
)

const (
	stateKey = "oncall"

	// PublicBaseURL is the fake's PUBLIC_BASE_URL (the platform default).
	PublicBaseURL = "http://localhost:3000"

	kindSchedule    = "on_call_schedule"
	maxName         = 120
	maxRotations    = 10
	maxRotationName = 80
	maxParticipants = 50
	maxWindows      = 14
	minShift        = 15
	maxShift        = 525600
	dailyShift      = 1440
	wireTime        = "2006-01-02T15:04:05.000Z07:00"
	day             = 24 * time.Hour
	// anchorMaxAhead is how far ahead a first hand-off may be: a leap year.
	anchorMaxAhead = 366 * day
)

var (
	colors   = []string{"aqua", "violet", "green", "amber", "coral"}
	rotTypes = []string{"daily", "weekly", "custom"}

	scheduleKeys = keys("name", "color", "timezone", "rotations")
	movedKeys    = keys("rotationType", "byDays", "shiftMinutes", "anchorDate", "participants")
	derivedKeys  = map[string]string{
		"handoffTime":        "handoffTime is derived from anchorDate and timezone and cannot be set",
		"rotationLengthDays": "rotationLengthDays is derived from rotationType and shiftMinutes and cannot be set",
	}
	rotationKeys    = keys("id", "name", "rotationType", "byDays", "shiftMinutes", "anchorDate", "participants", "activeWindows", "source", "calendar")
	participantKeys = keys("type", "id")
	windowKeys      = keys("days", "from", "to")

	goWeekday = map[time.Weekday]string{
		time.Monday: "MO", time.Tuesday: "TU", time.Wednesday: "WE", time.Thursday: "TH",
		time.Friday: "FR", time.Saturday: "SA", time.Sunday: "SU",
	}
)

func keys(names ...string) map[string]bool {
	out := map[string]bool{}
	for _, n := range names {
		out[n] = true
	}
	return out
}

// ── stored objects and response shape ─────────────────────────────────────

type participant struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

type window struct {
	Days []string `json:"days"`
	From string   `json:"from"`
	To   string   `json:"to"`
}

type rotation struct {
	ID                 string
	Name               string
	RotationType       string
	ByDays             []string
	ShiftMinutes       *int64
	RotationLengthDays int64
	Anchor             time.Time
	Participants       []participant
	Windows            []window
	Source             string
	// Feed is a calendar rotation's; write is what a write sent of it.
	Feed  *feed
	write *feedWrite
}

type schedule struct {
	ID        string
	Name      string
	Color     string
	Timezone  string
	Rotations []rotation
	ICSToken  string
	CreatedAt string
	UpdatedAt string
}

type rotationView struct {
	ID                 string        `json:"id"`
	Name               string        `json:"name"`
	RotationType       string        `json:"rotationType"`
	ByDays             []string      `json:"byDays"`
	ShiftMinutes       *int64        `json:"shiftMinutes"`
	RotationLengthDays int64         `json:"rotationLengthDays"`
	AnchorDate         string        `json:"anchorDate"`
	HandoffTime        string        `json:"handoffTime"`
	Participants       []participant `json:"participants"`
	ActiveWindows      []window      `json:"activeWindows"`
	Source             string        `json:"source"`
	Calendar           *feedView     `json:"calendar"`
}

type responder struct {
	UserID   string `json:"userId"`
	Name     string `json:"name"`
	Pageable bool   `json:"pageable"`
}

type view struct {
	ID            string         `json:"id"`
	Name          string         `json:"name"`
	Color         string         `json:"color"`
	Timezone      string         `json:"timezone"`
	Rotations     []rotationView `json:"rotations"`
	ICSURL        string         `json:"icsUrl"`
	RespondersNow []responder    `json:"respondersNow"`
	NextChangeAt  *string        `json:"nextChangeAt"`
	CreatedAt     string         `json:"createdAt"`
	UpdatedAt     string         `json:"updatedAt"`
}

type store struct {
	schedules map[string]schedule
}

func getStore(f *acctest.FakeAPI) *store {
	return acctest.State(f, stateKey, func() *store {
		return &store{schedules: map[string]schedule{}}
	})
}

// Register installs the on-call routes and the "on_call_schedule" lookup.
func Register(f *acctest.FakeAPI) {
	f.RegisterLookup(kindSchedule, func(id string) (string, bool) {
		s, ok := getStore(f).schedules[id]
		return s.Name, ok
	})

	f.Handle("GET /v1/on-call/schedules", func(w http.ResponseWriter, r *http.Request) {
		name, filtered := r.URL.Query()["name"]
		now := clock(f)
		out := []view{}
		for _, s := range getStore(f).schedules {
			if filtered && s.Name != name[0] {
				continue
			}
			out = append(out, render(f, s, now))
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].Name != out[j].Name {
				return out[i].Name < out[j].Name
			}
			return out[i].ID < out[j].ID
		})
		acctest.WriteJSON(w, http.StatusOK, out)
	})

	f.Handle("POST /v1/on-call/schedules", func(w http.ResponseWriter, r *http.Request) {
		in, ok := readInput(w, r)
		if !ok {
			return
		}
		var errs []string
		for _, key := range []string{"name", "rotations"} {
			if !in.has(key) {
				errs = append(errs, key+" should not be empty")
			}
		}
		if len(errs) > 0 {
			acctest.WriteError(w, http.StatusBadRequest, errs...)
			return
		}
		s, errs := merge(f, schedule{Color: "aqua", Timezone: "UTC"}, in)
		if len(errs) > 0 {
			acctest.WriteError(w, http.StatusBadRequest, errs...)
			return
		}
		s.ID = f.NewID()
		s.ICSToken = f.NewID()
		s.CreatedAt = f.Now()
		s.UpdatedAt = s.CreatedAt
		getStore(f).schedules[s.ID] = s
		acctest.WriteJSON(w, http.StatusCreated, render(f, s, clock(f)))
	})

	f.Handle("GET /v1/on-call/schedules/{id}", func(w http.ResponseWriter, r *http.Request) {
		s, ok := find(f, w, r)
		if !ok {
			return
		}
		acctest.WriteJSON(w, http.StatusOK, render(f, s, clock(f)))
	})

	f.Handle("PATCH /v1/on-call/schedules/{id}", func(w http.ResponseWriter, r *http.Request) {
		stored, ok := find(f, w, r)
		if !ok {
			return
		}
		in, ok := readInput(w, r)
		if !ok {
			return
		}
		s, errs := merge(f, stored, in)
		if len(errs) > 0 {
			acctest.WriteError(w, http.StatusBadRequest, errs...)
			return
		}
		s.UpdatedAt = f.Now()
		getStore(f).schedules[s.ID] = s
		acctest.WriteJSON(w, http.StatusOK, render(f, s, clock(f)))
	})

	f.Handle("DELETE /v1/on-call/schedules/{id}", func(w http.ResponseWriter, r *http.Request) {
		s, ok := find(f, w, r)
		if !ok {
			return
		}
		if refs := f.ReferencedBy(kindSchedule, s.ID); len(refs) > 0 {
			acctest.WriteError(w, http.StatusConflict,
				"On-call schedule is used by escalation policies: "+strings.Join(refs, ", "))
			return
		}
		delete(getStore(f).schedules, s.ID)
		acctest.WriteJSON(w, http.StatusNoContent, nil)
	})
}

func find(f *acctest.FakeAPI, w http.ResponseWriter, r *http.Request) (schedule, bool) {
	id, ok := acctest.PathID(w, r, "id")
	if !ok {
		return schedule{}, false
	}
	// Postgres compares uuid values case-insensitively.
	s, found := getStore(f).schedules[strings.ToLower(id)]
	if !found {
		acctest.NotFound(w, "On-call schedule", id)
		return schedule{}, false
	}
	return s, true
}

func clock(f *acctest.FakeAPI) time.Time {
	now, err := time.Parse(time.RFC3339Nano, f.Now())
	if err != nil {
		return time.Now().UTC()
	}
	return now
}

// ── request parsing ───────────────────────────────────────────────────────

type input map[string]json.RawMessage

func (in input) has(key string) bool { _, ok := in[key]; return ok }

func (in input) isNull(key string) bool { return strings.TrimSpace(string(in[key])) == "null" }

func readInput(w http.ResponseWriter, r *http.Request) (input, bool) {
	var in input
	if !acctest.ReadJSON(w, r, &in) {
		return nil, false
	}
	var errs []string
	for key := range in {
		switch {
		case movedKeys[key]:
			errs = append(errs, key+" moved into rotations[]: each rotation of the schedule has its own")
		case derivedKeys[key] != "":
			errs = append(errs, derivedKeys[key])
		case !scheduleKeys[key]:
			errs = append(errs, "property "+key+" should not exist")
		}
	}
	if len(errs) > 0 {
		sort.Strings(errs)
		acctest.WriteError(w, http.StatusBadRequest, errs...)
		return nil, false
	}
	return in, true
}

// unknownKeys names the keys of obj that allowed does not list.
func unknownKeys(obj input, allowed map[string]bool, at string) []string {
	var errs []string
	for key := range obj {
		if !allowed[key] {
			errs = append(errs, at+"property "+key+" should not exist")
		}
	}
	sort.Strings(errs)
	return errs
}

// decode reads key into out; a JSON null on a NOT NULL field is a 400.
func decode(in input, key string, out any, nullable bool, errs *[]string, at string) (present bool) {
	if !in.has(key) {
		return false
	}
	if in.isNull(key) {
		if !nullable {
			*errs = append(*errs, at+key+" should not be null")
		}
		return false
	}
	if err := json.Unmarshal(in[key], out); err != nil {
		*errs = append(*errs, fmt.Sprintf("%s%s has an invalid type: %v", at, key, err))
		return false
	}
	return true
}

// merge applies a create/patch body over base and returns the result — or
// the validation messages (400).
func merge(f *acctest.FakeAPI, base schedule, in input) (schedule, []string) {
	s := base
	var errs []string

	var name string
	if decode(in, "name", &name, false, &errs, "") {
		name = strings.TrimSpace(name)
		if n := utf8.RuneCountInString(name); n < 1 || n > maxName {
			errs = append(errs, fmt.Sprintf("name must be between 1 and %d characters", maxName))
		}
		s.Name = name
	}
	var color string
	if decode(in, "color", &color, false, &errs, "") {
		if !contains(colors, color) {
			errs = append(errs, "color must be one of the following values: "+strings.Join(colors, ", "))
		}
		s.Color = color
	}
	var tz string
	if decode(in, "timezone", &tz, false, &errs, "") {
		if !acctest.IsTimezone(tz) {
			errs = append(errs, "timezone must be a valid IANA time zone")
		}
		s.Timezone = tz
	}
	var raw []input
	if decode(in, "rotations", &raw, false, &errs, "") {
		rotations, rerrs := rotationsFromWrite(f, raw, base.Rotations)
		errs = append(errs, rerrs...)
		s.Rotations = rotations
	}
	if len(errs) > 0 {
		return base, errs
	}
	return s, nil
}

// rotationsFromWrite reads every rotation of a write, by the platform's rules.
func rotationsFromWrite(f *acctest.FakeAPI, raw []input, stored []rotation) ([]rotation, []string) {
	if len(raw) < 1 || len(raw) > maxRotations {
		return nil, []string{fmt.Sprintf("rotations must contain between 1 and %d elements", maxRotations)}
	}
	ids := keptIDs(raw, stored)
	names := map[string]bool{}
	var errs []string
	out := make([]rotation, 0, len(raw))
	for i, in := range raw {
		at := fmt.Sprintf("rotations.%d.", i)
		r, rerrs := readRotation(f, in, at)
		errs = append(errs, rerrs...)
		key := strings.ToLower(r.Name)
		if names[key] {
			errs = append(errs, at+"name is already used by another rotation of this schedule")
		}
		names[key] = true
		r.ID = f.NewID()
		kept, isKept := findByID(stored, ids[i])
		if isKept {
			r.ID = kept.ID
			// Only a moved anchor is bounded: the stored one sent back is accepted.
			if r.Anchor.Equal(kept.Anchor) {
				errs = dropAnchorError(errs, at)
			}
		}
		if r.Source == sourceCalendar {
			var feedErrors []string
			r, feedErrors = calendarFromWrite(f, r, kept, isKept, at)
			errs = append(errs, feedErrors...)
		}
		out = append(out, r)
	}
	return out, errs
}

// keptIDs is the stored rotation id each rotation of a write keeps: the id it
// sends, else the stored rotation of the same name (case ignored) that no
// rotation of the write claims by its id.
func keptIDs(raw []input, stored []rotation) []string {
	sent := make([]string, len(raw))
	claimed := map[string]bool{}
	for i, in := range raw {
		var id string
		if in.has("id") && json.Unmarshal(in["id"], &id) == nil {
			sent[i] = strings.ToLower(id)
			claimed[sent[i]] = true
		}
	}
	byName := map[string]string{}
	for _, r := range stored {
		if !claimed[r.ID] {
			byName[strings.ToLower(r.Name)] = r.ID
		}
	}
	for i, in := range raw {
		if sent[i] != "" {
			continue
		}
		var name string
		_ = json.Unmarshal(in["name"], &name)
		key := strings.ToLower(strings.TrimSpace(name))
		sent[i] = byName[key]
		delete(byName, key)
	}
	return sent
}

func findByID(stored []rotation, id string) (rotation, bool) {
	for _, r := range stored {
		if id != "" && r.ID == id {
			return r, true
		}
	}
	return rotation{}, false
}

func dropAnchorError(errs []string, at string) []string {
	out := errs[:0:0]
	for _, e := range errs {
		if e != at+"anchorDate must be within a year from now" {
			out = append(out, e)
		}
	}
	return out
}

// readRotation parses and normalizes one rotation; the anchor bound is
// checked against the fake's clock (and lifted by the caller for a kept one).
func readRotation(f *acctest.FakeAPI, in input, at string) (rotation, []string) {
	errs := unknownKeys(in, rotationKeys, at)
	r := rotation{ByDays: []string{}, Source: readSource(in, at, &errs)}
	r.Name = readRotationIdentity(in, at, &errs)
	if r.Source == sourceCalendar {
		r = readCalendarRotation(r, in, at, &errs)
		return r, errs
	}
	if in.has("calendar") && !in.isNull("calendar") {
		errs = append(errs, at+"calendar is only read on a calendar rotation (source 'calendar')")
	}
	for _, key := range []string{"rotationType", "anchorDate", "participants"} {
		if !in.has(key) {
			errs = append(errs, at+key+" should not be empty")
		}
	}
	if decode(in, "rotationType", &r.RotationType, false, &errs, at) && !contains(rotTypes, r.RotationType) {
		errs = append(errs, at+"rotationType must be one of the following values: "+strings.Join(rotTypes, ", "))
	}
	var anchor string
	if decode(in, "anchorDate", &anchor, false, &errs, at) {
		t, err := time.Parse(time.RFC3339Nano, anchor)
		if err != nil {
			errs = append(errs, at+"anchorDate must be a valid ISO 8601 date string with an offset")
		}
		r.Anchor = t.UTC().Truncate(time.Millisecond)
		if err == nil && r.Anchor.Sub(clock(f)) > anchorMaxAhead {
			errs = append(errs, at+"anchorDate must be within a year from now")
		}
	}
	if decode(in, "byDays", &r.ByDays, true, &errs, at) && !allWeekdays(r.ByDays) {
		errs = append(errs, at+"each value in byDays must be one of the following values: "+strings.Join(acctest.Weekdays, ", "))
	}
	var minutes int64
	if decode(in, "shiftMinutes", &minutes, true, &errs, at) {
		if minutes < minShift || minutes > maxShift {
			errs = append(errs, fmt.Sprintf("%sshiftMinutes must be between %d and %d", at, minShift, maxShift))
		}
		r.ShiftMinutes = &minutes
	}
	var participants []input
	if decode(in, "participants", &participants, false, &errs, at) {
		var perrs []string
		r.Participants, perrs = readParticipants(f, participants, at)
		errs = append(errs, perrs...)
	}
	var windows []input
	if decode(in, "activeWindows", &windows, true, &errs, at) {
		var werrs []string
		r.Windows, werrs = readWindows(windows, at)
		errs = append(errs, werrs...)
	}
	r, cerrs := normalize(r, at)
	return r, append(errs, cerrs...)
}

// readRotationIdentity reads a rotation's id (checked, not kept: the caller
// matches it) and returns its name, trimmed.
func readRotationIdentity(in input, at string, errs *[]string) string {
	if !in.has("name") {
		*errs = append(*errs, at+"name should not be empty")
	}
	var id string
	if decode(in, "id", &id, false, errs, at) && !acctest.IsUUID(id) {
		*errs = append(*errs, at+"id must be a UUID")
	}
	var name string
	if decode(in, "name", &name, false, errs, at) {
		name = strings.TrimSpace(name)
		if n := utf8.RuneCountInString(name); n < 1 || n > maxRotationName {
			*errs = append(*errs, fmt.Sprintf("%sname must be between 1 and %d characters", at, maxRotationName))
		}
	}
	return name
}

// readParticipants resolves participants as the platform does: a user is the
// user id of an active member or the member id of a pending invitation (the
// member id of a member with an account is refused), a team one the
// organization holds.
func readParticipants(f *acctest.FakeAPI, raw []input, at string) ([]participant, []string) {
	if len(raw) > maxParticipants {
		return nil, []string{fmt.Sprintf("%sparticipants must contain no more than %d elements", at, maxParticipants)}
	}
	var errs []string
	out := make([]participant, 0, len(raw))
	for j, in := range raw {
		pat := fmt.Sprintf("%sparticipants.%d.", at, j)
		errs = append(errs, unknownKeys(in, participantKeys, pat)...)
		var p participant
		decode(in, "type", &p.Type, false, &errs, pat)
		if decode(in, "id", &p.ID, false, &errs, pat) && !acctest.IsUUID(p.ID) {
			errs = append(errs, pat+"id must be a UUID")
			continue
		}
		// Postgres compares uuid values case-insensitively.
		p.ID = strings.ToLower(p.ID)
		name, refusal := resolve(f, p.Type, p.ID)
		if refusal != "" {
			errs = append(errs, fmt.Sprintf("%sparticipants.%d %s", at, j, refusal))
			continue
		}
		p.Name = name
		out = append(out, p)
	}
	return out, errs
}

// resolve returns the participant's name, or why it is refused.
func resolve(f *acctest.FakeAPI, typ, id string) (name, refusal string) {
	switch typ {
	case "user":
		if name, ok := f.ActiveUser(id); ok {
			return name, ""
		}
		for _, m := range f.Members {
			switch {
			case m.Status == "invited" && m.UserID == nil && m.ID == id:
				return m.Email, ""
			case m.Status == "active" && m.UserID != nil && m.ID == id:
				return "", "is the member id of a member with an account: name them by their userId " + *m.UserID
			}
		}
	case "team":
		if name, ok := f.Lookup("team", id); ok {
			return name, ""
		}
	}
	return "", "is not a member or a team of this organization"
}

func readWindows(raw []input, at string) ([]window, []string) {
	if len(raw) > maxWindows {
		return nil, []string{fmt.Sprintf("%sactiveWindows must contain no more than %d elements", at, maxWindows)}
	}
	var errs []string
	out := make([]window, 0, len(raw))
	for j, in := range raw {
		wat := fmt.Sprintf("%sactiveWindows.%d.", at, j)
		errs = append(errs, unknownKeys(in, windowKeys, wat)...)
		var w window
		if decode(in, "days", &w.Days, false, &errs, wat) && (len(w.Days) == 0 || !allWeekdays(w.Days)) {
			errs = append(errs, wat+"days must hold weekday codes, at least one")
		}
		for _, field := range []struct {
			key string
			out *string
		}{{"from", &w.From}, {"to", &w.To}} {
			if decode(in, field.key, field.out, false, &errs, wat) && minutesOfDay(*field.out) < 0 {
				errs = append(errs, wat+field.key+" must be HH:MM (24h)")
			}
		}
		w.Days = acctest.Ordered(w.Days, acctest.Weekdays)
		out = append(out, w)
	}
	return out, errs
}

// normalize applies the cadence rules to one rotation.
func normalize(r rotation, at string) (rotation, []string) {
	var errs []string
	switch r.RotationType {
	case "weekly":
		if len(r.ByDays) == 0 {
			errs = append(errs, at+"byDays is required (at least one weekday) when rotationType is weekly")
		}
		if r.ShiftMinutes != nil {
			errs = append(errs, at+"shiftMinutes must be null or absent when rotationType is weekly")
		}
		r.ByDays = acctest.Ordered(r.ByDays, acctest.Weekdays)
		r.RotationLengthDays = 7
	case "daily":
		if len(r.ByDays) > 0 {
			errs = append(errs, at+"byDays must be empty or absent when rotationType is daily")
		}
		if r.ShiftMinutes != nil && *r.ShiftMinutes != dailyShift {
			errs = append(errs, fmt.Sprintf("%sshiftMinutes must be %d (or absent) when rotationType is daily", at, dailyShift))
		}
		daily := int64(dailyShift)
		r.ShiftMinutes = &daily
		r.ByDays = []string{}
		r.RotationLengthDays = 1
	case "custom":
		if r.ShiftMinutes == nil {
			errs = append(errs, at+"shiftMinutes is required when rotationType is custom")
		}
		if len(r.ByDays) > 0 {
			errs = append(errs, at+"byDays must be empty or absent when rotationType is custom")
		}
		r.ByDays = []string{}
		if r.ShiftMinutes != nil {
			r.RotationLengthDays = int64(math.Max(1, math.Round(float64(*r.ShiftMinutes)/dailyShift)))
		}
	}
	return r, errs
}

// ── response ──────────────────────────────────────────────────────────────

func render(f *acctest.FakeAPI, s schedule, now time.Time) view {
	rotations := make([]rotationView, 0, len(s.Rotations))
	for _, r := range s.Rotations {
		windows := append([]window{}, r.Windows...)
		rotations = append(rotations, rotationView{
			ID:                 r.ID,
			Name:               r.Name,
			RotationType:       r.RotationType,
			ByDays:             append([]string{}, r.ByDays...),
			ShiftMinutes:       r.ShiftMinutes,
			RotationLengthDays: r.RotationLengthDays,
			AnchorDate:         r.Anchor.UTC().Format(wireTime),
			HandoffTime:        r.Anchor.In(zone(s.Timezone)).Format("15:04"),
			Participants:       append([]participant{}, r.Participants...),
			ActiveWindows:      windows,
			Source:             r.Source,
			Calendar:           renderFeed(r),
		})
	}
	return view{
		ID:            s.ID,
		Name:          s.Name,
		Color:         s.Color,
		Timezone:      s.Timezone,
		Rotations:     rotations,
		ICSURL:        PublicBaseURL + "/on-call/ical/" + s.ICSToken,
		RespondersNow: holders(f, s, now),
		CreatedAt:     s.CreatedAt,
		UpdatedAt:     s.UpdatedAt,
	}
}

// holders lists the user holding each rotation at t, each once; a team
// holds the pager for nobody here.
func holders(f *acctest.FakeAPI, s schedule, t time.Time) []responder {
	out := []responder{}
	seen := map[string]bool{}
	for _, r := range s.Rotations {
		if len(r.Participants) == 0 {
			continue
		}
		count := handoffs(r, t)
		holder := r.Participants[0]
		if count > 0 {
			holder = r.Participants[(count-1)%len(r.Participants)]
		}
		if holder.Type != "user" || seen[holder.ID] {
			continue
		}
		seen[holder.ID] = true
		_, pageable := f.ActiveUser(holder.ID)
		out = append(out, responder{UserID: holder.ID, Name: holder.Name, Pageable: pageable})
	}
	return out
}

// handoffs counts the hand-offs at or before now. Shift k goes to
// participants[k mod n]; before the anchor the first participant is on call.
//
// Weekly rotations hand off on each listed weekday at the anchor's time of
// day, with weekdays evaluated in UTC (the platform's rotation engine runs in
// UTC and documents it on the API): the schedule's timezone only affects the
// derived handoffTime and the active windows.
func handoffs(r rotation, now time.Time) int {
	if now.Before(r.Anchor) {
		return 0
	}
	if r.RotationType == "weekly" && len(r.ByDays) > 0 {
		count := 0
		for at := r.Anchor; !at.After(now); at = at.Add(day) {
			if contains(r.ByDays, goWeekday[at.UTC().Weekday()]) {
				count++
			}
		}
		return count
	}
	return int(now.Sub(r.Anchor)/shiftOf(r)) + 1
}

func shiftOf(r rotation) time.Duration {
	minutes := r.RotationLengthDays * dailyShift
	if r.ShiftMinutes != nil {
		minutes = *r.ShiftMinutes
	}
	return time.Duration(max(minutes, 1)) * time.Minute
}

// minutesOfDay reads "HH:MM" (24h); -1 when malformed.
func minutesOfDay(s string) int {
	var h, m int
	if len(s) != 5 || s[2] != ':' {
		return -1
	}
	if _, err := fmt.Sscanf(s, "%02d:%02d", &h, &m); err != nil || h > 23 || m > 59 {
		return -1
	}
	return h*60 + m
}

func zone(tz string) *time.Location {
	loc, err := time.LoadLocation(tz)
	if err != nil || tz == "" {
		return time.UTC
	}
	return loc
}

func allWeekdays(days []string) bool {
	for _, d := range days {
		if !contains(acctest.Weekdays, d) {
			return false
		}
	}
	return true
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
