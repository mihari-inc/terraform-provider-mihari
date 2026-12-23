package escalation

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/mihari-inc/terraform-provider-mihari/internal/client"
	"github.com/mihari-inc/terraform-provider-mihari/internal/framework"
)

var (
	_ resource.ResourceWithConfigure      = (*policyResource)(nil)
	_ resource.ResourceWithImportState    = (*policyResource)(nil)
	_ resource.ResourceWithValidateConfig = (*policyResource)(nil)
)

// NewEscalationPolicyResource returns the mihari_escalation_policy resource.
func NewEscalationPolicyResource() resource.Resource { return &policyResource{} }

type policyResource struct{ client *client.Client }

type policyModel struct {
	ID                 types.String `tfsdk:"id"`
	Name               types.String `tfsdk:"name"`
	Description        types.String `tfsdk:"description"`
	Steps              types.List   `tfsdk:"steps"`
	RepeatCount        types.Int64  `tfsdk:"repeat_count"`
	RepeatDelayMinutes types.Int64  `tfsdk:"repeat_delay_minutes"`
	FallbackPolicyID   types.String `tfsdk:"fallback_policy_id"`
	CreatedAt          types.String `tfsdk:"created_at"`
}

func (r *policyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_escalation_policy"
}

func (r *policyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages an escalation policy: the ladder of steps Mihari pages when a monitor, heartbeat or " +
			"telemetry alert rule attached to it (`escalation_policy_id`) fails.\n\n" +
			"The ladder runs step by step until someone acknowledges the incident; each step's `delay_minutes` " +
			"counts from the previous step. Routing is explicit: a step pages only the `methods` and `channel_ids` " +
			"it lists.\n\n" +
			"When the last step went unacknowledged, the steps run again from the first, `repeat_count` more " +
			"times, each pass `repeat_delay_minutes` after the last step. Then the policy falls back to " +
			"`fallback_policy_id`, if any, which runs its own steps, repeats and fallback. Then paging stops and the " +
			"incident stays open. By default the steps run once and there is no fallback.\n\n" +
			"A step either pages (`kind = \"page\"`, the default), tests a rule (`kind = \"rule\"`) or holds the " +
			"policy's runbook (`kind = \"runbook\"`). When the ladder reaches a rule step and its condition holds — " +
			"a weekly time window, the incident's severity, what opened the incident — the incident is handed to " +
			"another policy, another policy runs before the ladder goes on (a runbook for each kind of incident), " +
			"or paging stops. A runbook step holds the policy's runbook, the Markdown steps to " +
			"follow: it pages nobody, and the ladder goes on past it. A page step can run another " +
			"policy instead of paging anyone itself (`run_policy_id`): one runbook serves several ladders as a " +
			"policy of its own that a step of each runs.\n\n" +
			"**Plan and billing.** The Free plan allows one escalation policy; one that holds only its runbook step does not count. The `call` and `sms` methods require the " +
			"Platform plan, and every distinct responder a `call`/`sms` step can reach is billed per month (adding " +
			"them — especially with an `everyone` target — changes the invoice).\n\n" +
			"**Operational notes.** Applying a change while an incident is open changes the live paging (queued steps " +
			"are re-read by position). Destroying a policy detaches every monitor, heartbeat and alert rule using it " +
			"(they stop paging) and erases the paging history of past incidents. An open incident that another " +
			"policy handed off to it stops paging: the escalation that handed it off becomes `stopped`, and the " +
			"incident stays open. No attribute forces a replacement.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Escalation policy ID (UUID).",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "Name of the policy, 1 to 255 characters, without leading or trailing whitespace. " +
					"Names are not unique: the `mihari_escalation_policy` data source fails when a name matches several policies.",
				Validators: nameValidators(),
			},
			"description": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Free-text description, 1 to 2000 characters. Leave unset for none.",
				Validators:          []validator.String{stringvalidator.UTF8LengthBetween(1, maxDescLength)},
			},
			"steps": schema.ListNestedAttribute{
				Optional: true,
				MarkdownDescription: "Ordered escalation steps, at most 20. The position in the list is the step order: " +
					"inserting a step in the middle shows as an in-place change of every later step. Every update sends " +
					"(and replaces) all the steps. Leave unset for a policy that pages nobody.",
				Validators: []validator.List{
					listvalidator.SizeAtMost(maxSteps),
					listvalidator.NoNullValues(),
				},
				NestedObject: schema.NestedAttributeObject{Attributes: stepResourceAttributes()},
			},
			"repeat_count": schema.Int64Attribute{
				Optional: true,
				Computed: true,
				MarkdownDescription: "How many more times the steps run, from the first, while nobody acknowledges the " +
					"incident: 0 to 9. Each repeat pages every step again, starting `repeat_delay_minutes` after the " +
					"last step. The server defaults to `0`: the steps run once. Only managed when set: removing it from " +
					"the configuration keeps the current value, which the web UI may change; set `0` to stop repeating." +
					framework.UIOwnedNote,
				Validators: []validator.Int64{int64validator.Between(0, maxRepeats)},
			},
			"repeat_delay_minutes": schema.Int64Attribute{
				Optional: true,
				Computed: true,
				MarkdownDescription: "Minutes to wait after the last step before each repeat, and before falling " +
					"back to `fallback_policy_id`: 1 to 10080 (7 days). The first step's own `delay_minutes` then " +
					"counts again. Falling back does not wait when the last step reached nobody; a " +
					"repeat always waits. The server defaults to `10`. Only managed when set: removing it from the " +
					"configuration keeps the current value, which the web UI may change." + framework.UIOwnedNote,
				Validators: []validator.Int64{int64validator.Between(minRepeatDelayMinutes, maxDelayMinutes)},
			},
			"fallback_policy_id": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "ID of another escalation policy (`mihari_escalation_policy`) that takes the " +
					"incident over once every pass went unacknowledged: it runs its own steps, repeats and fallback. " +
					"Leave unset for none: removing it clears the fallback, and one set in the web UI shows as drift. " +
					"A policy cannot fall back to itself, nor to a policy that leads back to it through fallbacks or " +
					"steps that run a policy. An incident never runs one policy twice: a fallback that already ran for " +
					"it ends the escalation instead. Once that policy is deleted, the fallback is cleared, which shows " +
					"as drift.",
				Validators: []validator.String{uuidValidator()},
			},
			"created_at": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Creation time (RFC 3339).",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func stepResourceAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"kind": schema.StringAttribute{
			Optional: true,
			Computed: true,
			Default:  stringdefault.StaticString(StepKindPage),
			MarkdownDescription: "`page`: the step pages its `targets`, or runs the policy of `run_policy_id`. " +
				"`rule`: the step pages nobody; when the " +
				"ladder reaches it, it tests its `rule` and, if the condition holds, hands the incident to another " +
				"policy, runs another policy then goes on, or stops the escalation. A rule step needs a `rule` and " +
				"takes no `targets`, `methods`, `channel_ids` nor `uses_incident_severity`; it names a policy in " +
				"`hand_off_policy_id` or `run_policy_id` as its `rule.action` asks. `runbook`: the step holds the policy's " +
				"`runbook`; it pages nobody, and the ladder goes on past it. A " +
				"runbook step needs a `runbook` and takes nothing else but its `delay_minutes`; a policy has one at " +
				"most. Defaults to `page`.",
			Validators: []validator.String{stringvalidator.OneOf(StepKindPage, StepKindRule, StepKindRunbook)},
		},
		"delay_minutes": schema.Int64Attribute{
			Optional: true,
			Computed: true,
			Default:  int64default.StaticInt64(0),
			MarkdownDescription: "Minutes to wait after the previous step (for the first step: after the escalation " +
				"starts, when the incident opens or when it is handed off to this policy) before paging this step, " +
				"before testing its rule, or before reaching its runbook: delays add up along the " +
				"ladder. 0 to 10080 (7 days). Defaults to `0`.",
			Validators: []validator.Int64{int64validator.Between(0, maxDelayMinutes)},
		},
		"methods": schema.SetAttribute{
			ElementType: types.StringType,
			Optional:    true,
			Computed:    true,
			Default:     setdefault.StaticValue(types.SetValueMust(types.StringType, []attr.Value{})),
			MarkdownDescription: "How the step's targets are paged: any of `call`, `sms`, `email`, `push`. Defaults to " +
				"`[]`: the step pages no person (only its channels). `call` and `sms` require the Platform plan and " +
				"are billed per responder they can reach.",
			Validators: []validator.Set{
				setvalidator.NoNullValues(),
				setvalidator.ValueStringsAre(stringvalidator.OneOf(notificationMethods...)),
			},
		},
		"uses_incident_severity": schema.BoolAttribute{
			Optional: true,
			Computed: true,
			Default:  booldefault.StaticBool(false),
			MarkdownDescription: "When `true`, the step pages its targets with the methods of the incident's " +
				"severity (set from the monitor, heartbeat or alert rule that opened it, editable on the incident), " +
				"read when the step fires, and `methods` must be empty. Defaults to `false`: the step pages with its " +
				"own `methods`. A step that uses the incident's severity is billed for every paid method of the " +
				"organization's severities.",
		},
		"channel_ids": schema.SetAttribute{
			ElementType: types.StringType,
			Optional:    true,
			Computed:    true,
			Default:     setdefault.StaticValue(types.SetValueMust(types.StringType, []attr.Value{})),
			MarkdownDescription: "IDs of the notification channels (`mihari_notification_channel`) the step also posts " +
				"to. Defaults to `[]`: no channel (routing is explicit, there is no \"all channels\" fallback). A " +
				"deleted channel silently disappears from the step and shows as drift. Disabled channels stay listed " +
				"but are skipped.",
			Validators: []validator.Set{
				setvalidator.NoNullValues(),
				setvalidator.ValueStringsAre(uuidValidator()),
			},
		},
		"targets": schema.ListNestedAttribute{
			Optional: true,
			Computed: true,
			Default:  listdefault.StaticValue(types.ListValueMust(targetObjectType, []attr.Value{})),
			MarkdownDescription: "Who the step pages: 1 to 50 targets on a page step, none on a rule step, on a " +
				"runbook step or on a step that runs a policy. Recipients reached by several targets are paged once. " +
				"Defaults to `[]`: no target, which is what a rule step, a runbook step and a step that runs a policy " +
				"have.",
			Validators: []validator.List{
				listvalidator.SizeAtMost(maxTargets),
				listvalidator.NoNullValues(),
			},
			NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
				"type": schema.StringAttribute{
					Required: true,
					MarkdownDescription: "`user` (one member), `schedule` (whoever is on call in an on-call schedule), " +
						"`team` (the team's active owners, admins and responders) or `everyone` (every active owner, " +
						"admin and responder).",
					Validators: []validator.String{stringvalidator.OneOf(TargetUser, TargetSchedule, TargetTeam, TargetEveryone)},
				},
				"id": schema.StringAttribute{
					Optional: true,
					MarkdownDescription: "Required for `user`, `schedule` and `team`, must be unset for `everyone`. " +
						"For `user`: the member's **`user_id`** (from the `mihari_member` data source — not the " +
						"membership `id`). For `schedule`: the `mihari_on_call_schedule` ID. For `team`: the team ID " +
						"(**Copy team ID** in Settings › Organization › Teams). A member who leaves the organization, or a team that is " +
						"deleted, is removed from every step server-side, which shows as drift.",
					Validators: []validator.String{uuidValidator()},
				},
				"label": schema.StringAttribute{
					Computed: true,
					MarkdownDescription: "Display name resolved by the API when the policy is written: the member's " +
						"name (or email), the schedule name, the team name, or `Everyone on-call`. Shown as known after apply whenever " +
						"the policy changes.",
				},
			}},
		},
		"run_policy_id": schema.StringAttribute{
			Optional: true,
			MarkdownDescription: "ID of another escalation policy (`mihari_escalation_policy`) this page step runs " +
				"instead of paging: that policy's steps, repeats and fallback run, then this ladder goes on with its " +
				"next step. A step that runs a policy has no `targets`, `methods` nor `channel_ids`, and " +
				"`uses_incident_severity` stays `false`. On a rule step, the policy a `run` rule runs when its " +
				"condition holds: required when `rule.action` is `run`, must be unset otherwise; must be unset on a " +
				"runbook step. A policy cannot run itself, nor a policy that leads back to it. Once the policy it " +
				"runs is deleted, the step only waits its delay, and a matched rule runs nothing (the incident's timeline " +
				"says so) and the ladder goes on; either shows as drift.",
			Validators: []validator.String{uuidValidator()},
		},
		"rule": schema.SingleNestedAttribute{
			Optional: true,
			MarkdownDescription: "The rule of a rule step (`kind = \"rule\"`); must be unset on any other step. It is " +
				"tested each time the ladder reaches the step, on each repeat too: if `condition` holds, `action` runs " +
				"(a `run` rule runs its policy on each pass); otherwise the ladder goes on with the next step.",
			Attributes: ruleResourceAttributes(),
		},
		"hand_off_policy_id": schema.StringAttribute{
			Optional: true,
			MarkdownDescription: "ID of the escalation policy (`mihari_escalation_policy`) the rule hands the incident " +
				"to: another policy, never this one. Required when `rule.action` is `hand_off`, must be unset " +
				"otherwise. An incident never runs one policy twice: a hand-off to a policy that already ran for " +
				"the incident, or that has no step but its runbook step, is not made, and the ladder goes on. So " +
				"does it once that policy is deleted: the rule is left without a target, which shows as drift. Two " +
				"policies may hand off to each other, but not both by reference: Terraform refuses the cycle. " +
				"Reference one policy from the other, and give the way back as a literal ID, in a second apply when " +
				"that policy is new.",
			Validators: []validator.String{uuidValidator()},
		},
		"runbook": schema.StringAttribute{
			Optional: true,
			MarkdownDescription: "The runbook of a runbook step (`kind = \"runbook\"`), required there, must be unset on " +
				"any other step: the Markdown steps to follow, or a link to them, at most 5000 characters " +
				"and not blank. A line starting with `- [ ]` is a task. Every link and image must " +
				"be an absolute `http(s)` URL without credentials, or a `mailto:` address. The API does not store the " +
				"blank lines above the text nor the whitespace after it, so a heredoc's final newline is no diff; a " +
				"runbook edited in the web UI shows as drift.",
			Validators: []validator.String{stringvalidator.UTF8LengthAtMost(maxRunbookLength)},
		},
	}
}

func ruleResourceAttributes() map[string]schema.Attribute {
	timeOfDay := stringvalidator.RegexMatches(timeOfDayPattern, "must be a 24-hour time HH:MM, such as 08:00 or 20:30")
	return map[string]schema.Attribute{
		"condition": schema.SingleNestedAttribute{
			Required: true,
			MarkdownDescription: "What the rule tests when the ladder reaches the step. Set the attributes of its " +
				"`type` and leave the others unset.",
			Attributes: map[string]schema.Attribute{
				"type": schema.StringAttribute{
					Required: true,
					MarkdownDescription: "`time` (a weekly window: `timezone`, `days`, `from`, `to`), `severity` (the " +
						"incident's severity: `severity_ids`) or `source` (what opened the incident: `sources`).",
					Validators: []validator.String{stringvalidator.OneOf(conditionTypes...)},
				},
				"timezone": schema.StringAttribute{
					Optional: true,
					MarkdownDescription: "For `time`: the IANA time zone the window is read in, such as `Europe/Paris` " +
						"or `UTC`.",
					Validators: []validator.String{framework.TimezoneValidator()},
				},
				"days": schema.SetAttribute{
					ElementType: types.StringType,
					Optional:    true,
					MarkdownDescription: "For `time`: the days the window starts on, any of `MO`, `TU`, `WE`, `TH`, " +
						"`FR`, `SA`, `SU`.",
					Validators: []validator.Set{
						setvalidator.SizeAtLeast(1),
						setvalidator.NoNullValues(),
						setvalidator.ValueStringsAre(stringvalidator.OneOf(framework.Weekdays...)),
					},
				},
				"from": schema.StringAttribute{
					Optional:            true,
					MarkdownDescription: "For `time`: when the window starts on each of `days`, `HH:MM` (24-hour).",
					Validators:          []validator.String{timeOfDay},
				},
				"to": schema.StringAttribute{
					Optional: true,
					MarkdownDescription: "For `time`: when the window ends, `HH:MM` (24-hour). A `to` that is not after " +
						"`from` ends the next day (`20:00` to `08:00` is a night); equal times cover 24 hours.",
					Validators: []validator.String{timeOfDay},
				},
				"severity_ids": schema.SetAttribute{
					ElementType: types.StringType,
					Optional:    true,
					MarkdownDescription: "For `severity`: 1 to 20 IDs of severities of the organization (**Copy severity " +
						"ID** in On-call › Severities). The condition holds when the incident's severity (the " +
						"organization's default one when the incident has none) is one of them. A deleted severity " +
						"leaves the list server-side, which shows as drift; a condition left with none holds for " +
						"no incident.",
					Validators: []validator.Set{
						setvalidator.SizeBetween(1, maxListed),
						setvalidator.NoNullValues(),
						setvalidator.ValueStringsAre(uuidValidator()),
					},
				},
				"sources": schema.SetAttribute{
					ElementType: types.StringType,
					Optional:    true,
					MarkdownDescription: "For `source`: any of `monitor`, `heartbeat`, `alert_rule`. The condition holds " +
						"when one of them opened the incident.",
					Validators: []validator.Set{
						setvalidator.SizeAtLeast(1),
						setvalidator.NoNullValues(),
						setvalidator.ValueStringsAre(stringvalidator.OneOf(incidentSourceKinds...)),
					},
				},
			},
		},
		"action": schema.StringAttribute{
			Required: true,
			MarkdownDescription: "What happens when the condition holds. `hand_off`: the incident leaves this ladder " +
				"and the policy named by the step's `hand_off_policy_id` pages from its first step. `stop`: nobody " +
				"else is paged for this incident. `run`: the policy named by the step's `run_policy_id` runs (its " +
				"steps, repeats and fallback; a `Runbook: …` policy hands the incident its runbook), then this ladder " +
				"goes on with its next step: one ladder gives each kind of incident its own runbook.",
			Validators: []validator.String{stringvalidator.OneOf(ActionHandOff, ActionStop, ActionRun)},
		},
	}
}

// ValidateConfig enforces the step rules the API also enforces: the id of a
// target follows its type, and a step carries what its kind allows.
func (r *policyResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var steps types.List
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("steps"), &steps)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(validateSteps(steps)...)
}

func (r *policyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = framework.ClientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *policyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, config policyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body, diags := expandPolicy(ctx, plan, config)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	policy, err := CreateEscalationPolicy(ctx, r.client, body)
	if err != nil {
		framework.AddAPIError(&resp.Diagnostics, "create escalation policy", err)
		return
	}
	r.setState(ctx, plan.Steps, policy, &resp.State, &resp.Diagnostics)
}

func (r *policyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state policyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	policy, err := GetEscalationPolicy(ctx, r.client, state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		framework.AddAPIError(&resp.Diagnostics, "read escalation policy", err)
		return
	}
	r.setState(ctx, state.Steps, policy, &resp.State, &resp.Diagnostics)
}

func (r *policyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, config, state policyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body, diags := expandPolicy(ctx, plan, config)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	policy, err := UpdateEscalationPolicy(ctx, r.client, state.ID.ValueString(), body)
	if err != nil {
		framework.AddAPIError(&resp.Diagnostics, "update escalation policy", err)
		return
	}
	r.setState(ctx, plan.Steps, policy, &resp.State, &resp.Diagnostics)
}

func (r *policyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state policyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := DeleteEscalationPolicy(ctx, r.client, state.ID.ValueString()); err != nil && !client.IsNotFound(err) {
		framework.AddAPIError(&resp.Diagnostics, "delete escalation policy", err)
	}
}

func (r *policyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !uuidRE.MatchString(req.ID) {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("Expected the escalation policy ID (a lower-case UUID), got %q.", req.ID))
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// expandPolicy builds the request body of a create and of every update.
// Every step is sent, and the description and the fallback, null when unset
// (removing them clears them). The repeat count and delay are sent only when
// the configuration sets them: unset, the API applies its default on create
// and keeps the value it holds, which the web UI may have changed, on update.
// The configuration is known when the policy is written.
func expandPolicy(ctx context.Context, plan, config policyModel) (PolicyRequest, diag.Diagnostics) {
	diags := validateSteps(plan.Steps)
	if diags.HasError() {
		return PolicyRequest{}, diags
	}
	steps, d := expandSteps(ctx, plan.Steps)
	diags.Append(d...)
	return PolicyRequest{
		Name:               plan.Name.ValueString(),
		Description:        framework.NullableString(plan.Description),
		Steps:              steps,
		RepeatCount:        framework.OptInt64(config.RepeatCount),
		RepeatDelayMinutes: framework.OptInt64(config.RepeatDelayMinutes),
		FallbackPolicyID:   framework.NullableString(plan.FallbackPolicyID),
	}, diags
}

// stateSetter is the part of tfsdk.State used by setState.
type stateSetter interface {
	Set(ctx context.Context, val any) diag.Diagnostics
}

// setState writes the API answer to the state. priorSteps (plan or prior
// state) decides whether an empty ladder is stored as null or [].
func (r *policyResource) setState(ctx context.Context, priorSteps types.List, p *EscalationPolicy, st stateSetter, diags *diag.Diagnostics) {
	steps, d := stepsForState(priorSteps, p.OrderedSteps())
	diags.Append(d...)
	if diags.HasError() {
		return
	}
	diags.Append(st.Set(ctx, &policyModel{
		ID:                 types.StringValue(p.ID),
		Name:               types.StringValue(p.Name),
		Description:        framework.StringPtr(p.Description),
		Steps:              steps,
		RepeatCount:        types.Int64Value(p.RepeatCount),
		RepeatDelayMinutes: types.Int64Value(p.RepeatDelayMinutes),
		FallbackPolicyID:   framework.StringPtr(p.FallbackPolicyID),
		CreatedAt:          types.StringValue(p.CreatedAt),
	})...)
}
