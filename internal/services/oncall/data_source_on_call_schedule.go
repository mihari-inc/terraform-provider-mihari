package oncall

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/datasourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/mihari-inc/terraform-provider-mihari/internal/client"
	"github.com/mihari-inc/terraform-provider-mihari/internal/framework"
)

var (
	_ datasource.DataSourceWithConfigure        = (*scheduleDataSource)(nil)
	_ datasource.DataSourceWithConfigValidators = (*scheduleDataSource)(nil)
)

// NewOnCallScheduleDataSource returns the mihari_on_call_schedule data source.
func NewOnCallScheduleDataSource() datasource.DataSource { return &scheduleDataSource{} }

type scheduleDataSource struct{ client *client.Client }

type scheduleDataModel struct {
	ID            types.String `tfsdk:"id"`
	Name          types.String `tfsdk:"name"`
	Color         types.String `tfsdk:"color"`
	Timezone      types.String `tfsdk:"timezone"`
	Rotations     types.List   `tfsdk:"rotations"`
	ICSURL        types.String `tfsdk:"ics_url"`
	CreatedAt     types.String `tfsdk:"created_at"`
	RespondersNow types.List   `tfsdk:"responders_now"`
	NextChangeAt  types.String `tfsdk:"next_change_at"`
}

var responderObjectType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"user_id":  types.StringType,
	"name":     types.StringType,
	"pageable": types.BoolType,
}}

func (d *scheduleDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_on_call_schedule"
}

func (d *scheduleDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	computedString := func(description string) schema.StringAttribute {
		return schema.StringAttribute{Computed: true, MarkdownDescription: description}
	}
	// The attributes of a rotation, all read.
	readOnlyRotation := map[string]schema.Attribute{
		"id":   computedString("Rotation ID."),
		"name": computedString("Name of the rotation, unique in the schedule."),
		"source": computedString("`cadence` (participants take turns) or `calendar` (the members the calendar " +
			"events of its feed name). A calendar rotation's cadence fields, participants and active windows are null."),
		"start":         computedString("First hand-off (RFC 3339), written in the schedule's `timezone`."),
		"rotation_type": computedString("`daily`, `weekly` or `custom`."),
		"weekdays": schema.SetAttribute{
			Computed:            true,
			ElementType:         types.StringType,
			MarkdownDescription: "Hand-off days (`MO`…`SU`, UTC weekdays) of a `weekly` rotation; null for other rotation types.",
		},
		"shift_minutes": schema.Int64Attribute{
			Computed:            true,
			MarkdownDescription: "Shift length in minutes (`1440` for `daily`); null for a `weekly` rotation.",
		},
		"participants": schema.ListNestedAttribute{
			Computed:            true,
			MarkdownDescription: "Ordered rotation of users and teams.",
			NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
				"type": computedString("`user` or `team`."),
				"id":   computedString("User ID (a pending invitation's membership ID), or team ID."),
				"name": computedString("Display name of the member, the invited address or the team."),
			}},
		},
		"active_windows": schema.ListNestedAttribute{
			Computed:            true,
			MarkdownDescription: "When the rotation is on call, in the schedule's `timezone`; null: around the clock.",
			NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
				"days": schema.SetAttribute{
					Computed:            true,
					ElementType:         types.StringType,
					MarkdownDescription: "Local days (`MO`…`SU`) the window opens on.",
				},
				"from": computedString("Opening time, `HH:MM`."),
				"to":   computedString("Closing time, `HH:MM`; at or before `from`, on the next day."),
			}},
		},
		"handoff_time": computedString("Time of day of the hand-offs (`HH:MM`) in `timezone`."),
		"calendar": schema.SingleNestedAttribute{
			Computed: true,
			MarkdownDescription: "The iCal feed of a calendar rotation, never its address (a secret); null for a " +
				"cadence rotation.",
			Attributes: map[string]schema.Attribute{
				"url_host": computedString("Host of the feed's address."),
				"match_mode": computedString("How a calendar event names the person on call: `" + MatchEmail +
					"` or `" + MatchName + "`."),
				"last_synced_at": computedString("When a sync last stored the calendar's shifts (RFC 3339, UTC); " +
					"null until the first one succeeds."),
				"last_error": computedString("Why the last sync failed (the shifts stored before still page); " +
					"null after a success."),
			},
		},
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads an on-call schedule by `id` or by exact `name`: its rotations, and who it pages at " +
			"read time. Set exactly one of `id` and `name`; reading by a name that several schedules share is an error.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Schedule ID. Exactly one of `id` and `name` must be set.",
				Validators: []validator.String{
					stringvalidator.RegexMatches(uuidPattern, "must be a schedule ID (UUID)"),
				},
			},
			"name": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Exact, case-sensitive schedule name. Exactly one of `id` and `name` must be set.",
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"color":    computedString("Color of the schedule in the web UI."),
			"timezone": computedString("IANA time zone of the schedule."),
			"rotations": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "The schedule's rotations, on call together, in order.",
				NestedObject:        schema.NestedAttributeObject{Attributes: readOnlyRotation},
			},
			"ics_url": schema.StringAttribute{
				Computed:  true,
				Sensitive: true,
				MarkdownDescription: "Private iCalendar feed of the schedule's shifts. **Secret:** anyone with the URL " +
					"can read participant names and upcoming shifts.",
			},
			"created_at": computedString("Creation timestamp (RFC 3339)."),
			"responders_now": schema.ListNestedAttribute{
				Computed: true,
				MarkdownDescription: "Who is on call when the data source is read: the people of every rotation " +
					"active then, each once, vacations applied. A step paging the schedule reaches those whose `pageable` " +
					"is true. Changes with every hand-off.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"user_id": computedString("User ID (a pending invitation's membership ID)."),
					"name":    computedString("Display name."),
					"pageable": schema.BoolAttribute{
						Computed:            true,
						MarkdownDescription: "False for a pending invitation, which has no account: nobody is paged.",
					},
				}},
			},
			"next_change_at": computedString("When the people on call next change after the read (RFC 3339, UTC); " +
				"null when nothing changes within a month."),
		},
	}
}

func (d *scheduleDataSource) ConfigValidators(context.Context) []datasource.ConfigValidator {
	return []datasource.ConfigValidator{
		datasourcevalidator.ExactlyOneOf(path.MatchRoot("id"), path.MatchRoot("name")),
	}
}

func (d *scheduleDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = framework.ClientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *scheduleDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg scheduleDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := cfg.ID.ValueString()
	if cfg.ID.IsNull() {
		id = d.findIDByName(ctx, cfg.Name.ValueString(), &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	s, err := GetSchedule(ctx, d.client, id)
	if client.IsNotFound(err) {
		resp.Diagnostics.AddAttributeError(path.Root("id"), "On-call schedule not found",
			fmt.Sprintf("No on-call schedule of the organization has the ID %q.", id))
		return
	}
	if err != nil {
		framework.AddAPIError(&resp.Diagnostics, "read on-call schedule", err)
		return
	}

	state := scheduleDataState(ctx, s, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	// A configured id keeps its spelling (UUIDs are case-insensitive).
	state.ID = framework.KeepPriorCase(cfg.ID, types.StringValue(s.ID))
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// findIDByName resolves an exact, case-sensitive name. The server-side
// filter only narrows the list: names are compared here.
func (d *scheduleDataSource) findIDByName(ctx context.Context, name string, diags *diag.Diagnostics) string {
	list, err := ListSchedules(ctx, d.client, name)
	if err != nil {
		framework.AddAPIError(diags, "list on-call schedules", err)
		return ""
	}
	var ids []string
	for _, s := range list {
		if s.Name == name {
			ids = append(ids, s.ID)
		}
	}
	switch len(ids) {
	case 0:
		diags.AddAttributeError(path.Root("name"), "On-call schedule not found",
			fmt.Sprintf("No on-call schedule of the organization is named %q.", name))
	case 1:
		return ids[0]
	default:
		diags.AddAttributeError(path.Root("name"), "Ambiguous on-call schedule name",
			fmt.Sprintf("%d on-call schedules are named %q (IDs %s). Schedule names are not unique: read it by id instead.",
				len(ids), name, strings.Join(ids, ", ")))
	}
	return ""
}

func scheduleDataState(ctx context.Context, s *Schedule, diags *diag.Diagnostics) scheduleDataModel {
	responders := make([]attr.Value, 0, len(s.RespondersNow))
	for _, r := range s.RespondersNow {
		obj, d := types.ObjectValue(responderObjectType.AttrTypes, map[string]attr.Value{
			"user_id":  types.StringValue(r.UserID),
			"name":     types.StringValue(r.Name),
			"pageable": types.BoolValue(r.Pageable),
		})
		diags.Append(d...)
		responders = append(responders, obj)
	}
	respondersNow, d := types.ListValue(responderObjectType, responders)
	diags.Append(d...)
	return scheduleDataModel{
		ID:            types.StringValue(s.ID),
		Name:          types.StringValue(s.Name),
		Color:         types.StringValue(s.Color),
		Timezone:      types.StringValue(s.Timezone),
		Rotations:     rotationsState(ctx, s.Rotations, nil, s.Timezone, dataRotations, diags),
		ICSURL:        types.StringValue(s.ICSURL),
		CreatedAt:     types.StringValue(s.CreatedAt),
		RespondersNow: respondersNow,
		NextChangeAt:  framework.StringPtr(s.NextChangeAt),
	}
}
