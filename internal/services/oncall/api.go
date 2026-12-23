package oncall

import (
	"context"
	"net/url"

	"github.com/mihari-inc/terraform-provider-mihari/internal/client"
)

// Rotation types accepted by the API (`rotationType`).
const (
	RotationDaily  = "daily"
	RotationWeekly = "weekly"
	RotationCustom = "custom"
)

// Rotation sources (`source`, ADR 0054): a cadence rotation hands off between
// its participants; a calendar rotation's people on call are those the
// calendar events of its iCal feed name.
const (
	SourceCadence  = "cadence"
	SourceCalendar = "calendar"
)

// How a calendar event names the person on call (`calendar.matchMode`).
const (
	MatchEmail = "email_in_title_or_attendees"
	MatchName  = "name_in_title"
)

// CalendarGuideIDs are the calendar guides an address may be checked
// against (`calendar.provider`); the API does not store it.
var CalendarGuideIDs = []string{"google_calendar", "outlook_calendar", "ical_calendar"}

// MaxCalendarURLLength is the longest calendar address the API accepts.
const MaxCalendarURLLength = 2048

// DailyShiftMinutes is the shift length the API stores for a daily rotation.
const DailyShiftMinutes int64 = 1440

// Bounds of a custom rotation's shift (minutes).
const (
	MinShiftMinutes int64 = 15
	MaxShiftMinutes int64 = 525600
)

// Participant types (`participants[].type`).
const (
	ParticipantUser = "user"
	ParticipantTeam = "team"
)

// Bounds of a schedule's rotations.
const (
	MaxRotations          = 10
	MaxRotationNameLength = 80
	MaxParticipants       = 50
	MaxActiveWindows      = 14
)

// Colors is the schedule palette (`color`), in display order.
var Colors = []string{"aqua", "violet", "green", "amber", "coral"}

// Participant is one rotation slot of a schedule response.
type Participant struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ActiveWindow is when a rotation is on call, in the schedule's time zone.
type ActiveWindow struct {
	Days []string `json:"days"`
	From string   `json:"from"`
	To   string   `json:"to"`
}

// CalendarFeed is the feed of a calendar rotation and how its last sync went.
// The API never returns its address, a secret: only its host.
type CalendarFeed struct {
	URLHost      string  `json:"urlHost"`
	MatchMode    string  `json:"matchMode"`
	LastSyncedAt *string `json:"lastSyncedAt"`
	LastError    *string `json:"lastError"`
}

// Rotation is one rotation of a schedule response. A calendar rotation
// reports a daily cadence that nothing reads, and no participants.
type Rotation struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	RotationType string   `json:"rotationType"`
	ByDays       []string `json:"byDays"`
	// ShiftMinutes is null for weekly rotations, 1440 for daily ones.
	ShiftMinutes       *int64         `json:"shiftMinutes"`
	RotationLengthDays int64          `json:"rotationLengthDays"`
	AnchorDate         string         `json:"anchorDate"`
	HandoffTime        string         `json:"handoffTime"`
	Participants       []Participant  `json:"participants"`
	ActiveWindows      []ActiveWindow `json:"activeWindows"`
	Source             string         `json:"source"`
	// Calendar is the feed of a calendar rotation; null for any other.
	Calendar *CalendarFeed `json:"calendar"`
}

// Responder is a person the schedule pages at the time of the read.
type Responder struct {
	UserID   string `json:"userId"`
	Name     string `json:"name"`
	Pageable bool   `json:"pageable"`
}

// Schedule is the API view of an on-call schedule (`OnCallScheduleApiView`).
// Its duties (`onCallNow`) are not read: the provider exposes their union.
type Schedule struct {
	ID            string      `json:"id"`
	Name          string      `json:"name"`
	Color         string      `json:"color"`
	Timezone      string      `json:"timezone"`
	Rotations     []Rotation  `json:"rotations"`
	ICSURL        string      `json:"icsUrl"`
	RespondersNow []Responder `json:"respondersNow"`
	NextChangeAt  *string     `json:"nextChangeAt"`
	CreatedAt     string      `json:"createdAt"`
	UpdatedAt     string      `json:"updatedAt"`
}

// ParticipantInput is one rotation slot of a create/update request.
type ParticipantInput struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// CalendarInput is the feed of a calendar rotation in a create/update
// request. Unset fields are omitted: an update keeps the stored address and
// match mode. Provider is only read with URL.
type CalendarInput struct {
	URL       string `json:"url,omitempty"`
	MatchMode string `json:"matchMode,omitempty"`
	Provider  string `json:"provider,omitempty"`
}

// RotationInput is one rotation of a create/update request. It carries no
// id: the API keeps the id of the stored rotation with the same name. A
// cadence rotation sends every cadence field; a calendar rotation sends none
// (they are omitted), and no participant or active window.
type RotationInput struct {
	Name          string             `json:"name"`
	Source        string             `json:"source,omitempty"`
	RotationType  string             `json:"rotationType,omitempty"`
	AnchorDate    string             `json:"anchorDate,omitempty"`
	ByDays        []string           `json:"byDays,omitzero"`
	ShiftMinutes  client.Opt[int64]  `json:"shiftMinutes,omitzero"`
	Participants  []ParticipantInput `json:"participants"`
	ActiveWindows []ActiveWindow     `json:"activeWindows"`
	Calendar      *CalendarInput     `json:"calendar,omitempty"`
}

// ScheduleRequest is the body of POST and PATCH. Unset fields are omitted
// (PATCH: unchanged); Rotations replaces every rotation of the schedule.
type ScheduleRequest struct {
	Name      client.Opt[string]          `json:"name,omitzero"`
	Color     client.Opt[string]          `json:"color,omitzero"`
	Timezone  client.Opt[string]          `json:"timezone,omitzero"`
	Rotations client.Opt[[]RotationInput] `json:"rotations,omitzero"`
}

func schedulesPath(id ...string) string {
	return client.Path(append([]string{"v1", "on-call", "schedules"}, id...)...)
}

// ListSchedules returns the organization's schedules. A non-empty name is
// passed as the `name` filter; callers still compare names exactly.
func ListSchedules(ctx context.Context, c *client.Client, name string) ([]Schedule, error) {
	q := url.Values{}
	if name != "" {
		q.Set("name", name)
	}
	var out []Schedule
	if err := c.Get(ctx, schedulesPath(), q, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetSchedule returns one schedule (404 → client.IsNotFound).
func GetSchedule(ctx context.Context, c *client.Client, id string) (*Schedule, error) {
	var out Schedule
	if err := c.Get(ctx, schedulesPath(id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateSchedule creates a schedule (201).
func CreateSchedule(ctx context.Context, c *client.Client, body ScheduleRequest) (*Schedule, error) {
	var out Schedule
	if err := c.Post(ctx, schedulesPath(), body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateSchedule patches a schedule (200).
func UpdateSchedule(ctx context.Context, c *client.Client, id string, body ScheduleRequest) (*Schedule, error) {
	var out Schedule
	if err := c.Patch(ctx, schedulesPath(id), body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteSchedule deletes a schedule (204). The API answers 409 while an
// escalation policy step still targets it.
func DeleteSchedule(ctx context.Context, c *client.Client, id string) error {
	return c.Delete(ctx, schedulesPath(id))
}
