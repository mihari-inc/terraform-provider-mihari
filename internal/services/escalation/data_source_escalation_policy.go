package escalation

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/datasourcevalidator"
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
	_ datasource.DataSourceWithConfigure        = (*policyDataSource)(nil)
	_ datasource.DataSourceWithConfigValidators = (*policyDataSource)(nil)
)

// NewEscalationPolicyDataSource returns the mihari_escalation_policy data source.
func NewEscalationPolicyDataSource() datasource.DataSource { return &policyDataSource{} }

type policyDataSource struct{ client *client.Client }

type policyDataModel struct {
	ID                 types.String `tfsdk:"id"`
	Name               types.String `tfsdk:"name"`
	Description        types.String `tfsdk:"description"`
	Steps              types.List   `tfsdk:"steps"`
	RepeatCount        types.Int64  `tfsdk:"repeat_count"`
	RepeatDelayMinutes types.Int64  `tfsdk:"repeat_delay_minutes"`
	FallbackPolicyID   types.String `tfsdk:"fallback_policy_id"`
	UsedBy             types.Object `tfsdk:"used_by"`
	CreatedAt          types.String `tfsdk:"created_at"`
	UpdatedAt          types.String `tfsdk:"updated_at"`
}

var usedByAttrTypes = map[string]attr.Type{
	"monitors":    types.Int64Type,
	"heartbeats":  types.Int64Type,
	"alert_rules": types.Int64Type,
}

func (d *policyDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_escalation_policy"
}

func (d *policyDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads an escalation policy by `id` or by `name` (exactly one). Policy names are not unique: " +
			"a `name` matching no policy or several policies is an error — use `id` in that case.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Escalation policy ID. Exactly one of `id` and `name` must be set.",
				Validators:          []validator.String{uuidValidator()},
			},
			"name": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Exact name of the policy. Exactly one of `id` and `name` must be set.",
				Validators:          nameValidators(),
			},
			"description": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Description, null when none.",
			},
			"steps": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "Escalation steps, in ladder order (empty when the policy has no step).",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"kind": schema.StringAttribute{
						Computed: true,
						MarkdownDescription: "`page`: the step pages its targets, or runs the policy of `run_policy_id`. " +
							"`rule`: the step pages nobody and tests its `rule`. `runbook`: the step pages nobody and " +
							"holds the policy's `runbook`.",
					},
					"delay_minutes": schema.Int64Attribute{
						Computed: true,
						MarkdownDescription: "Minutes to wait after the previous step before paging this one, testing its " +
							"rule, or reaching its runbook.",
					},
					"methods": schema.SetAttribute{
						Computed:            true,
						ElementType:         types.StringType,
						MarkdownDescription: "Paging methods: `call`, `sms`, `email`, `push`. Empty when the step uses the incident's severity.",
					},
					"uses_incident_severity": schema.BoolAttribute{
						Computed:            true,
						MarkdownDescription: "Whether the step pages with the methods of the incident's severity instead of its own.",
					},
					"channel_ids": schema.SetAttribute{
						Computed:            true,
						ElementType:         types.StringType,
						MarkdownDescription: "Notification channel IDs the step posts to.",
					},
					"run_policy_id": schema.StringAttribute{
						Computed: true,
						MarkdownDescription: "ID of the escalation policy a page step runs instead of paging, or a " +
							"`run` rule runs when its condition holds; null on any other step, and once that policy is deleted.",
					},
					"rule": schema.SingleNestedAttribute{
						Computed: true,
						MarkdownDescription: "The rule of a rule step, null on any other step: when the ladder reaches the " +
							"step and `condition` holds, `action` runs.",
						Attributes: ruleDataSourceAttributes(),
					},
					"hand_off_policy_id": schema.StringAttribute{
						Computed: true,
						MarkdownDescription: "ID of the escalation policy a `hand_off` rule hands the incident to; null on " +
							"any other step, and once that policy is deleted.",
					},
					"runbook": schema.StringAttribute{
						Computed: true,
						MarkdownDescription: "The runbook of a runbook step, the policy's: the Markdown steps to " +
							"follow, or a link to them. Null on any other step.",
					},
					"targets": schema.ListNestedAttribute{
						Computed: true,
						MarkdownDescription: "Who the step pages (empty on a rule step, on a runbook step and on a step " +
							"that runs a policy).",
						NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
							"type": schema.StringAttribute{
								Computed:            true,
								MarkdownDescription: "`user`, `schedule`, `team` or `everyone`.",
							},
							"id": schema.StringAttribute{
								Computed:            true,
								MarkdownDescription: "User ID (`user`), on-call schedule ID (`schedule`) or team ID (`team`); null for `everyone`.",
							},
							"label": schema.StringAttribute{
								Computed:            true,
								MarkdownDescription: "Display name resolved when the policy was last written.",
							},
						}},
					},
				}},
			},
			"repeat_count": schema.Int64Attribute{
				Computed: true,
				MarkdownDescription: "How many more times the steps run, from the first, while nobody acknowledges " +
					"the incident: `0` when they run once.",
			},
			"repeat_delay_minutes": schema.Int64Attribute{
				Computed: true,
				MarkdownDescription: "Minutes after the last step before each repeat, and before the policy " +
					"falls back to its fallback policy.",
			},
			"fallback_policy_id": schema.StringAttribute{
				Computed: true,
				MarkdownDescription: "ID of the escalation policy that takes the incident over once every pass went " +
					"unacknowledged; null when none, and once that policy is deleted.",
			},
			"used_by": schema.SingleNestedAttribute{
				Computed:            true,
				MarkdownDescription: "How many objects page through this policy.",
				Attributes: map[string]schema.Attribute{
					"monitors":    schema.Int64Attribute{Computed: true, MarkdownDescription: "Uptime monitors."},
					"heartbeats":  schema.Int64Attribute{Computed: true, MarkdownDescription: "Heartbeats."},
					"alert_rules": schema.Int64Attribute{Computed: true, MarkdownDescription: "Telemetry alert rules."},
				},
			},
			"created_at": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Creation time (RFC 3339).",
			},
			"updated_at": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Last modification time (RFC 3339).",
			},
		},
	}
}

func ruleDataSourceAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"condition": schema.SingleNestedAttribute{
			Computed:            true,
			MarkdownDescription: "What the rule tests. Only the attributes of its `type` are set.",
			Attributes: map[string]schema.Attribute{
				"type": schema.StringAttribute{
					Computed:            true,
					MarkdownDescription: "`time` (a weekly window), `severity` (the incident's severity) or `source` (what opened the incident).",
				},
				"timezone": schema.StringAttribute{
					Computed:            true,
					MarkdownDescription: "For `time`: the IANA time zone the window is read in.",
				},
				"days": schema.SetAttribute{
					Computed:            true,
					ElementType:         types.StringType,
					MarkdownDescription: "For `time`: the days the window starts on (`MO` to `SU`).",
				},
				"from": schema.StringAttribute{
					Computed:            true,
					MarkdownDescription: "For `time`: when the window starts, `HH:MM`.",
				},
				"to": schema.StringAttribute{
					Computed:            true,
					MarkdownDescription: "For `time`: when the window ends, `HH:MM`; the next day when it is not after `from`.",
				},
				"severity_ids": schema.SetAttribute{
					Computed:            true,
					ElementType:         types.StringType,
					MarkdownDescription: "For `severity`: the IDs of the severities the condition holds for; empty once they are all deleted.",
				},
				"sources": schema.SetAttribute{
					Computed:            true,
					ElementType:         types.StringType,
					MarkdownDescription: "For `source`: what opened the incident, any of `monitor`, `heartbeat`, `alert_rule`.",
				},
			},
		},
		"action": schema.StringAttribute{
			Computed: true,
			MarkdownDescription: "`hand_off` (to the policy named by `hand_off_policy_id`), `stop` (nobody else is " +
				"paged) or `run` (the policy named by `run_policy_id` runs, then this ladder goes on).",
		},
	}
}

func (d *policyDataSource) ConfigValidators(_ context.Context) []datasource.ConfigValidator {
	return []datasource.ConfigValidator{
		datasourcevalidator.ExactlyOneOf(path.MatchRoot("id"), path.MatchRoot("name")),
	}
}

func (d *policyDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = framework.ClientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *policyDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg policyDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var policy *EscalationPolicy
	if !cfg.ID.IsNull() {
		p, err := GetEscalationPolicy(ctx, d.client, cfg.ID.ValueString())
		if err != nil {
			if client.IsNotFound(err) {
				resp.Diagnostics.AddAttributeError(path.Root("id"), "Escalation policy not found",
					fmt.Sprintf("No escalation policy with ID %q exists in the organization.", cfg.ID.ValueString()))
				return
			}
			framework.AddAPIError(&resp.Diagnostics, "read escalation policy", err)
			return
		}
		policy = p
	} else {
		policy = d.findByName(ctx, cfg.Name.ValueString(), &resp.Diagnostics)
		if policy == nil {
			return
		}
	}

	steps, diags := flattenSteps(policy.OrderedSteps(), types.ListNull(stepObjectType))
	resp.Diagnostics.Append(diags...)
	usedBy, diags := types.ObjectValue(usedByAttrTypes, map[string]attr.Value{
		"monitors":    types.Int64Value(policy.UsedBy.Monitors),
		"heartbeats":  types.Int64Value(policy.UsedBy.Heartbeats),
		"alert_rules": types.Int64Value(policy.UsedBy.AlertRules),
	})
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &policyDataModel{
		ID:                 types.StringValue(policy.ID),
		Name:               types.StringValue(policy.Name),
		Description:        framework.StringPtr(policy.Description),
		Steps:              steps,
		RepeatCount:        types.Int64Value(policy.RepeatCount),
		RepeatDelayMinutes: types.Int64Value(policy.RepeatDelayMinutes),
		FallbackPolicyID:   framework.StringPtr(policy.FallbackPolicyID),
		UsedBy:             usedBy,
		CreatedAt:          types.StringValue(policy.CreatedAt),
		UpdatedAt:          types.StringValue(policy.UpdatedAt),
	})...)
}

// findByName returns the only policy named name, or nil with a diagnostic.
func (d *policyDataSource) findByName(ctx context.Context, name string, diags *diag.Diagnostics) *EscalationPolicy {
	policies, err := ListEscalationPolicies(ctx, d.client, name)
	if err != nil {
		framework.AddAPIError(diags, "list escalation policies", err)
		return nil
	}
	var matches []EscalationPolicy
	for _, p := range policies {
		if p.Name == name { // the API filters already; keep exact-match semantics regardless
			matches = append(matches, p)
		}
	}
	switch len(matches) {
	case 0:
		diags.AddAttributeError(path.Root("name"), "Escalation policy not found",
			fmt.Sprintf("No escalation policy is named %q.", name))
		return nil
	case 1:
		return &matches[0]
	default:
		ids := make([]string, 0, len(matches))
		for _, p := range matches {
			ids = append(ids, p.ID)
		}
		diags.AddAttributeError(path.Root("name"), "Several escalation policies match",
			fmt.Sprintf("%d escalation policies are named %q (IDs: %s). Names are not unique: look the policy up by id instead.",
				len(matches), name, strings.Join(ids, ", ")))
		return nil
	}
}
