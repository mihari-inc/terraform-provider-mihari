package oncall

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const calendarAddress = "https://calendar.google.com/calendar/ical/team/private-abc/basic.ics"

// calendarObject is a rotation's `calendar` in the resource.
func calendarObject(t *testing.T, url types.String, version types.Int64, mode string, provider types.String) types.Object {
	t.Helper()
	obj, diags := types.ObjectValueFrom(context.Background(), calendarObjectType.AttrTypes, calendarModel{
		URLWO: url, URLWOVersion: version, MatchMode: types.StringValue(mode), Provider: provider,
	})
	if diags.HasError() {
		t.Fatal(diags)
	}
	return obj
}

// calendarRotation is a planned calendar rotation: no cadence, no people.
func calendarRotation(t *testing.T, name string, calendar types.Object) rotationModel {
	t.Helper()
	return rotationModel{
		ID:            types.StringUnknown(),
		Name:          types.StringValue(name),
		Source:        types.StringValue(SourceCalendar),
		Start:         types.StringNull(),
		RotationType:  types.StringNull(),
		Weekdays:      types.SetNull(types.StringType),
		ShiftMinutes:  types.Int64Null(),
		Participants:  types.ListNull(participantObjectType),
		ActiveWindows: types.ListNull(windowObjectType),
		HandoffTime:   types.StringNull(),
		Calendar:      calendar,
	}
}

// requestBody is the JSON of the rotations a write sends.
func requestBody(t *testing.T, plan, config scheduleModel, prior []rotationModel) (string, diag.Diagnostics) {
	t.Helper()
	var diags diag.Diagnostics
	body := buildScheduleRequest(context.Background(), plan, config, prior, &diags)
	raw, err := json.Marshal(body.Rotations)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw), diags
}

func TestCalendarURLDue(t *testing.T) {
	cadence := plannedRotation(t, "Primary", RotationDaily)
	calendar := calendarRotation(t, "Primary", types.ObjectNull(calendarObjectType.AttrTypes))
	v1, v2, none := types.Int64Value(1), types.Int64Value(2), types.Int64Null()
	cases := []struct {
		name           string
		before         rotationModel
		prior, planned types.Int64
		want           bool
	}{
		{"a new rotation needs its address", rotationModel{}, none, v1, true},
		{"a new rotation without a version still needs one", rotationModel{}, none, none, true},
		{"a cadence rotation turned calendar needs one", cadence, none, v1, true},
		{"same version: the stored address is kept", calendar, v1, v1, false},
		{"new version: sent", calendar, v1, v2, true},
		{"first version after an import: sent", calendar, none, v1, true},
		{"no version: not managed, kept", calendar, v1, none, false},
		{"version not known yet: sent", calendar, v1, types.Int64Unknown(), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := calendarURLDue(tc.before, tc.prior, tc.planned); got != tc.want {
				t.Errorf("calendarURLDue = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestBuildScheduleRequestCalendarRotation(t *testing.T) {
	address := types.StringValue(calendarAddress)
	google := types.StringValue("google_calendar")
	// The plan never holds a write-only value; the configuration does.
	plan := plannedSchedule(t, calendarRotation(t, "Primary",
		calendarObject(t, types.StringNull(), types.Int64Value(1), MatchName, google)))
	config := plannedSchedule(t, calendarRotation(t, "Primary",
		calendarObject(t, address, types.Int64Value(1), MatchName, google)))

	withAddress := `[{"name":"Primary","source":"calendar","participants":[],"activeWindows":[],` +
		`"calendar":{"url":"` + calendarAddress + `","matchMode":"name_in_title","provider":"google_calendar"}}]`
	withoutAddress := `[{"name":"Primary","source":"calendar","participants":[],"activeWindows":[],` +
		`"calendar":{"matchMode":"name_in_title"}}]`

	t.Run("create sends the address, and no cadence", func(t *testing.T) {
		got, diags := requestBody(t, plan, config, nil)
		if diags.HasError() || got != withAddress {
			t.Errorf("body\n got %s (%v)\nwant %s", got, diags, withAddress)
		}
	})
	t.Run("an update at the same version keeps the stored address", func(t *testing.T) {
		stored := calendarRotation(t, "primary", calendarObject(t, types.StringNull(), types.Int64Value(1), MatchEmail, google))
		got, diags := requestBody(t, plan, config, []rotationModel{stored})
		if diags.HasError() || got != withoutAddress {
			t.Errorf("body\n got %s (%v)\nwant %s", got, diags, withoutAddress)
		}
	})
	t.Run("a cadence rotation turned calendar sends it", func(t *testing.T) {
		got, diags := requestBody(t, plan, config, []rotationModel{plannedRotation(t, "Primary", RotationDaily)})
		if diags.HasError() || got != withAddress {
			t.Errorf("body\n got %s (%v)\nwant %s", got, diags, withAddress)
		}
	})
	t.Run("a new calendar rotation without an address is refused before the API", func(t *testing.T) {
		bare := plannedSchedule(t, calendarRotation(t, "Primary",
			calendarObject(t, types.StringNull(), types.Int64Null(), MatchEmail, types.StringNull())))
		_, diags := requestBody(t, bare, bare, nil)
		if !diags.HasError() || !strings.Contains(diags.Errors()[0].Detail(), "has no calendar address yet") {
			t.Errorf("diags = %v", diags)
		}
	})
}

func TestScheduleStateCalendarRotation(t *testing.T) {
	synced := "2026-12-12T09:00:00.000Z"
	daily := DailyShiftMinutes
	s := &Schedule{
		ID: "id", Name: "Payments", Color: "aqua", Timezone: "Europe/Paris",
		Rotations: []Rotation{{
			ID: "r1", Name: "Primary", Source: SourceCalendar,
			// The daily cadence the API reports for a calendar rotation is not read.
			RotationType: RotationDaily, ByDays: []string{}, ShiftMinutes: &daily,
			AnchorDate: "2026-12-01T00:00:00.000Z", HandoffTime: "01:00",
			Participants: []Participant{}, ActiveWindows: []ActiveWindow{},
			Calendar: &CalendarFeed{URLHost: "calendar.google.com", MatchMode: MatchName, LastSyncedAt: &synced},
		}},
	}
	prior := plannedSchedule(t, calendarRotation(t, "Primary",
		calendarObject(t, types.StringNull(), types.Int64Value(3), MatchEmail, types.StringValue("google_calendar"))))

	var diags diag.Diagnostics
	got := scheduleState(context.Background(), s, prior, &diags)
	rotations, d := rotationsOf(context.Background(), got.Rotations)
	diags.Append(d...)
	if diags.HasError() || len(rotations) != 1 {
		t.Fatalf("rotations = %s %v", got.Rotations, diags)
	}
	r := rotations[0]
	if r.Source.ValueString() != SourceCalendar || !r.Start.IsNull() || !r.RotationType.IsNull() ||
		!r.ShiftMinutes.IsNull() || !r.Participants.IsNull() || !r.ActiveWindows.IsNull() || !r.HandoffTime.IsNull() {
		t.Errorf("a calendar rotation holds no cadence: %+v", r)
	}
	c := calendarOf(context.Background(), r, &diags)
	if !c.URLWO.IsNull() || c.URLWOVersion.ValueInt64() != 3 || c.MatchMode.ValueString() != MatchName ||
		c.Provider.ValueString() != "google_calendar" {
		t.Errorf("calendar = %+v: the version and provider are the prior's, the match mode the API's", c)
	}

	// The data source reads the feed's host and last sync instead.
	list := rotationsState(context.Background(), s.Rotations, nil, s.Timezone, dataRotations, &diags)
	if diags.HasError() {
		t.Fatal(diags)
	}
	feed := list.Elements()[0].(types.Object).Attributes()["calendar"].(types.Object).Attributes()
	if feed["url_host"].(types.String).ValueString() != "calendar.google.com" ||
		feed["last_synced_at"].(types.String).ValueString() != synced || !feed["last_error"].IsNull() {
		t.Errorf("data source calendar = %v", feed)
	}
}

// The address is a secret: a refusal names the rule, never the value.
func TestCalendarAddressValidator(t *testing.T) {
	const secret = "private-SECRET"
	cases := []struct {
		value string
		valid bool
	}{
		{calendarAddress, true},
		{"webcal://calendar.google.com/calendar/ical/team/" + secret + "/basic.ics", true},
		{"WEBCALS://calendar.example.com/" + secret + ".ics", true},
		// file("calendar-url.txt") keeps its newline; the API trims it.
		{"https://calendar.example.com/" + secret + ".ics\n", true},
		{" https://calendar.example.com/" + secret + ".ics ", true},
		{"http://calendar.example.com/" + secret + ".ics", false},
		{"calendar.example.com/" + secret + ".ics", false},
		{"https://calendar.example.com/" + secret + " copy.ics", false},
		{"https://user:" + secret + "@calendar.example.com/a.ics", false},
		{"https:///" + secret + ".ics", false},
		{"https://calendar.example.com/" + secret + strings.Repeat("x", MaxCalendarURLLength), false},
	}
	for _, tc := range cases {
		resp := &validator.StringResponse{}
		calendarAddressValidator{}.ValidateString(context.Background(), validator.StringRequest{
			Path: path.Root("url_wo"), ConfigValue: types.StringValue(tc.value),
		}, resp)
		if resp.Diagnostics.HasError() == tc.valid {
			t.Errorf("%q: valid=%v, diags %v", tc.value, tc.valid, resp.Diagnostics)
		}
		for _, d := range resp.Diagnostics {
			if strings.Contains(d.Summary()+d.Detail(), secret) {
				t.Errorf("%q: the diagnostic shows the address: %s", tc.value, d.Detail())
			}
		}
	}
}

// The plan-time check refuses only a rotation that surely has no address.
func TestRefuseMissingCalendarAddresses(t *testing.T) {
	versioned := func(url types.String) types.Object {
		return calendarObject(t, url, types.Int64Value(1), MatchEmail, types.StringNull())
	}
	stored := calendarRotation(t, "Primary", versioned(types.StringNull()))
	unknownSource := calendarRotation(t, "Primary", versioned(types.StringNull()))
	unknownSource.Source = types.StringUnknown()
	cases := []struct {
		name    string
		planned rotationModel
		config  rotationModel
		stored  []rotationModel
		refused bool
	}{
		{"a new rotation without an address", calendarRotation(t, "Primary", versioned(types.StringNull())),
			calendarRotation(t, "Primary", versioned(types.StringNull())), nil, true},
		{"a new rotation with its address", calendarRotation(t, "Primary", versioned(types.StringNull())),
			calendarRotation(t, "Primary", versioned(types.StringValue(calendarAddress))), nil, false},
		{"an address not known yet", calendarRotation(t, "Primary", versioned(types.StringNull())),
			calendarRotation(t, "Primary", versioned(types.StringUnknown())), nil, false},
		{"a calendar not known yet", calendarRotation(t, "Primary", types.ObjectUnknown(calendarObjectType.AttrTypes)),
			calendarRotation(t, "Primary", types.ObjectUnknown(calendarObjectType.AttrTypes)), nil, false},
		{"a source not known yet", unknownSource, unknownSource, nil, false},
		{"a stored calendar rotation keeps its address", calendarRotation(t, "Primary", versioned(types.StringNull())),
			calendarRotation(t, "Primary", versioned(types.StringNull())), []rotationModel{stored}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var diags diag.Diagnostics
			refuseMissingCalendarAddresses(context.Background(), plannedSchedule(t, tc.planned), plannedSchedule(t, tc.config), tc.stored, &diags)
			if diags.HasError() != tc.refused {
				t.Errorf("refused=%v, diags %v", tc.refused, diags)
			}
		})
	}
}
