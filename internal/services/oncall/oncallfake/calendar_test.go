package oncallfake

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

const googleAddress = "https://calendar.google.com/calendar/ical/team/private-abc/basic.ics"

// calendarBody is one calendar rotation: no cadence, no people.
func calendarBody(name, calendar string) string {
	body := `{"name":"` + name + `","source":"calendar","participants":[]`
	if calendar != "" {
		body += `,"calendar":` + calendar
	}
	return body + `}`
}

// A calendar rotation stores its feed, never returns its address, and keeps
// it (and its anchor) across writes that send none.
func TestCalendarRotationKeepsItsFeed(t *testing.T) {
	f := newFake(t)
	created := call(t, f, http.MethodPost, "/v1/on-call/schedules", body(calendarBody("Primary",
		`{"url":"webcal://calendar.google.com/calendar/ical/team/private-abc/basic.ics#x","provider":"google_calendar"}`)))
	if created.status != http.StatusCreated {
		t.Fatalf("create: %d %v", created.status, created.body)
	}
	id := created.body["id"].(string)
	r := rotations(t, created)[0]
	feed, _ := r["calendar"].(map[string]any)
	if r["source"] != "calendar" || r["rotationType"] != "daily" || r["shiftMinutes"] != float64(1440) ||
		len(r["participants"].([]any)) != 0 || feed["urlHost"] != "calendar.google.com" ||
		feed["matchMode"] != matchEmail || feed["url"] != nil {
		t.Errorf("calendar rotation = %v", r)
	}
	if address, writes, ok := CalendarAddress(f, id, "primary"); !ok || address != googleAddress || writes != 1 {
		t.Errorf("stored address = %q, %d writes, %v", address, writes, ok)
	}

	// An update without an address keeps the stored one and the anchor; a
	// match mode sent replaces the stored one.
	res := call(t, f, http.MethodPatch, "/v1/on-call/schedules/"+id,
		`{"rotations":[`+calendarBody("Primary", `{"matchMode":"name_in_title"}`)+`]}`)
	after := rotations(t, res)[0]
	if res.status != http.StatusOK || after["id"] != r["id"] || after["anchorDate"] != r["anchorDate"] ||
		after["calendar"].(map[string]any)["matchMode"] != "name_in_title" {
		t.Errorf("update = %d %v", res.status, after)
	}
	if _, writes, _ := CalendarAddress(f, id, "Primary"); writes != 1 {
		t.Errorf("an update without an address sent one: %d writes", writes)
	}

	// Turned back to a cadence: the feed is gone, and turning it into a
	// calendar rotation again needs an address.
	call(t, f, http.MethodPatch, "/v1/on-call/schedules/"+id,
		`{"rotations":[`+rotationBody("Primary", `"rotationType":"daily"`, user(owner))+`]}`)
	if _, _, ok := CalendarAddress(f, id, "Primary"); ok {
		t.Error("a cadence rotation kept its feed")
	}
	res = call(t, f, http.MethodPatch, "/v1/on-call/schedules/"+id, `{"rotations":[`+calendarBody("Primary", "")+`]}`)
	if res.status != http.StatusBadRequest ||
		!strings.Contains(fmt.Sprint(res.body["message"]), "rotations.0.calendar.url is required") {
		t.Errorf("calendar again without an address: %d %v", res.status, res.body)
	}
}

func TestCalendarRotationRejects(t *testing.T) {
	f := newFake(t)
	cases := []struct {
		name, body, want string
	}{
		{"new feed without an address", body(calendarBody("A", `{"matchMode":"name_in_title"}`)), "rotations.0.calendar.url is required"},
		{"participants", body(`{"name":"A","source":"calendar","participants":[` + user(owner) + `],"calendar":{"url":"` + googleAddress + `"}}`), "rotations.0.participants must be empty for a calendar rotation"},
		{"unknown calendar key", body(calendarBody("A", `{"url":"`+googleAddress+`","urlHost":"x"}`)), "rotations.0.calendar.property urlHost should not exist"},
		{"http address", body(calendarBody("A", `{"url":"http://calendar.example.com/a.ics"}`)), "rotations.0.calendar.url is not a valid calendar address"},
		{"private host", body(calendarBody("A", `{"url":"https://127.0.0.1/a.ics"}`)), "rotations.0.calendar.url points at a private address"},
		{"link-local host", body(calendarBody("A", `{"url":"https://169.254.169.254/a.ics"}`)), "rotations.0.calendar.url points at a private address"},
		{"single-label host", body(calendarBody("A", `{"url":"https://calendar/a.ics"}`)), "rotations.0.calendar.url is on host calendar, which could not be resolved"},
		{"another service than the guide", body(calendarBody("A", `{"url":"https://calendar.example.com/a.ics","provider":"google_calendar"}`)), "rotations.0.calendar.url is not a Google Calendar address"},
		{"unknown match mode", body(calendarBody("A", `{"url":"`+googleAddress+`","matchMode":"guess"}`)), "rotations.0.calendar.matchMode must be one of"},
		{"calendar on a cadence rotation", body(`{"name":"A","rotationType":"daily","anchorDate":"2026-01-05T09:00:00Z","participants":[],"calendar":{"url":"` + googleAddress + `"}}`), "rotations.0.calendar is only read on a calendar rotation"},
		{"unknown source", body(`{"name":"A","source":"ical","rotationType":"daily","anchorDate":"2026-01-05T09:00:00Z","participants":[]}`), "rotations.0.source must be one of the following values: cadence, calendar"},
	}
	for _, tc := range cases {
		res := call(t, f, http.MethodPost, "/v1/on-call/schedules", tc.body)
		if res.status != http.StatusBadRequest {
			t.Errorf("%s: status %d", tc.name, res.status)
			continue
		}
		if !strings.Contains(fmt.Sprint(res.body["message"]), tc.want) {
			t.Errorf("%s: message %v, want %q", tc.name, res.body["message"], tc.want)
		}
	}
}
