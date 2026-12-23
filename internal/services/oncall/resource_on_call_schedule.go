package oncall

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/mihari-inc/terraform-provider-mihari/internal/client"
	"github.com/mihari-inc/terraform-provider-mihari/internal/framework"
)

var (
	_ resource.ResourceWithConfigure      = (*scheduleResource)(nil)
	_ resource.ResourceWithImportState    = (*scheduleResource)(nil)
	_ resource.ResourceWithValidateConfig = (*scheduleResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*scheduleResource)(nil)
)

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// namePattern rejects leading and trailing whitespace (the API trims names, so
// a padded name would never match its stored value). (?s): a name may span
// lines; only its ends are checked.
var namePattern = regexp.MustCompile(`(?s)^\S(.*\S)?$`)

// timeOfDayPattern is "HH:MM", 24-hour, as the API stores an active window.
var timeOfDayPattern = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

// NewOnCallScheduleResource returns the mihari_on_call_schedule resource.
func NewOnCallScheduleResource() resource.Resource { return &scheduleResource{} }

type scheduleResource struct{ client *client.Client }

type scheduleModel struct {
	ID        types.String `tfsdk:"id"`
	Name      types.String `tfsdk:"name"`
	Color     types.String `tfsdk:"color"`
	Timezone  types.String `tfsdk:"timezone"`
	Rotations types.List   `tfsdk:"rotations"`
	ICSURL    types.String `tfsdk:"ics_url"`
	CreatedAt types.String `tfsdk:"created_at"`
}

func (r *scheduleResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_on_call_schedule"
}

const scheduleResourceDescription = "Manages an on-call schedule: its rotations, on call together. At any instant, " +
	"every rotation active then pages its holder, and the schedule pages all of them. Escalation policies page " +
	"whoever is on call by targeting the schedule " +
	"(`mihari_escalation_policy` step target `{ type = \"schedule\", id = mihari_on_call_schedule.x.id }`).\n\n" +
	"**The resource owns every rotation.** A rotation, participant or time range added in the web app shows as " +
	"drift, and the next apply removes it. Rotations are matched by `name`: renaming one gives it a new `id`, " +
	"and the calendar feed's events of it are replaced.\n\n" +
	"**Calendar rotations.** A rotation with `source = \"calendar\"` takes its people on call from the calendar " +
	"events of an iCal feed (`calendar`) instead of a cadence: it has no `start`, `rotation_type`, `weekdays`, " +
	"`shift_minutes`, `participants` or `active_windows`, and a stretch that no calendar shift covers has " +
	"nobody on call for it. Its address is write-only (`calendar.url_wo`, Terraform ≥ 1.11): never in the state, sent " +
	"when `calendar.url_wo_version` changes.\n\n" +
	"**Applying a change hands the pager over immediately.** A rotation is recomputed from its `start` on every " +
	"read: changing its `participants` (adding, removing or reordering), `start`, `rotation_type`, `weekdays`, " +
	"`shift_minutes` or `active_windows` can change who is on call right now and reshuffles every future shift. " +
	"A calendar rotation's people change when its calendar does, within 15 minutes. " +
	"Time ranges can leave stretches with nobody on call.\n\n" +
	"**Billing.** On the Platform plan, every person a schedule can page, when an escalation step pages it by SMS " +
	"or phone call, counts as a billable SMS/call responder: adding a participant can increase the invoice.\n\n" +
	"**Drift.** Offboarding a member, or deleting a team, removes them from `participants` server-side; the next " +
	"plan shows it as a change to restore, which the API refuses until the configuration drops them.\n\n" +
	"The schedule is never replaced: replacing it would change its ID (escalation policies would target a deleted " +
	"schedule) and its calendar feed URL (`ics_url`), breaking every calendar subscription. Destroying a schedule " +
	"that an escalation policy still targets fails (HTTP 409) until the policy no longer references it.\n\n" +
	"~> **Removing a schedule and its policy references in the same change fails.** Terraform destroys the " +
	"schedule before it updates the policies that referenced it, so the API answers HTTP 409 on every apply. " +
	"Apply the policy change first (`terraform apply -target=mihari_escalation_policy.<name>`), then apply again " +
	"to delete the schedule; or add `lifecycle { create_before_destroy = true }` to the schedule and apply once " +
	"before removing it, so Terraform updates the policies first."

func (r *scheduleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: scheduleResourceDescription,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Schedule ID (UUID). Use it as an escalation policy `schedule` target and to import the schedule.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Display name, 1–120 characters without leading or trailing spaces. Not unique.",
				Validators: []validator.String{
					stringvalidator.UTF8LengthBetween(1, 120),
					stringvalidator.RegexMatches(namePattern, "must not start or end with whitespace"),
				},
			},
			"color": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Default:  stringdefault.StaticString(Colors[0]),
				MarkdownDescription: "Color of the schedule in the web UI: one of `" + strings.Join(Colors, "`, `") +
					"`. Defaults to `aqua`; removing the attribute resets it to `aqua`.",
				Validators: []validator.String{stringvalidator.OneOf(Colors...)},
			},
			"timezone": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Default:  stringdefault.StaticString("UTC"),
				MarkdownDescription: "IANA time zone of the schedule (e.g. `Europe/Paris`). `active_windows` are read " +
					"in it, with its daylight-saving rules, and each rotation's `handoff_time` is expressed in it. " +
					"Shifts themselves are computed from the absolute instant `start` with fixed lengths in UTC, so " +
					"they do not follow daylight-saving changes (a 09:00 `Europe/Paris` hand-off anchored in winter " +
					"happens at 10:00 local time in summer). Defaults to `UTC`; removing the attribute resets it to `UTC`.",
				Validators: []validator.String{framework.TimezoneValidator()},
			},
			"rotations": schema.ListNestedAttribute{
				Required: true,
				MarkdownDescription: fmt.Sprintf("The schedule's rotations, 1–%d, on call together. Their order is the "+
					"order the web app lists them in.", MaxRotations),
				Validators: []validator.List{
					listvalidator.SizeBetween(1, MaxRotations),
					listvalidator.NoNullValues(),
				},
				NestedObject: schema.NestedAttributeObject{Attributes: rotationAttributes()},
			},
			"ics_url": schema.StringAttribute{
				Computed:  true,
				Sensitive: true,
				MarkdownDescription: "Private iCalendar feed of the schedule's shifts. **Secret:** anyone with the URL can " +
					"read participant names and the next 180 days of shifts without signing in.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"created_at": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Creation timestamp (RFC 3339).",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func rotationAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"id": schema.StringAttribute{
			Computed: true,
			MarkdownDescription: "Rotation ID, kept while the rotation keeps its `name`. The calendar feed's events " +
				"carry it.",
			PlanModifiers: []planmodifier.String{rotationIDModifier{}},
		},
		"name": schema.StringAttribute{
			Required: true,
			MarkdownDescription: fmt.Sprintf("Name of the rotation, 1–%d characters without leading or trailing "+
				"spaces, unique in the schedule (case ignored). It identifies the rotation: renaming it gives it a "+
				"new `id`.", MaxRotationNameLength),
			Validators: []validator.String{
				stringvalidator.UTF8LengthBetween(1, MaxRotationNameLength),
				stringvalidator.RegexMatches(namePattern, "must not start or end with whitespace"),
			},
		},
		"source": schema.StringAttribute{
			Optional: true,
			Computed: true,
			Default:  stringdefault.StaticString(SourceCadence),
			MarkdownDescription: "Where the people on call come from: `cadence` (the default: `participants` take " +
				"turns from `start`) or `calendar` (the members the calendar events of `calendar` name). A calendar " +
				"rotation leaves out `start`, `rotation_type`, `weekdays`, `shift_minutes`, `participants` and " +
				"`active_windows` (null in state). Turning a rotation into a calendar rotation or back keeps its " +
				"`id`; turning it back deletes its feed.",
			Validators: []validator.String{stringvalidator.OneOf(SourceCadence, SourceCalendar)},
		},
		"start": schema.StringAttribute{
			Optional: true,
			MarkdownDescription: "First hand-off, as an RFC 3339 timestamp with its UTC offset (e.g. " +
				"`2026-01-05T09:00:00+01:00`). Its time of day is the hand-off time of every shift. Compared as an " +
				"instant: `2026-01-05T09:00:00+01:00` and `2026-01-05T08:00:00Z` are the same value, and your " +
				"spelling is kept in state. An imported schedule spells it in its `timezone` (a configuration " +
				"written with another offset shows one in-place update that changes nothing server-side). " +
				"A `start` in the future puts the first participant on call until then; a new `start` is at most " +
				"a year from now (the API refuses a later one, but keeps a stored one sent back unchanged). " +
				"Required unless `source` is `calendar`.",
			Validators: []validator.String{startValidator{}},
		},
		"rotation_type": schema.StringAttribute{
			Optional: true,
			MarkdownDescription: "Cadence of the rotation, required unless `source` is `calendar`:\n" +
				"  - `daily`: a new participant every 24 hours at the time of day of `start` (`shift_minutes` is 1440);\n" +
				"  - `weekly`: a hand-off on each day of `weekdays` (UTC weekdays), at the time of day of `start`; each shift lasts " +
				"until the next listed day (the last listed day's participant keeps the pager over the gap);\n" +
				"  - `custom`: a new participant every `shift_minutes` minutes from `start`.",
			Validators: []validator.String{stringvalidator.OneOf(RotationDaily, RotationWeekly, RotationCustom)},
		},
		"weekdays": schema.SetAttribute{
			Optional:    true,
			ElementType: types.StringType,
			MarkdownDescription: "Hand-off days of a `weekly` rotation, as RRULE codes `MO`, `TU`, `WE`, `TH`, `FR`, " +
				"`SA`, `SU`. Required when `rotation_type` is `weekly`, must be omitted otherwise.\n\n" +
				"**Days are UTC weekdays**, not days in `timezone`: the platform hands off on each listed UTC " +
				"weekday at the UTC time of day of `start`. They only differ when the hand-off time falls on " +
				"another calendar day in UTC: Monday 00:30 in `Europe/Paris` is Sunday 23:30 UTC, so a Monday " +
				"00:30 Paris hand-off is written `SU`.",
			Validators: []validator.Set{
				setvalidator.SizeBetween(1, len(framework.Weekdays)),
				setvalidator.ValueStringsAre(stringvalidator.OneOf(framework.Weekdays...)),
			},
		},
		"shift_minutes": schema.Int64Attribute{
			Optional: true,
			Computed: true,
			MarkdownDescription: fmt.Sprintf("Length of each shift in minutes (%d–%d, e.g. `720` for 12 hours). "+
				"Required when `rotation_type` is `custom`; must be omitted for `weekly` (null in state); for "+
				"`daily` it is always `1440` (omit it or set `1440`).", MinShiftMinutes, MaxShiftMinutes),
			Validators:    []validator.Int64{int64validator.Between(MinShiftMinutes, MaxShiftMinutes)},
			PlanModifiers: []planmodifier.Int64{shiftMinutesModifier{}},
		},
		"participants": schema.ListNestedAttribute{
			Optional: true,
			MarkdownDescription: fmt.Sprintf("Ordered rotation, 0–%d entries, required unless `source` is "+
				"`calendar`. Shift *k* goes to entry *k mod n*, so order matters and duplicates weight the rotation "+
				"(`[a, b, a]` gives `a` two shifts out of three). Without participants (`[]`), the rotation pages "+
				"nobody.", MaxParticipants),
			Validators: []validator.List{
				listvalidator.SizeAtMost(MaxParticipants),
				listvalidator.NoNullValues(),
			},
			NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
				"type": schema.StringAttribute{
					Required: true,
					MarkdownDescription: "`user` (one member) or `team` (the team's active owners, admins and " +
						"responders, read when paging).",
					Validators: []validator.String{stringvalidator.OneOf(ParticipantUser, ParticipantTeam)},
				},
				"id": schema.StringAttribute{
					Required: true,
					MarkdownDescription: "For `user`: the member's **`user_id`** (`data.mihari_member.<name>.user_id`, " +
						"not the membership `id`); a pending invitation, which has no `user_id` yet, is named by its " +
						"membership `id` and pages nobody: once the person accepts, replace it with their `user_id` " +
						"(the API then refuses the membership `id`). " +
						"For `team`: the team ID (**Copy team ID** in Settings › Organization › Teams).",
					Validators: []validator.String{
						stringvalidator.RegexMatches(uuidPattern, "must be a user, membership or team ID (UUID)"),
					},
				},
				"name": schema.StringAttribute{
					Computed: true,
					MarkdownDescription: "Display name, filled by the API when the schedule is written: the member's " +
						"name (or email), the invited address, or the team name. Shown as known after apply whenever " +
						"the schedule changes.",
				},
			}},
		},
		"active_windows": schema.ListNestedAttribute{
			Optional: true,
			MarkdownDescription: fmt.Sprintf("When the rotation is on call (the web app's *time ranges*), 1–%d "+
				"windows read in the schedule's `timezone`. Omit it for around the clock. Outside its windows the "+
				"rotation pages nobody.", MaxActiveWindows),
			Validators: []validator.List{
				listvalidator.SizeBetween(1, MaxActiveWindows),
				listvalidator.NoNullValues(),
			},
			NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
				"days": schema.SetAttribute{
					Required:    true,
					ElementType: types.StringType,
					MarkdownDescription: "Days the window opens on (`MO`…`SU`), as local days in `timezone` — unlike " +
						"`weekdays`, which are UTC weekdays.",
					Validators: []validator.Set{
						setvalidator.SizeBetween(1, len(framework.Weekdays)),
						setvalidator.ValueStringsAre(stringvalidator.OneOf(framework.Weekdays...)),
					},
				},
				"from": schema.StringAttribute{
					Required:            true,
					MarkdownDescription: "Opening time, `HH:MM` (24h).",
					Validators:          []validator.String{stringvalidator.RegexMatches(timeOfDayPattern, "must be HH:MM (24h)")},
				},
				"to": schema.StringAttribute{
					Required: true,
					MarkdownDescription: "Closing time, `HH:MM` (24h). At or before `from`, the window runs into the " +
						"next day (`22:00`–`06:00`); equal to `from`, it lasts 24 hours.",
					Validators: []validator.String{stringvalidator.RegexMatches(timeOfDayPattern, "must be HH:MM (24h)")},
				},
			}},
		},
		"handoff_time": schema.StringAttribute{
			Computed: true,
			MarkdownDescription: "Time of day of the hand-offs (`HH:MM`), derived from `start` in `timezone`; " +
				"null for a calendar rotation.",
			PlanModifiers: []planmodifier.String{handoffTimeModifier{}},
		},
		"calendar": calendarAttribute(),
	}
}

func (r *scheduleResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = framework.ClientFrom(req.ProviderData, &resp.Diagnostics)
}

// ValidateConfig enforces the API's rules on the configuration (what each
// rotation's source needs, cadence per rotation, unique rotation names), so
// they fail at plan time instead of mid-apply. Terraform validates again at
// apply, with every value known.
func (r *scheduleResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg scheduleModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	rotations, diags := rotationsOf(ctx, cfg.Rotations)
	if diags.HasError() {
		return // unknown rotations: validated again at apply
	}
	seen := map[string]int{}
	for i, rotation := range rotations {
		switch {
		case rotation.Source.IsUnknown():
		case isCalendarRotation(rotation.Source):
			validateCalendarRotation(rotation, i, &resp.Diagnostics)
		default:
			validateCadenceRotation(rotation, i, &resp.Diagnostics)
		}
		if rotation.Name.IsNull() || rotation.Name.IsUnknown() {
			continue
		}
		key := strings.ToLower(rotation.Name.ValueString())
		if first, dup := seen[key]; dup {
			resp.Diagnostics.AddAttributeError(rotationPath(i, "name"), "Duplicate rotation name",
				fmt.Sprintf("rotations[%d] and rotations[%d] are both named %q (case ignored): rotation names are "+
					"unique in a schedule.", first, i, rotation.Name.ValueString()))
			continue
		}
		seen[key] = i
	}
}

// validateCadence checks the cadence rules of one cadence rotation.
func validateCadence(rotation rotationModel, i int, diags *diag.Diagnostics) {
	if rotation.RotationType.IsNull() || rotation.RotationType.IsUnknown() {
		return
	}
	weekdaysSet := framework.Known(rotation.Weekdays)
	shiftSet := framework.Known(rotation.ShiftMinutes)
	who := describeRotation(rotation, i)

	switch rotation.RotationType.ValueString() {
	case RotationWeekly:
		if rotation.Weekdays.IsNull() {
			diags.AddAttributeError(rotationPath(i, "weekdays"), "Missing weekdays",
				who+`: weekdays is required when rotation_type is "weekly": list the hand-off days, e.g. ["MO", "TH"].`)
		}
		if shiftSet {
			diags.AddAttributeError(rotationPath(i, "shift_minutes"), "Unexpected shift_minutes",
				who+`: shift_minutes must not be set when rotation_type is "weekly": each shift lasts until the next `+
					`day listed in weekdays. Use rotation_type = "custom" for a fixed shift length.`)
		}
	case RotationDaily:
		if weekdaysSet {
			diags.AddAttributeError(rotationPath(i, "weekdays"), "Unexpected weekdays",
				who+`: weekdays must not be set when rotation_type is "daily". Use rotation_type = "weekly" to hand off on given days.`)
		}
		if shiftSet && rotation.ShiftMinutes.ValueInt64() != DailyShiftMinutes {
			diags.AddAttributeError(rotationPath(i, "shift_minutes"), "Invalid shift_minutes",
				fmt.Sprintf(`%s: a daily rotation always lasts %d minutes; omit shift_minutes, or use `+
					`rotation_type = "custom" for a %d-minute shift.`, who, DailyShiftMinutes, rotation.ShiftMinutes.ValueInt64()))
		}
	case RotationCustom:
		if rotation.ShiftMinutes.IsNull() {
			diags.AddAttributeError(rotationPath(i, "shift_minutes"), "Missing shift_minutes",
				who+`: shift_minutes is required when rotation_type is "custom", e.g. 720 for 12-hour shifts.`)
		}
		if weekdaysSet {
			diags.AddAttributeError(rotationPath(i, "weekdays"), "Unexpected weekdays",
				who+`: weekdays must not be set when rotation_type is "custom". Use rotation_type = "weekly" to hand off on given days.`)
		}
	}
}

// ModifyPlan refuses a calendar rotation that needs its address and has none
// (refuseMissingCalendarAddresses): which one does depends on the prior state, which
// ValidateConfig does not see.
func (r *scheduleResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return // destroy
	}
	var plan, config, prior scheduleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if !req.State.Raw.IsNull() {
		resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	stored, d := rotationsOf(ctx, prior.Rotations)
	resp.Diagnostics.Append(d...)
	refuseMissingCalendarAddresses(ctx, plan, config, stored, &resp.Diagnostics)
}

func (r *scheduleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, config scheduleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := buildScheduleRequest(ctx, plan, config, nil, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	created, err := CreateSchedule(ctx, r.client, body)
	if err != nil {
		framework.AddAPIError(&resp.Diagnostics, "create on-call schedule", err)
		return
	}
	state := scheduleState(ctx, created, plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *scheduleResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var prior scheduleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	got, err := GetSchedule(ctx, r.client, prior.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		framework.AddAPIError(&resp.Diagnostics, "read on-call schedule", err)
		return
	}
	state := scheduleState(ctx, got, prior, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *scheduleResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, config, prior scheduleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	stored, d := rotationsOf(ctx, prior.Rotations)
	resp.Diagnostics.Append(d...)
	body := buildScheduleRequest(ctx, plan, config, stored, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	updated, err := UpdateSchedule(ctx, r.client, prior.ID.ValueString(), body)
	if err != nil {
		framework.AddAPIError(&resp.Diagnostics, "update on-call schedule", err)
		return
	}
	state := scheduleState(ctx, updated, plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *scheduleResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var prior scheduleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := DeleteSchedule(ctx, r.client, prior.ID.ValueString())
	if err == nil || client.IsNotFound(err) {
		return
	}
	var apiErr *client.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusConflict {
		resp.Diagnostics.AddError("Unable to delete on-call schedule",
			fmt.Sprintf("The Mihari API answered HTTP 409 to %s %s:\n\n%s\n\nRemove the schedule from the steps of "+
				"these escalation policies first. When the schedule and the policy references to it are removed in "+
				"the same change, Terraform destroys the schedule before it updates the policies, so this error "+
				"repeats on every apply. Either apply the policy change first "+
				"(`terraform apply -target=mihari_escalation_policy.<name>`), then apply again to delete the "+
				"schedule; or add `lifecycle { create_before_destroy = true }` to the schedule and apply once "+
				"before removing it, so Terraform updates the policies first.",
				apiErr.Method, apiErr.Path, strings.Join(apiErr.Messages, "\n")))
		return
	}
	framework.AddAPIError(&resp.Diagnostics, "delete on-call schedule", err)
}

func (r *scheduleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id := strings.TrimSpace(req.ID)
	if !uuidPattern.MatchString(id) {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("Expected the on-call schedule ID (a UUID, visible in the web UI URL /on-call/<id>), got %q.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}

// scheduleState maps an API response to state. prior is the plan
// (create/update) or the prior state (read/import): its spellings of the
// time zone, the starts and the participant IDs are kept when they are
// semantically equal to the API's canonical values.
func scheduleState(ctx context.Context, s *Schedule, prior scheduleModel, diags *diag.Diagnostics) scheduleModel {
	before, d := rotationsOf(ctx, prior.Rotations)
	diags.Append(d...)
	return scheduleModel{
		ID:        types.StringValue(s.ID),
		Name:      types.StringValue(s.Name),
		Color:     types.StringValue(s.Color),
		Timezone:  framework.KeepPriorCase(prior.Timezone, types.StringValue(s.Timezone)),
		Rotations: rotationsState(ctx, s.Rotations, before, s.Timezone, resourceRotations, diags),
		ICSURL:    types.StringValue(s.ICSURL),
		CreatedAt: types.StringValue(s.CreatedAt),
	}
}
