package oncallfake

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mihari-inc/terraform-provider-mihari/internal/acctest"
)

type response struct {
	status int
	body   map[string]any
	list   []map[string]any
}

func call(t *testing.T, f *acctest.FakeAPI, method, path, body string) response {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = bytes.NewBufferString(body)
	}
	req, err := http.NewRequest(method, f.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+f.Token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	out := response{status: res.StatusCode}
	if len(raw) > 0 {
		if raw[0] == '[' {
			if err := json.Unmarshal(raw, &out.list); err != nil {
				t.Fatalf("decoding %s: %v", raw, err)
			}
		} else if err := json.Unmarshal(raw, &out.body); err != nil {
			t.Fatalf("decoding %s: %v", raw, err)
		}
	}
	return out
}

func newFake(t *testing.T) *acctest.FakeAPI {
	t.Helper()
	return acctest.NewFakeAPI(t, Register)
}

const (
	owner       = acctest.FakeOwnerUserID
	responderID = acctest.FakeResponderID
	// invite is the member id of the seeded pending invitation.
	invite = "00000000-0000-4000-a000-000000000003"
	team   = "7c3d4e5f-6a7b-4c8d-8e9f-1a2b3c4d5e6f"
)

// withTeam registers the organization's one team.
func withTeam(f *acctest.FakeAPI) {
	f.RegisterLookup("team", func(id string) (string, bool) { return "Platform", id == team })
}

func user(id string) string { return `{"type":"user","id":"` + id + `"}` }

// rot renders one rotation body: name, cadence fields, participants.
func rotationBody(name, cadence string, participants ...string) string {
	return `{"name":"` + name + `","anchorDate":"2026-01-05T09:00:00+01:00",` + cadence +
		`,"participants":[` + strings.Join(participants, ",") + `]}`
}

func body(rotations ...string) string {
	return `{"name":"Payments","timezone":"Europe/Paris","rotations":[` + strings.Join(rotations, ",") + `]}`
}

func rotations(t *testing.T, res response) []map[string]any {
	t.Helper()
	list, ok := res.body["rotations"].([]any)
	if !ok {
		t.Fatalf("no rotations in %v", res.body)
	}
	out := make([]map[string]any, 0, len(list))
	for _, r := range list {
		out = append(out, r.(map[string]any))
	}
	return out
}

func TestCreateNormalizesRotations(t *testing.T) {
	f := newFake(t)
	withTeam(f)
	res := call(t, f, http.MethodPost, "/v1/on-call/schedules", body(
		rotationBody("Weekdays", `"rotationType":"weekly","byDays":["TH","MO","TH"],"shiftMinutes":null,"activeWindows":[{"days":["FR","MO"],"from":"09:00","to":"18:00"}]`,
			user(owner), `{"type":"team","id":"`+strings.ToUpper(team)+`"}`),
		rotationBody("Nights", `"rotationType":"daily"`, user(invite)),
		rotationBody("Half days", `"rotationType":"custom","shiftMinutes":720`, user(responderID)),
	))
	if res.status != http.StatusCreated {
		t.Fatalf("create: %d %v", res.status, res.body)
	}
	got := rotations(t, res)
	want := []map[string]any{
		{"name": "Weekdays", "rotationType": "weekly", "byDays": []any{"MO", "TH"}, "shiftMinutes": nil, "rotationLengthDays": 7.0},
		{"name": "Nights", "rotationType": "daily", "byDays": []any{}, "shiftMinutes": 1440.0, "rotationLengthDays": 1.0},
		{"name": "Half days", "rotationType": "custom", "byDays": []any{}, "shiftMinutes": 720.0, "rotationLengthDays": 1.0},
	}
	for i, w := range want {
		for k, v := range w {
			if !reflect.DeepEqual(got[i][k], v) {
				t.Errorf("rotations[%d].%s = %v, want %v", i, k, got[i][k], v)
			}
		}
		if got[i]["anchorDate"] != "2026-01-05T08:00:00.000Z" || got[i]["handoffTime"] != "09:00" {
			t.Errorf("rotations[%d] anchor %v, handoff %v", i, got[i]["anchorDate"], got[i]["handoffTime"])
		}
		if !acctest.IsUUID(got[i]["id"].(string)) {
			t.Errorf("rotations[%d].id = %v", i, got[i]["id"])
		}
	}
	if !reflect.DeepEqual(got[0]["participants"], []any{
		map[string]any{"type": "user", "id": owner, "name": "Olivia Owner"},
		map[string]any{"type": "team", "id": team, "name": "Platform"},
	}) {
		t.Errorf("participants = %v", got[0]["participants"])
	}
	if !reflect.DeepEqual(got[0]["activeWindows"], []any{
		map[string]any{"days": []any{"MO", "FR"}, "from": "09:00", "to": "18:00"},
	}) {
		t.Errorf("activeWindows = %v", got[0]["activeWindows"])
	}
	// A pending invitation is named by its address and pages nobody.
	if p := got[1]["participants"].([]any)[0].(map[string]any); p["name"] != acctest.FakeInvitedEmail {
		t.Errorf("invite = %v", p)
	}
}

func TestCreateRejects(t *testing.T) {
	f := newFake(t)
	withTeam(f)
	daily := `"rotationType":"daily"`
	cases := []struct {
		name, body, want string
	}{
		{"rotation field at the top level", `{"name":"P","rotationType":"daily","rotations":[` + rotationBody("A", daily, user(owner)) + `]}`, "rotationType moved into rotations[]"},
		{"no rotation", `{"name":"P"}`, "rotations should not be empty"},
		{"empty rotations", `{"name":"P","rotations":[]}`, "rotations must contain between 1 and 10 elements"},
		{"unknown rotation key", body(`{"name":"A","rotationType":"daily","anchorDate":"2026-01-05T09:00:00Z","participants":[],"handoffTime":"09:00"}`), "rotations.0.property handoffTime should not exist"},
		{"unknown participant key", body(rotationBody("A", daily, `{"type":"user","id":"`+owner+`","name":"x"}`)), "rotations.0.participants.0.property name should not exist"},
		{"duplicate names", body(rotationBody("Days", daily, user(owner)), rotationBody("days", daily, user(owner))), "rotations.1.name is already used by another rotation of this schedule"},
		{"weekly without days", body(rotationBody("A", `"rotationType":"weekly"`, user(owner))), "rotations.0.byDays is required"},
		{"custom without shift", body(rotationBody("A", `"rotationType":"custom"`, user(owner))), "rotations.0.shiftMinutes is required"},
		{"member id of an account", body(rotationBody("A", daily, user("00000000-0000-4000-a000-000000000001"))), "rotations.0.participants.0 is the member id of a member with an account: name them by their userId " + owner},
		{"unknown team", body(rotationBody("A", daily, `{"type":"team","id":"11111111-1111-4111-8111-111111111111"}`)), "rotations.0.participants.0 is not a member or a team"},
		{"far anchor", body(`{"name":"A","rotationType":"daily","anchorDate":"2028-01-05T09:00:00Z","participants":[]}`), "rotations.0.anchorDate must be within a year from now"},
		{"bad window", body(`{"name":"A","rotationType":"daily","anchorDate":"2026-01-05T09:00:00Z","participants":[],"activeWindows":[{"days":["MO"],"from":"9:00","to":"18:00"}]}`), "rotations.0.activeWindows.0.from must be HH:MM"},
		{"bad timezone", `{"name":"P","timezone":"Mars/Olympus","rotations":[` + rotationBody("A", daily, user(owner)) + `]}`, "timezone must be a valid IANA time zone"},
		{"timezone not a zone", `{"name":"P","timezone":"Factory","rotations":[` + rotationBody("A", daily, user(owner)) + `]}`, "timezone must be a valid IANA time zone"},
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

// A write of rotations replaces them all; a rotation without an id keeps the
// id of the stored one with the same name, case ignored; an id sent wins.
func TestPatchReplacesRotationsKeepingIDsByName(t *testing.T) {
	f := newFake(t)
	daily := `"rotationType":"daily"`
	created := call(t, f, http.MethodPost, "/v1/on-call/schedules", body(rotationBody("Days", daily, user(owner)), rotationBody("Nights", daily, user(owner))))
	id := created.body["id"].(string)
	before := rotations(t, created)
	path := "/v1/on-call/schedules/" + id

	res := call(t, f, http.MethodPatch, path, `{"rotations":[`+rotationBody("NIGHTS", daily, user(responderID))+`,`+rotationBody("Weekends", daily)+`]}`)
	if res.status != http.StatusOK {
		t.Fatalf("patch: %d %v", res.status, res.body)
	}
	after := rotations(t, res)
	if len(after) != 2 || after[0]["id"] != before[1]["id"] || after[0]["name"] != "NIGHTS" {
		t.Errorf("kept by name: %v", after)
	}
	if after[1]["id"] == before[0]["id"] || after[1]["id"] == before[1]["id"] {
		t.Errorf("a new rotation got a stored id: %v", after[1])
	}

	renamed := `{"id":"` + before[1]["id"].(string) + `","name":"Evenings","rotationType":"daily","anchorDate":"2026-01-05T09:00:00Z","participants":[]}`
	res = call(t, f, http.MethodPatch, path, `{"rotations":[`+renamed+`]}`)
	if got := rotations(t, res); got[0]["id"] != before[1]["id"] || got[0]["name"] != "Evenings" {
		t.Errorf("explicit id: %v", got)
	}

	// A patch without rotations leaves them alone.
	res = call(t, f, http.MethodPatch, path, `{"name":"Renamed"}`)
	if got := rotations(t, res); len(got) != 1 || got[0]["name"] != "Evenings" || res.body["name"] != "Renamed" {
		t.Errorf("name-only patch: %v", res.body)
	}
}

// A moved anchor is bounded to a year ahead; the stored one sent back with
// every PATCH (the provider sends the whole state) is accepted.
func TestPatchBoundsOnlyAMovedAnchor(t *testing.T) {
	f := newFake(t)
	created := call(t, f, http.MethodPost, "/v1/on-call/schedules", body(rotationBody("Days", `"rotationType":"daily"`, user(owner))))
	id := created.body["id"].(string)
	path := "/v1/on-call/schedules/" + id
	f.Do(func() {
		s := getStore(f).schedules[id]
		s.Rotations[0].Anchor = time.Date(2028, 1, 5, 9, 0, 0, 0, time.UTC)
		getStore(f).schedules[id] = s
	})
	far := func(anchor string) string {
		return `{"rotations":[{"name":"Days","rotationType":"daily","anchorDate":"` + anchor + `","participants":[]}]}`
	}

	if res := call(t, f, http.MethodPatch, path, far("2028-01-05T09:00:00Z")); res.status != http.StatusOK {
		t.Fatalf("stored anchor sent back: status %d %v", res.status, res.body)
	}
	if res := call(t, f, http.MethodPatch, path, far("2028-01-06T09:00:00Z")); res.status != http.StatusBadRequest {
		t.Fatalf("moved far anchor: status %d", res.status)
	}
}

func TestNotFoundBadIDAndConflict(t *testing.T) {
	f := newFake(t)
	if res := call(t, f, http.MethodGet, "/v1/on-call/schedules/not-a-uuid", ""); res.status != http.StatusBadRequest {
		t.Fatalf("non-uuid: %d", res.status)
	}
	missing := "/v1/on-call/schedules/11111111-1111-4111-8111-111111111111"
	for _, m := range []string{http.MethodGet, http.MethodPatch, http.MethodDelete} {
		if res := call(t, f, m, missing, `{}`); res.status != http.StatusNotFound {
			t.Fatalf("%s missing: %d", m, res.status)
		}
	}

	created := call(t, f, http.MethodPost, "/v1/on-call/schedules", body(rotationBody("Days", `"rotationType":"daily"`, user(owner))))
	id := created.body["id"].(string)
	f.RegisterReferrer(func(kind, ref string) []string {
		if kind == "on_call_schedule" && ref == id {
			return []string{"Payments P1"}
		}
		return nil
	})
	res := call(t, f, http.MethodDelete, "/v1/on-call/schedules/"+id, "")
	if res.status != http.StatusConflict || !strings.Contains(res.body["message"].(string), "Payments P1") {
		t.Fatalf("referenced delete: %d %v", res.status, res.body)
	}
}

func TestRotationMath(t *testing.T) {
	two := []participant{{Type: "user", ID: "a", Name: "A"}, {Type: "user", ID: "b", Name: "B"}}
	anchor := mustTime(t, "2026-01-05T08:00:00Z") // a Monday
	shift := int64(1440)
	daily := rotation{RotationType: "daily", ShiftMinutes: &shift, Anchor: anchor, Participants: two}

	if count := handoffs(daily, mustTime(t, "2026-01-04T00:00:00Z")); count != 0 {
		t.Errorf("before anchor: %d", count)
	}
	if count := handoffs(daily, mustTime(t, "2026-01-06T09:00:00Z")); count != 2 {
		t.Errorf("second shift: %d", count)
	}
	weekly := rotation{RotationType: "weekly", ByDays: []string{"MO", "TH"}, Anchor: anchor, Participants: two}
	if count := handoffs(weekly, mustTime(t, "2026-01-08T09:00:00Z")); count != 2 {
		t.Errorf("weekly: %d", count)
	}
}

// respondersNow lists the user holding each rotation, each once, flagged
// pageable when the user has an account; a team holds it for nobody here.
func TestHolders(t *testing.T) {
	f := newFake(t)
	anchor := mustTime(t, "2026-01-05T08:00:00Z")
	shift := int64(1440)
	owner := participant{Type: "user", ID: acctest.FakeOwnerUserID, Name: "Olivia Owner"}
	invited := participant{Type: "user", ID: invite, Name: acctest.FakeInvitedEmail}
	sre := participant{Type: "team", ID: team, Name: "Platform"}
	s := schedule{Timezone: "Europe/Paris", Rotations: []rotation{
		{RotationType: "daily", ShiftMinutes: &shift, Anchor: anchor, Participants: []participant{owner}},
		{RotationType: "daily", ShiftMinutes: &shift, Anchor: anchor, Participants: []participant{owner, invited}},
		{RotationType: "daily", ShiftMinutes: &shift, Anchor: anchor, Participants: []participant{sre}},
	}}
	// Jan 6: the second shift, the invite's on the second rotation.
	got := holders(f, s, mustTime(t, "2026-01-06T11:00:00Z"))
	want := []responder{
		{UserID: acctest.FakeOwnerUserID, Name: "Olivia Owner", Pageable: true},
		{UserID: invite, Name: acctest.FakeInvitedEmail, Pageable: false},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("holders = %v", got)
	}
}

// Weekdays are UTC weekdays: Monday 00:30 in Paris is Sunday 23:30 UTC, so a
// Paris schedule listing SU hands off at the anchor and then every Sunday UTC.
func TestRotationMathWeekdaysAreUTC(t *testing.T) {
	anchor := mustTime(t, "2026-01-04T23:30:00Z") // Monday 00:30 Europe/Paris
	weekly := rotation{RotationType: "weekly", ByDays: []string{"SU"}, Anchor: anchor}

	if count := handoffs(weekly, mustTime(t, "2026-01-05T12:00:00Z")); count != 1 {
		t.Errorf("first week: %d", count)
	}
	if count := handoffs(weekly, mustTime(t, "2026-01-12T00:00:00Z")); count != 2 {
		t.Errorf("second week: %d", count)
	}
	// MO in a Paris schedule anchored on Monday 00:30 local is the next UTC
	// Monday (Tuesday 00:30 in Paris), not the anchor itself.
	weekly.ByDays = []string{"MO"}
	if count := handoffs(weekly, mustTime(t, "2026-01-05T12:00:00Z")); count != 0 {
		t.Errorf("MO: %d", count)
	}
	if count := handoffs(weekly, mustTime(t, "2026-01-05T23:30:00Z")); count != 1 {
		t.Errorf("MO, at its first hand-off: %d", count)
	}
}

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return at
}
