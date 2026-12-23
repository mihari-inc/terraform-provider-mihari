package oncall

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mihari-inc/terraform-provider-mihari/internal/client"
)

const scheduleJSON = `{
  "id":"5f0c1a8e-3a52-4b8f-9a55-0f1d7e1f2a01","name":"Payments P1","color":"violet","timezone":"Europe/Paris",
  "rotations":[{"id":"6a1d2b9f-4b63-4c9a-8b66-1a2e8f2a3b12","name":"Weekdays",
    "rotationType":"weekly","byDays":["MO","TH"],"shiftMinutes":null,"rotationLengthDays":7,
    "anchorDate":"2026-01-05T08:00:00.000Z","handoffTime":"09:00",
    "participants":[{"type":"user","id":"00000000-0000-4000-9000-000000000001","name":"Ana"},
      {"type":"team","id":"7c3d4e5f-6a7b-4c8d-8e9f-1a2b3c4d5e6f","name":"Platform"}],
    "activeWindows":[{"days":["MO","FR"],"from":"09:00","to":"18:00"}]}],
  "icsUrl":"https://platform.mihari.io/on-call/ical/token",
  "onCallNow":[],
  "respondersNow":[{"userId":"00000000-0000-4000-9000-000000000001","name":"Ana","pageable":true}],
  "nextChangeAt":"2026-10-05T08:00:00.000Z","createdAt":"2026-10-02T09:00:00.000Z","updatedAt":"2026-10-02T09:00:00.000Z"}`

type recorded struct {
	method, path, query string
	body                map[string]any
	rawBody             string
}

// apiServer answers every call with (status, body) and records the request.
func apiServer(t *testing.T, status int, response string) (*client.Client, *recorded) {
	t.Helper()
	rec := &recorded{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.method, rec.path, rec.query = r.Method, r.URL.Path, r.URL.RawQuery
		raw, _ := io.ReadAll(r.Body)
		rec.rawBody = string(raw)
		rec.body = nil
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &rec.body); err != nil {
				t.Errorf("request body is not JSON: %s", raw)
			}
		}
		if got := r.Header.Get("Authorization"); got != "Bearer tok" {
			t.Errorf("Authorization = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, response)
	}))
	t.Cleanup(srv.Close)
	c, err := client.New(client.Config{BaseURL: srv.URL, Token: "tok", MaxRetries: -1})
	if err != nil {
		t.Fatal(err)
	}
	return c, rec
}

func TestGetScheduleDecodes(t *testing.T) {
	c, rec := apiServer(t, http.StatusOK, scheduleJSON)
	s, err := GetSchedule(context.Background(), c, "5f0c1a8e-3a52-4b8f-9a55-0f1d7e1f2a01")
	if err != nil {
		t.Fatal(err)
	}
	if rec.method != http.MethodGet || rec.path != "/v1/on-call/schedules/5f0c1a8e-3a52-4b8f-9a55-0f1d7e1f2a01" {
		t.Fatalf("called %s %s", rec.method, rec.path)
	}
	if s.Name != "Payments P1" || s.Color != "violet" || s.Timezone != "Europe/Paris" || s.ICSURL == "" {
		t.Errorf("scalars: %+v", s)
	}
	if len(s.Rotations) != 1 {
		t.Fatalf("rotations: %+v", s.Rotations)
	}
	r := s.Rotations[0]
	if r.ID == "" || r.Name != "Weekdays" || r.RotationType != RotationWeekly || len(r.ByDays) != 2 ||
		r.ShiftMinutes != nil || r.RotationLengthDays != 7 {
		t.Errorf("cadence: %+v", r)
	}
	if r.AnchorDate != "2026-01-05T08:00:00.000Z" || r.HandoffTime != "09:00" {
		t.Errorf("derived: %+v", r)
	}
	if len(r.Participants) != 2 || r.Participants[1] != (Participant{Type: ParticipantTeam, ID: "7c3d4e5f-6a7b-4c8d-8e9f-1a2b3c4d5e6f", Name: "Platform"}) {
		t.Errorf("participants: %+v", r.Participants)
	}
	if len(r.ActiveWindows) != 1 || r.ActiveWindows[0].From != "09:00" || len(r.ActiveWindows[0].Days) != 2 {
		t.Errorf("active windows: %+v", r.ActiveWindows)
	}
	if len(s.RespondersNow) != 1 || !s.RespondersNow[0].Pageable || s.NextChangeAt == nil {
		t.Errorf("now: %+v %v", s.RespondersNow, s.NextChangeAt)
	}
}

func TestListSchedulesSendsNameFilter(t *testing.T) {
	c, rec := apiServer(t, http.StatusOK, "["+scheduleJSON+"]")
	list, err := ListSchedules(context.Background(), c, "Payments P1")
	if err != nil {
		t.Fatal(err)
	}
	if rec.path != "/v1/on-call/schedules" || rec.query != "name=Payments+P1" || len(list) != 1 {
		t.Fatalf("called %s?%s → %d items", rec.path, rec.query, len(list))
	}
	if _, err := ListSchedules(context.Background(), c, ""); err != nil || rec.query != "" {
		t.Fatalf("unfiltered list: query %q err %v", rec.query, err)
	}
}

func TestCreateScheduleBody(t *testing.T) {
	c, rec := apiServer(t, http.StatusCreated, scheduleJSON)
	_, err := CreateSchedule(context.Background(), c, ScheduleRequest{
		Name: client.Value("Payments P1"),
		Rotations: client.Value([]RotationInput{{
			Name:          "Weekdays",
			Source:        SourceCadence,
			RotationType:  RotationWeekly,
			AnchorDate:    "2026-01-05T08:00:00.000Z",
			ByDays:        []string{"MO", "TH"},
			ShiftMinutes:  client.Null[int64](),
			Participants:  []ParticipantInput{{Type: ParticipantUser, ID: "u1"}},
			ActiveWindows: []ActiveWindow{},
		}}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec.method != http.MethodPost || rec.path != "/v1/on-call/schedules" {
		t.Fatalf("called %s %s", rec.method, rec.path)
	}
	want := `{"name":"Payments P1","rotations":[{"name":"Weekdays","source":"cadence","rotationType":"weekly",` +
		`"anchorDate":"2026-01-05T08:00:00.000Z","byDays":["MO","TH"],"shiftMinutes":null,` +
		`"participants":[{"type":"user","id":"u1"}],"activeWindows":[]}]}`
	if rec.rawBody != want {
		t.Errorf("body\n got %s\nwant %s", rec.rawBody, want)
	}
}

func TestUpdateAndDeleteSchedule(t *testing.T) {
	c, rec := apiServer(t, http.StatusOK, scheduleJSON)
	if _, err := UpdateSchedule(context.Background(), c, "abc", ScheduleRequest{Name: client.Value("x")}); err != nil {
		t.Fatal(err)
	}
	if rec.method != http.MethodPatch || rec.path != "/v1/on-call/schedules/abc" || rec.rawBody != `{"name":"x"}` {
		t.Fatalf("patch: %s %s %s", rec.method, rec.path, rec.rawBody)
	}

	c, rec = apiServer(t, http.StatusNoContent, "")
	if err := DeleteSchedule(context.Background(), c, "abc"); err != nil || rec.method != http.MethodDelete {
		t.Fatalf("delete: %v %s", err, rec.method)
	}
}

func TestScheduleErrors(t *testing.T) {
	c, _ := apiServer(t, http.StatusNotFound, `{"statusCode":404,"message":"On-call schedule abc not found","error":"Not Found"}`)
	if _, err := GetSchedule(context.Background(), c, "abc"); !client.IsNotFound(err) {
		t.Fatalf("want 404, got %v", err)
	}

	c, _ = apiServer(t, http.StatusConflict,
		`{"statusCode":409,"message":"On-call schedule is used by escalation policies: Payments","error":"Conflict"}`)
	err := DeleteSchedule(context.Background(), c, "abc")
	if !client.IsConflict(err) || !strings.Contains(err.Error(), "used by escalation policies: Payments") {
		t.Fatalf("want 409, got %v", err)
	}

	c, _ = apiServer(t, http.StatusBadRequest,
		`{"statusCode":400,"message":["rotations.0.participants.0 is not a member or a team of this organization"],"error":"Bad Request"}`)
	if _, err := CreateSchedule(context.Background(), c, ScheduleRequest{}); !client.IsBadRequest(err) {
		t.Fatalf("want 400, got %v", err)
	}
}

func TestGetScheduleDecodesCalendarRotation(t *testing.T) {
	c, _ := apiServer(t, http.StatusOK, `{"id":"s1","name":"P","color":"aqua","timezone":"UTC","rotations":[{
  "id":"r1","name":"Primary","rotationType":"daily","byDays":[],"shiftMinutes":1440,"rotationLengthDays":1,
  "anchorDate":"2026-12-01T00:00:00.000Z","handoffTime":"00:00","participants":[],"activeWindows":[],
  "source":"calendar","calendar":{"urlHost":"calendar.google.com","matchMode":"name_in_title",
    "lastAttemptAt":"2026-12-12T09:00:00.000Z","lastSyncedAt":null,"lastError":"The calendar could not be reached.",
    "lastWarning":null,"shiftCount":0,"unmatchedCount":0}}],
  "icsUrl":"x","onCallNow":[],"respondersNow":[],"nextChangeAt":null,"createdAt":"c","updatedAt":"u"}`)
	s, err := GetSchedule(context.Background(), c, "s1")
	if err != nil {
		t.Fatal(err)
	}
	r := s.Rotations[0]
	if r.Source != SourceCalendar || r.Calendar == nil || r.Calendar.URLHost != "calendar.google.com" ||
		r.Calendar.MatchMode != MatchName || r.Calendar.LastSyncedAt != nil || r.Calendar.LastError == nil {
		t.Errorf("calendar rotation: %+v %+v", r, r.Calendar)
	}
}
