package oncall

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/mihari-inc/terraform-provider-mihari/internal/client"
	"github.com/mihari-inc/terraform-provider-mihari/internal/framework"
)

// ── Terraform models ───────────────────────────────────────────────────────

// rotationModel is one element of `rotations`, in the resource and the data
// source alike (their `calendar` objects differ). A calendar rotation's
// cadence fields, participants and active windows are null.
type rotationModel struct {
	ID            types.String `tfsdk:"id"`
	Name          types.String `tfsdk:"name"`
	Source        types.String `tfsdk:"source"`
	Start         types.String `tfsdk:"start"`
	RotationType  types.String `tfsdk:"rotation_type"`
	Weekdays      types.Set    `tfsdk:"weekdays"`
	ShiftMinutes  types.Int64  `tfsdk:"shift_minutes"`
	Participants  types.List   `tfsdk:"participants"`
	ActiveWindows types.List   `tfsdk:"active_windows"`
	HandoffTime   types.String `tfsdk:"handoff_time"`
	Calendar      types.Object `tfsdk:"calendar"`
}

type participantModel struct {
	Type types.String `tfsdk:"type"`
	ID   types.String `tfsdk:"id"`
	Name types.String `tfsdk:"name"`
}

type windowModel struct {
	Days types.Set    `tfsdk:"days"`
	From types.String `tfsdk:"from"`
	To   types.String `tfsdk:"to"`
}

var participantObjectType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"type": types.StringType,
	"id":   types.StringType,
	"name": types.StringType,
}}

var windowObjectType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"days": types.SetType{ElemType: types.StringType},
	"from": types.StringType,
	"to":   types.StringType,
}}

// rotationObjectTypeWith is the type of a rotation whose `calendar` is of
// the given type.
func rotationObjectTypeWith(calendar types.ObjectType) types.ObjectType {
	return types.ObjectType{AttrTypes: map[string]attr.Type{
		"id":             types.StringType,
		"name":           types.StringType,
		"source":         types.StringType,
		"start":          types.StringType,
		"rotation_type":  types.StringType,
		"weekdays":       types.SetType{ElemType: types.StringType},
		"shift_minutes":  types.Int64Type,
		"participants":   types.ListType{ElemType: participantObjectType},
		"active_windows": types.ListType{ElemType: windowObjectType},
		"handoff_time":   types.StringType,
		"calendar":       calendar,
	}}
}

// rotationSurface is how the resource or the data source writes a rotation:
// its object type and its `calendar`.
type rotationSurface struct {
	objectType types.ObjectType
	calendar   func(ctx context.Context, api Rotation, prior rotationModel, diags *diag.Diagnostics) types.Object
}

var (
	resourceRotations = rotationSurface{
		objectType: rotationObjectTypeWith(calendarObjectType),
		calendar:   calendarState,
	}
	dataRotations = rotationSurface{
		objectType: rotationObjectTypeWith(calendarFeedObjectType),
		calendar:   calendarFeedState,
	}
)

// isCalendarRotation reports whether a configured, planned or stored rotation
// whose source is source is a calendar rotation (the platform's predicate
// reads the same field); a null or unknown source is not.
func isCalendarRotation(source types.String) bool {
	return source.ValueString() == SourceCalendar
}

// objectsAs decodes the elements of a list of objects into out; a null or
// unknown list decodes to none, an element not known yet is an error.
func objectsAs[T any](ctx context.Context, list types.List, at path.Path) ([]T, diag.Diagnostics) {
	var diags diag.Diagnostics
	if list.IsNull() || list.IsUnknown() {
		return nil, diags
	}
	out := make([]T, 0, len(list.Elements()))
	for i, elem := range list.Elements() {
		var v T
		d := framework.ObjectAs(ctx, elem, &v, at.AtListIndex(i),
			"The value is null or not known yet; it must be known when the on-call schedule is written.")
		diags.Append(d...)
		if !d.HasError() {
			out = append(out, v)
		}
	}
	return out, diags
}

// rotationsOf decodes `rotations`.
func rotationsOf(ctx context.Context, list types.List) ([]rotationModel, diag.Diagnostics) {
	return objectsAs[rotationModel](ctx, list, path.Root("rotations"))
}

// findRotation returns the rotation named `name`, case ignored (rotation
// names are unique in a schedule that way): the API keys a rotation sent
// without an id by its name, and so does the provider.
func findRotation(rotations []rotationModel, name string) (rotationModel, bool) {
	for _, r := range rotations {
		if framework.Known(r.Name) && strings.EqualFold(r.Name.ValueString(), name) {
			return r, true
		}
	}
	return rotationModel{}, false
}

// ── Terraform → API ────────────────────────────────────────────────────────

// buildScheduleRequest turns the planned state into the full desired state
// for POST/PATCH: every rotation is sent, a cadence rotation's cadence fields
// explicit (byDays [] and shiftMinutes null where they do not apply). No
// rotation id is sent: the API keeps the id of the stored rotation with the
// same name. A calendar rotation's address, write-only, is read from config
// (the plan holds null), and sent when prior (the state's rotations, none on
// create) says it must be (sendsCalendarURL).
func buildScheduleRequest(ctx context.Context, plan, config scheduleModel, prior []rotationModel, diags *diag.Diagnostics) ScheduleRequest {
	rotations, d := rotationsOf(ctx, plan.Rotations)
	diags.Append(d...)
	configured, d := rotationsOf(ctx, config.Rotations)
	diags.Append(d...)
	inputs := make([]RotationInput, 0, len(rotations))
	for i, r := range rotations {
		at := path.Root("rotations").AtListIndex(i)
		if !isCalendarRotation(r.Source) {
			inputs = append(inputs, cadenceRotationInput(ctx, r, at, diags))
			continue
		}
		// The configuration and the plan list the same rotations in the same order.
		url := configuredAddress(ctx, configured, i, diags)
		inputs = append(inputs, calendarRotationInput(ctx, r, i, url, prior, diags))
	}
	return ScheduleRequest{
		Name:      client.Value(plan.Name.ValueString()),
		Color:     framework.OptString(plan.Color),
		Timezone:  framework.OptString(plan.Timezone),
		Rotations: client.Value(inputs),
	}
}

func cadenceRotationInput(ctx context.Context, r rotationModel, at path.Path, diags *diag.Diagnostics) RotationInput {
	anchor, err := toWireInstant(r.Start.ValueString())
	if err != nil {
		diags.AddAttributeError(at.AtName("start"), "Invalid start", err.Error())
	}
	in := RotationInput{
		Name:          r.Name.ValueString(),
		Source:        SourceCadence,
		RotationType:  r.RotationType.ValueString(),
		AnchorDate:    anchor,
		ByDays:        []string{},
		ShiftMinutes:  client.Null[int64](),
		Participants:  []ParticipantInput{},
		ActiveWindows: []ActiveWindow{},
	}
	switch in.RotationType {
	case RotationWeekly:
		var days []string
		diags.Append(r.Weekdays.ElementsAs(ctx, &days, false)...)
		in.ByDays = framework.InOrder(days, framework.Weekdays)
	case RotationDaily:
		in.ShiftMinutes = client.Value(DailyShiftMinutes)
	default:
		in.ShiftMinutes = framework.NullableInt64(r.ShiftMinutes)
	}
	participants, d := objectsAs[participantModel](ctx, r.Participants, at.AtName("participants"))
	diags.Append(d...)
	for _, p := range participants {
		in.Participants = append(in.Participants, ParticipantInput{Type: p.Type.ValueString(), ID: p.ID.ValueString()})
	}
	windows, d := objectsAs[windowModel](ctx, r.ActiveWindows, at.AtName("active_windows"))
	diags.Append(d...)
	for _, w := range windows {
		var days []string
		diags.Append(w.Days.ElementsAs(ctx, &days, false)...)
		in.ActiveWindows = append(in.ActiveWindows, ActiveWindow{
			Days: framework.InOrder(days, framework.Weekdays), From: w.From.ValueString(), To: w.To.ValueString(),
		})
	}
	return in
}

// ── API → Terraform ────────────────────────────────────────────────────────

// rotationsState maps the API rotations to `rotations` of surface. prior
// holds the plan (create/update) or the prior state (read/import): the
// spellings of a rotation's start and participant ids are kept when they are
// semantically equal to the API's canonical values, the rotation matched by
// name. A calendar rotation's cadence fields, participants and active
// windows are null: the API reports a daily cadence for it that nothing reads.
func rotationsState(ctx context.Context, api []Rotation, prior []rotationModel, tz string, surface rotationSurface, diags *diag.Diagnostics) types.List {
	elems := make([]attr.Value, 0, len(api))
	for _, r := range api {
		before, _ := findRotation(prior, r.Name)
		values := noCadence()
		if r.Source != SourceCalendar {
			var err error
			if values, err = cadenceState(ctx, r, before, tz, diags); err != nil {
				diags.AddError("Unexpected API response", err.Error())
				return types.ListNull(surface.objectType)
			}
		}
		values["id"] = types.StringValue(r.ID)
		values["name"] = types.StringValue(r.Name)
		values["source"] = types.StringValue(r.Source)
		values["calendar"] = surface.calendar(ctx, r, before, diags)
		obj, d := types.ObjectValue(surface.objectType.AttrTypes, values)
		diags.Append(d...)
		elems = append(elems, obj)
	}
	list, d := types.ListValue(surface.objectType, elems)
	diags.Append(d...)
	return list
}

// cadenceState maps the cadence fields, participants and active windows of
// a cadence rotation.
func cadenceState(ctx context.Context, r Rotation, before rotationModel, tz string, diags *diag.Diagnostics) (map[string]attr.Value, error) {
	start, err := startFromAPI(before.Start, r.AnchorDate, tz)
	if err != nil {
		return nil, err
	}
	return map[string]attr.Value{
		"start":          start,
		"rotation_type":  types.StringValue(r.RotationType),
		"weekdays":       weekdaysValue(r.ByDays),
		"shift_minutes":  framework.Int64Ptr(r.ShiftMinutes),
		"participants":   participantsState(ctx, r.Participants, before.Participants, diags),
		"active_windows": windowsState(r.ActiveWindows, diags),
		"handoff_time":   types.StringValue(r.HandoffTime),
	}, nil
}

// noCadence is what a calendar rotation holds of a cadence: nothing.
func noCadence() map[string]attr.Value {
	return map[string]attr.Value{
		"start":          types.StringNull(),
		"rotation_type":  types.StringNull(),
		"weekdays":       types.SetNull(types.StringType),
		"shift_minutes":  types.Int64Null(),
		"participants":   types.ListNull(participantObjectType),
		"active_windows": types.ListNull(windowObjectType),
		"handoff_time":   types.StringNull(),
	}
}

// participantsState maps a rotation's participants, keeping the prior
// spelling (case) of each id at the same position.
func participantsState(ctx context.Context, api []Participant, prior types.List, diags *diag.Diagnostics) types.List {
	before, _ := objectsAs[participantModel](ctx, prior, path.Empty())
	elems := make([]attr.Value, 0, len(api))
	for i, p := range api {
		id := types.StringValue(p.ID)
		if i < len(before) && before[i].Type.ValueString() == p.Type {
			id = framework.KeepPriorCase(before[i].ID, id)
		}
		obj, d := types.ObjectValue(participantObjectType.AttrTypes, map[string]attr.Value{
			"type": types.StringValue(p.Type),
			"id":   id,
			"name": types.StringValue(p.Name),
		})
		diags.Append(d...)
		elems = append(elems, obj)
	}
	list, d := types.ListValue(participantObjectType, elems)
	diags.Append(d...)
	return list
}

// windowsState maps a rotation's active windows; none (around the clock) is
// null, matching a configuration that omits `active_windows`.
func windowsState(api []ActiveWindow, diags *diag.Diagnostics) types.List {
	if len(api) == 0 {
		return types.ListNull(windowObjectType)
	}
	elems := make([]attr.Value, 0, len(api))
	for _, w := range api {
		obj, d := types.ObjectValue(windowObjectType.AttrTypes, map[string]attr.Value{
			"days": framework.StringSet(w.Days),
			"from": types.StringValue(w.From),
			"to":   types.StringValue(w.To),
		})
		diags.Append(d...)
		elems = append(elems, obj)
	}
	list, d := types.ListValue(windowObjectType, elems)
	diags.Append(d...)
	return list
}

// weekdaysValue maps byDays: empty (daily/custom rotations) is null, matching
// a configuration that omits weekdays.
func weekdaysValue(days []string) types.Set {
	if len(days) == 0 {
		return types.SetNull(types.StringType)
	}
	return framework.StringSet(days)
}

// rotationPath names `rotations[i].<attr>` for diagnostics.
func rotationPath(i int, attr string) path.Path {
	return path.Root("rotations").AtListIndex(i).AtName(attr)
}

// describeRotation is how diagnostics name a rotation.
func describeRotation(r rotationModel, i int) string {
	if r.Name.IsNull() || r.Name.IsUnknown() {
		return fmt.Sprintf("rotation #%d", i+1)
	}
	return fmt.Sprintf("rotation %q", r.Name.ValueString())
}
