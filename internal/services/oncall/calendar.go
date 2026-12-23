package oncall

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/mihari-inc/terraform-provider-mihari/internal/framework"
)

// A calendar rotation (ADR 0054) takes its people on call from the calendar
// events of an iCal feed. The feed's address is a secret the API never
// returns, so it is write-only here (`url_wo`, Terraform ≥ 1.11), never in
// the state, and sent when `url_wo_version` says so — as the status page
// password is.

// calendarModel is the `calendar` of a rotation in the resource.
type calendarModel struct {
	URLWO        types.String `tfsdk:"url_wo"`
	URLWOVersion types.Int64  `tfsdk:"url_wo_version"`
	MatchMode    types.String `tfsdk:"match_mode"`
	Provider     types.String `tfsdk:"provider"`
}

var calendarObjectType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"url_wo":         types.StringType,
	"url_wo_version": types.Int64Type,
	"match_mode":     types.StringType,
	"provider":       types.StringType,
}}

// calendarFeedObjectType is the `calendar` of a rotation in the data source.
var calendarFeedObjectType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"url_host":       types.StringType,
	"match_mode":     types.StringType,
	"last_synced_at": types.StringType,
	"last_error":     types.StringType,
}}

// calendarAddressValidator checks a calendar address's shape, trimmed as the
// API trims it (https, or webcal(s) read as https), without ever writing it
// in a diagnostic (framework.URLProblem): the address is a secret, and the
// framework's own validators quote the value they refuse. The API checks the
// host itself when the address is sent.
type calendarAddressValidator struct{}

func (calendarAddressValidator) Description(context.Context) string {
	return fmt.Sprintf("must be an https:// or webcal:// address of at most %d characters", MaxCalendarURLLength)
}

func (v calendarAddressValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (calendarAddressValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if !framework.Known(req.ConfigValue) {
		return
	}
	raw := req.ConfigValue.ValueString()
	const secret = " The address is not shown: it is a secret."
	if utf8.RuneCountInString(raw) > MaxCalendarURLLength {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid calendar address",
			fmt.Sprintf("The address is longer than %d characters.%s", MaxCalendarURLLength, secret))
		return
	}
	if problem := framework.URLProblem(strings.TrimSpace(raw), "https", "webcal", "webcals"); problem != "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid calendar address",
			"The address must be an https:// or webcal:// address: "+problem+". Copy it again from the "+
				"calendar's settings."+secret)
	}
}

// calendarOf decodes a rotation's `calendar`; zero (every field null) when
// the rotation has none, or one not known yet.
func calendarOf(ctx context.Context, r rotationModel, diags *diag.Diagnostics) calendarModel {
	var c calendarModel
	if framework.Known(r.Calendar) {
		diags.Append(r.Calendar.As(ctx, &c, basetypes.ObjectAsOptions{})...)
	}
	return c
}

// calendarURLDue reports whether a write sends a calendar rotation's
// address, which Terraform never stores: decided from the rotation of the
// same name in the prior state and url_wo_version, as the status page
// password is from password_wo_version.
//
//	prior rotation             | prior version | planned version | send
//	-------------------------- | ------------- | --------------- | ----------------------------------
//	none, or a cadence one     | —             | any             | yes: a new feed needs its address
//	calendar                   | any           | null            | no: the stored address is kept
//	calendar                   | v             | v               | no
//	calendar                   | null / v      | w (≠ prior)     | yes
func calendarURLDue(before rotationModel, priorVersion, plannedVersion types.Int64) bool {
	switch {
	case !isCalendarRotation(before.Source): // none (zero, its source null), or a cadence one
		return true
	case plannedVersion.IsNull():
		return false
	default:
		return plannedVersion.IsUnknown() || !plannedVersion.Equal(priorVersion)
	}
}

// sendsCalendarURL reports whether a write of the planned calendar rotation
// r sends its address, stored being the prior state's rotations (none on
// create).
func sendsCalendarURL(ctx context.Context, r rotationModel, stored []rotationModel, diags *diag.Diagnostics) bool {
	before, _ := findRotation(stored, r.Name.ValueString())
	return calendarURLDue(before,
		calendarOf(ctx, before, diags).URLWOVersion, calendarOf(ctx, r, diags).URLWOVersion)
}

// missingCalendarAddress is the error of a calendar rotation whose write must
// send an address (sendsCalendarURL) that the configuration does not give.
func missingCalendarAddress(r rotationModel, i int, diags *diag.Diagnostics) {
	diags.AddAttributeError(rotationPath(i, "calendar").AtName("url_wo"), "Missing calendar address",
		describeRotation(r, i)+" has no calendar address yet (it is new, renamed, or was a cadence rotation): "+
			"set calendar.url_wo to the calendar's iCal address, with calendar.url_wo_version.")
}

// calendarRotationInput is a calendar rotation of a write: no cadence, no
// participant, no active window, and its feed — the address (from the
// configuration, url) and the guide it was found with only when
// sendsCalendarURL says so; otherwise the API keeps the stored address.
func calendarRotationInput(ctx context.Context, r rotationModel, i int, url types.String, stored []rotationModel, diags *diag.Diagnostics) RotationInput {
	planned := calendarOf(ctx, r, diags)
	in := RotationInput{
		Name:          r.Name.ValueString(),
		Source:        SourceCalendar,
		Participants:  []ParticipantInput{},
		ActiveWindows: []ActiveWindow{},
		Calendar:      &CalendarInput{MatchMode: planned.MatchMode.ValueString()},
	}
	switch due := sendsCalendarURL(ctx, r, stored, diags); {
	case due && url.IsNull():
		missingCalendarAddress(r, i, diags)
	case due && framework.Known(url):
		in.Calendar.URL = url.ValueString()
		in.Calendar.Provider = planned.Provider.ValueString()
	}
	return in
}

// configuredAddress is the url_wo the configuration gives the rotation at
// index i of configured: unknown while it is not known (nor its calendar, nor
// the rotations), null when the configuration gives none.
func configuredAddress(ctx context.Context, configured []rotationModel, i int, diags *diag.Diagnostics) types.String {
	if i >= len(configured) || configured[i].Calendar.IsUnknown() {
		return types.StringUnknown()
	}
	return calendarOf(ctx, configured[i], diags).URLWO
}

// refuseMissingCalendarAddresses refuses at plan time a calendar rotation whose write
// must send an address the configuration does not give, so the apply does
// not fail after other resources of the run changed. An address not known
// yet is checked at apply.
func refuseMissingCalendarAddresses(ctx context.Context, plan, config scheduleModel, stored []rotationModel, diags *diag.Diagnostics) {
	var decoding diag.Diagnostics
	rotations, d := rotationsOf(ctx, plan.Rotations)
	decoding.Append(d...)
	configured, d := rotationsOf(ctx, config.Rotations)
	decoding.Append(d...)
	if decoding.HasError() {
		return // values not known yet: checked again at apply
	}
	for i, r := range rotations {
		// A calendar not known yet decodes to null fields: checked at apply.
		if !isCalendarRotation(r.Source) || !framework.Known(r.Name) || r.Calendar.IsUnknown() {
			continue
		}
		url := configuredAddress(ctx, configured, i, &decoding)
		if url.IsNull() && sendsCalendarURL(ctx, r, stored, &decoding) && !decoding.HasError() {
			missingCalendarAddress(r, i, diags)
		}
	}
}

// calendarState maps a rotation's feed to the resource's `calendar`. The
// address is never stored; url_wo_version and provider, which the API does
// not return, are prior's (the plan, or the prior state).
func calendarState(ctx context.Context, api Rotation, prior rotationModel, diags *diag.Diagnostics) types.Object {
	if api.Source != SourceCalendar {
		return types.ObjectNull(calendarObjectType.AttrTypes)
	}
	before := calendarOf(ctx, prior, diags)
	matchMode := types.StringNull()
	if api.Calendar != nil {
		matchMode = types.StringValue(api.Calendar.MatchMode)
	}
	version, provider := types.Int64Null(), types.StringNull()
	if framework.Known(before.URLWOVersion) {
		version = before.URLWOVersion
	}
	if framework.Known(before.Provider) {
		provider = before.Provider
	}
	obj, d := types.ObjectValue(calendarObjectType.AttrTypes, map[string]attr.Value{
		"url_wo":         types.StringNull(),
		"url_wo_version": version,
		"match_mode":     matchMode,
		"provider":       provider,
	})
	diags.Append(d...)
	return obj
}

// calendarFeedState maps a rotation's feed to the data source's `calendar`.
func calendarFeedState(_ context.Context, api Rotation, _ rotationModel, diags *diag.Diagnostics) types.Object {
	if api.Source != SourceCalendar || api.Calendar == nil {
		return types.ObjectNull(calendarFeedObjectType.AttrTypes)
	}
	obj, d := types.ObjectValue(calendarFeedObjectType.AttrTypes, map[string]attr.Value{
		"url_host":       types.StringValue(api.Calendar.URLHost),
		"match_mode":     types.StringValue(api.Calendar.MatchMode),
		"last_synced_at": framework.StringPtr(api.Calendar.LastSyncedAt),
		"last_error":     framework.StringPtr(api.Calendar.LastError),
	})
	diags.Append(d...)
	return obj
}

// calendarAttribute is the resource's `calendar` of a rotation.
func calendarAttribute() schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		Optional: true,
		MarkdownDescription: "The iCal feed of a calendar rotation: required when `source` is `calendar`, must be " +
			"omitted otherwise. Mihari reads it every 15 minutes, and after a write that sends its address or " +
			"changes `match_mode`; the people on call are the members its calendar events name, from a day back " +
			"to 60 days ahead.",
		Attributes: map[string]schema.Attribute{
			"url_wo": schema.StringAttribute{
				Optional:  true,
				Sensitive: true,
				WriteOnly: true,
				MarkdownDescription: fmt.Sprintf("The calendar's iCal (ICS) address, `https://` (or `webcal://`) on "+
					"a public host, at most %d characters. **Write-only** (Terraform ≥ 1.11): the address reads the "+
					"whole calendar, so it is never stored in the state, and the API never returns it. It is sent "+
					"when the rotation becomes a calendar rotation and whenever `url_wo_version` changes — changing "+
					"only the address does nothing. Requires `url_wo_version`. Can be fed from an ephemeral value. "+
					"Omit both to keep an address set in the web app (after an import, for example): a new calendar "+
					"rotation needs one.", MaxCalendarURLLength),
				Validators: []validator.String{
					calendarAddressValidator{},
					stringvalidator.AlsoRequires(path.MatchRelative().AtParent().AtName("url_wo_version")),
				},
			},
			"url_wo_version": schema.Int64Attribute{
				Optional: true,
				MarkdownDescription: "Version of `url_wo`. Change it (e.g. increment it) to send a new address. " +
					"Required with `url_wo`. A change of address made in the web app is not detected.",
				Validators: []validator.Int64{
					int64validator.AlsoRequires(path.MatchRelative().AtParent().AtName("url_wo")),
				},
			},
			"match_mode": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Default:  stringdefault.StaticString(MatchEmail),
				MarkdownDescription: "How a calendar event names the person on call: `" + MatchEmail + "` (a " +
					"member's email address in the title, the attendees, the description or the organizer) or `" +
					MatchName + "` (a member's name in the title). Defaults to `" + MatchEmail + "`; removing the " +
					"attribute resets it.",
				Validators: []validator.String{stringvalidator.OneOf(MatchEmail, MatchName)},
			},
			"provider": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "The calendar guide the address was found with, which the address is checked " +
					"against when it is sent: `google_calendar` (calendar.google.com), `outlook_calendar` (Outlook " +
					"hosts) or `ical_calendar` (any public host). Omit it to skip the check. The API does not store " +
					"it: an imported rotation has none.",
				Validators: []validator.String{stringvalidator.OneOf(CalendarGuideIDs...)},
			},
		},
	}
}

// namedValue is a rotation attribute a check names.
type namedValue struct {
	name  string
	value attr.Value
}

// validateCalendarRotation checks what a calendar rotation leaves out (its
// people and their hours come from its calendar) and that it has a feed. A
// value not known yet (a module's variable) is checked again at apply.
func validateCalendarRotation(rotation rotationModel, i int, diags *diag.Diagnostics) {
	who := describeRotation(rotation, i)
	for _, field := range []namedValue{
		{"start", rotation.Start},
		{"rotation_type", rotation.RotationType},
		{"weekdays", rotation.Weekdays},
		{"shift_minutes", rotation.ShiftMinutes},
		{"participants", rotation.Participants},
		{"active_windows", rotation.ActiveWindows},
	} {
		if framework.Known(field.value) {
			diags.AddAttributeError(rotationPath(i, field.name), "Unexpected "+field.name,
				fmt.Sprintf(`%s: %s must not be set when source is "calendar": the people on call are the `+
					`members its calendar events name, over the times those events cover.`, who, field.name))
		}
	}
	if rotation.Calendar.IsNull() {
		diags.AddAttributeError(rotationPath(i, "calendar"), "Missing calendar",
			who+`: calendar is required when source is "calendar", e.g. calendar = { url_wo = var.calendar_url, url_wo_version = 1 }.`)
	}
}

// validateCadenceRotation checks what a cadence rotation needs; a value not
// known yet is checked again at apply.
func validateCadenceRotation(rotation rotationModel, i int, diags *diag.Diagnostics) {
	who := describeRotation(rotation, i)
	for _, field := range []namedValue{
		{"start", rotation.Start},
		{"rotation_type", rotation.RotationType},
		{"participants", rotation.Participants},
	} {
		if field.value.IsNull() {
			diags.AddAttributeError(rotationPath(i, field.name), "Missing "+field.name,
				fmt.Sprintf(`%s: %s is required unless source is "calendar".`, who, field.name))
		}
	}
	if framework.Known(rotation.Calendar) {
		diags.AddAttributeError(rotationPath(i, "calendar"), "Unexpected calendar",
			who+`: calendar is only read on a calendar rotation: set source = "calendar", or remove calendar.`)
	}
	validateCadence(rotation, i, diags)
}
