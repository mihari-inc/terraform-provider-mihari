package oncall

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/mihari-inc/terraform-provider-mihari/internal/framework"
)

func participants(t *testing.T, ps ...participantModel) types.List {
	t.Helper()
	list, diags := types.ListValueFrom(context.Background(), participantObjectType, ps)
	if diags.HasError() {
		t.Fatal(diags)
	}
	return list
}

func user(id string) participantModel {
	return participantModel{Type: types.StringValue(ParticipantUser), ID: types.StringValue(id), Name: types.StringUnknown()}
}

func plannedRotation(t *testing.T, name, rotation string) rotationModel {
	return rotationModel{
		ID:            types.StringUnknown(),
		Name:          types.StringValue(name),
		Source:        types.StringValue(SourceCadence),
		Start:         types.StringValue("2026-01-05T09:00:00+01:00"),
		RotationType:  types.StringValue(rotation),
		Weekdays:      types.SetNull(types.StringType),
		ShiftMinutes:  types.Int64Unknown(),
		Participants:  participants(t, user("u1"), user("u2"), user("u1")),
		ActiveWindows: types.ListNull(windowObjectType),
		HandoffTime:   types.StringUnknown(),
		Calendar:      types.ObjectNull(calendarObjectType.AttrTypes),
	}
}

func plannedSchedule(t *testing.T, rotations ...rotationModel) scheduleModel {
	t.Helper()
	list, diags := types.ListValueFrom(context.Background(), resourceRotations.objectType, rotations)
	if diags.HasError() {
		t.Fatal(diags)
	}
	return scheduleModel{
		Name:      types.StringValue("Payments"),
		Color:     types.StringValue("aqua"),
		Timezone:  types.StringValue("Europe/Paris"),
		Rotations: list,
	}
}

func TestBuildScheduleRequestIsExplicitPerCadence(t *testing.T) {
	weekly := plannedRotation(t, "Weekly", RotationWeekly)
	weekly.Weekdays = framework.StringSet([]string{"TH", "MO"})
	weekly.ShiftMinutes = types.Int64Null()
	window, diags := types.ObjectValueFrom(context.Background(), windowObjectType.AttrTypes, windowModel{
		Days: framework.StringSet([]string{"FR", "MO"}), From: types.StringValue("09:00"), To: types.StringValue("18:00"),
	})
	if diags.HasError() {
		t.Fatal(diags)
	}
	weekly.ActiveWindows = types.ListValueMust(windowObjectType, []attr.Value{window})

	daily := plannedRotation(t, "Daily", RotationDaily)
	daily.ShiftMinutes = types.Int64Value(DailyShiftMinutes)
	daily.Participants = participants(t, participantModel{
		Type: types.StringValue(ParticipantTeam), ID: types.StringValue("t1"), Name: types.StringUnknown(),
	})

	custom := plannedRotation(t, "Custom", RotationCustom)
	custom.ShiftMinutes = types.Int64Value(720)

	planned := plannedSchedule(t, weekly, daily, custom)
	body := buildScheduleRequest(context.Background(), planned, planned, nil, &diags)
	if diags.HasError() {
		t.Fatal(diags)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	anchor := `"anchorDate":"2026-01-05T08:00:00.000Z"`
	people := `"participants":[{"type":"user","id":"u1"},{"type":"user","id":"u2"},{"type":"user","id":"u1"}]`
	want := `{"name":"Payments","color":"aqua","timezone":"Europe/Paris","rotations":[` +
		`{"name":"Weekly","source":"cadence","rotationType":"weekly",` + anchor + `,"byDays":["MO","TH"],"shiftMinutes":null,` + people +
		`,"activeWindows":[{"days":["MO","FR"],"from":"09:00","to":"18:00"}]},` +
		`{"name":"Daily","source":"cadence","rotationType":"daily",` + anchor + `,"byDays":[],"shiftMinutes":1440,` +
		`"participants":[{"type":"team","id":"t1"}],"activeWindows":[]},` +
		`{"name":"Custom","source":"cadence","rotationType":"custom",` + anchor + `,"byDays":[],"shiftMinutes":720,` + people +
		`,"activeWindows":[]}]}`
	if string(raw) != want {
		t.Errorf("body\n got %s\nwant %s", raw, want)
	}
}

func TestStartFromAPI(t *testing.T) {
	const api = "2026-01-05T08:00:00.000Z"
	cases := []struct {
		name  string
		prior types.String
		tz    string
		want  string
	}{
		{"same instant keeps the offset spelling", types.StringValue("2026-01-05T09:00:00+01:00"), "UTC", "2026-01-05T09:00:00+01:00"},
		{"same instant keeps the Z spelling", types.StringValue("2026-01-05T08:00:00Z"), "Europe/Paris", "2026-01-05T08:00:00Z"},
		{"import renders in the schedule zone", types.StringNull(), "Europe/Paris", "2026-01-05T09:00:00+01:00"},
		{"import in UTC", types.StringNull(), "UTC", "2026-01-05T08:00:00Z"},
		{"drift renders the new instant", types.StringValue("2026-02-01T09:00:00+01:00"), "America/New_York", "2026-01-05T03:00:00-05:00"},
		{"unknown zone falls back to UTC", types.StringNull(), "Not/AZone", "2026-01-05T08:00:00Z"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := startFromAPI(tc.prior, api, tc.tz)
			if err != nil || got.ValueString() != tc.want {
				t.Errorf("got %q (%v), want %q", got.ValueString(), err, tc.want)
			}
		})
	}
	if _, err := startFromAPI(types.StringNull(), "yesterday", "UTC"); err == nil {
		t.Error("an unparsable API instant must be an error")
	}
}

func TestScheduleStateKeepsSemanticSpellings(t *testing.T) {
	ms := int64(720)
	s := &Schedule{
		ID: "id", Name: "Payments", Color: "aqua", Timezone: "Europe/Paris",
		Rotations: []Rotation{
			{ID: "r-new", Name: "Nights", RotationType: RotationDaily, ByDays: []string{}, ShiftMinutes: &ms,
				AnchorDate: "2026-01-05T08:00:00.000Z", HandoffTime: "09:00", Participants: []Participant{}},
			{ID: "r1", Name: "Days", RotationType: RotationCustom, ByDays: []string{}, ShiftMinutes: &ms,
				AnchorDate: "2026-01-05T08:00:00.000Z", HandoffTime: "09:00",
				Participants:  []Participant{{Type: ParticipantUser, ID: "aaaa-bb", Name: "Ana"}, {Type: ParticipantUser, ID: "cccc", Name: "Bob"}},
				ActiveWindows: []ActiveWindow{{Days: []string{"MO"}, From: "09:00", To: "18:00"}}},
		},
		ICSURL: "https://x/on-call/ical/t", CreatedAt: "2026-10-02T09:00:00.000Z",
	}
	// The prior rotation is matched by name, not by position.
	days := plannedRotation(t, "days", RotationCustom)
	days.Start = types.StringValue("2026-01-05T08:00:00Z")
	days.Participants = participants(t, user("AAAA-BB"), user("dddd"))
	prior := plannedSchedule(t, days)
	prior.Timezone = types.StringValue("europe/paris")

	var diags diag.Diagnostics
	got := scheduleState(context.Background(), s, prior, &diags)
	if diags.HasError() {
		t.Fatal(diags)
	}
	if got.Timezone.ValueString() != "europe/paris" {
		t.Errorf("timezone = %s", got.Timezone)
	}
	rotations, d := rotationsOf(context.Background(), got.Rotations)
	if d.HasError() || len(rotations) != 2 {
		t.Fatalf("rotations = %s %v", got.Rotations, d)
	}
	// A rotation without a prior one renders its start in the schedule's zone.
	if rotations[0].Start.ValueString() != "2026-01-05T09:00:00+01:00" || !rotations[0].ActiveWindows.IsNull() {
		t.Errorf("new rotation = %+v", rotations[0])
	}
	r := rotations[1]
	if r.ID.ValueString() != "r1" || r.Start.ValueString() != "2026-01-05T08:00:00Z" {
		t.Errorf("rotation = %+v", r)
	}
	ps, d := objectsAs[participantModel](context.Background(), r.Participants, path.Empty())
	if d.HasError() || len(ps) != 2 {
		t.Fatalf("participants = %s", r.Participants)
	}
	if ps[0].ID.ValueString() != "AAAA-BB" || ps[1].ID.ValueString() != "cccc" || ps[1].Name.ValueString() != "Bob" {
		t.Errorf("participants = %+v", ps)
	}
	if !r.Weekdays.IsNull() || r.ShiftMinutes.ValueInt64() != 720 || len(r.ActiveWindows.Elements()) != 1 {
		t.Errorf("cadence = %s %s %s", r.Weekdays, r.ShiftMinutes, r.ActiveWindows)
	}
}

func TestStartValidator(t *testing.T) {
	start := map[string]bool{
		"2026-01-05T09:00:00+01:00":     true,
		"2026-01-05T08:00:00Z":          true,
		"2026-01-05T08:00:00.123Z":      true,
		"2026-01-05T08:00:00.1234Z":     false,
		"2026-01-05 09:00":              false,
		"2026-01-05T09:00:00":           false,
		"2026-01-05":                    false,
		" 2026-01-05T08:00:00Z":         false,
		"2026-13-05T08:00:00Z":          false,
		"2026-01-05T09:00:00.000+01:00": true,
	}
	for v, ok := range start {
		resp := &validator.StringResponse{}
		startValidator{}.ValidateString(context.Background(), validator.StringRequest{Path: path.Root("start"), ConfigValue: types.StringValue(v)}, resp)
		if resp.Diagnostics.HasError() == ok {
			t.Errorf("start %q: valid=%v, diags %v", v, ok, resp.Diagnostics)
		}
	}
}

func TestNamePattern(t *testing.T) {
	cases := map[string]bool{
		"Payments":         true,
		"P":                true,
		"Payments primary": true,
		"line one\nline 2": true,
		" padded":          false,
		"padded ":          false,
		"trailing\n":       false,
		"\tTab":            false,
		"":                 false,
	}
	for v, ok := range cases {
		if namePattern.MatchString(v) != ok {
			t.Errorf("name %q: want valid=%v", v, ok)
		}
	}
}
