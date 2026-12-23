package escalation

import (
	"context"
	"regexp"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/mihari-inc/terraform-provider-mihari/internal/framework"
)

// ── Terraform models ───────────────────────────────────────────────────────

type stepModel struct {
	Kind                 types.String `tfsdk:"kind"`
	DelayMinutes         types.Int64  `tfsdk:"delay_minutes"`
	Methods              types.Set    `tfsdk:"methods"`
	UsesIncidentSeverity types.Bool   `tfsdk:"uses_incident_severity"`
	ChannelIDs           types.Set    `tfsdk:"channel_ids"`
	Targets              types.List   `tfsdk:"targets"`
	RunPolicyID          types.String `tfsdk:"run_policy_id"`
	Rule                 types.Object `tfsdk:"rule"`
	HandOffPolicyID      types.String `tfsdk:"hand_off_policy_id"`
	Runbook              types.String `tfsdk:"runbook"`
}

type targetModel struct {
	Type  types.String `tfsdk:"type"`
	ID    types.String `tfsdk:"id"`
	Label types.String `tfsdk:"label"`
}

var targetAttrTypes = map[string]attr.Type{
	"type":  types.StringType,
	"id":    types.StringType,
	"label": types.StringType,
}

var targetObjectType = types.ObjectType{AttrTypes: targetAttrTypes}

var stepAttrTypes = map[string]attr.Type{
	"kind":                   types.StringType,
	"delay_minutes":          types.Int64Type,
	"methods":                types.SetType{ElemType: types.StringType},
	"uses_incident_severity": types.BoolType,
	"channel_ids":            types.SetType{ElemType: types.StringType},
	"targets":                types.ListType{ElemType: targetObjectType},
	"run_policy_id":          types.StringType,
	"rule":                   types.ObjectType{AttrTypes: ruleAttrTypes},
	"hand_off_policy_id":     types.StringType,
	"runbook":                types.StringType,
}

var stepObjectType = types.ObjectType{AttrTypes: stepAttrTypes}

// ── validators shared by the schemas ───────────────────────────────────────

// uuidRE matches the canonical, lower-case form the API answers (Postgres
// uuid columns). An upper-case id in the configuration would come back
// lower-cased and fail the apply with an inconsistent result.
var uuidRE = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// trimmedRE rejects leading/trailing whitespace: the API trims names, which
// would make the applied value differ from the configuration. (The empty
// string is left to the length validator.)
var trimmedRE = regexp.MustCompile(`^(?:\S(?:[\s\S]*\S)?)?$`)

func uuidValidator() validator.String {
	return stringvalidator.RegexMatches(uuidRE, "must be a UUID in lower-case canonical form")
}

func nameValidators() []validator.String {
	return []validator.String{
		stringvalidator.UTF8LengthBetween(1, maxNameLength),
		stringvalidator.RegexMatches(trimmedRE, "must not start or end with whitespace"),
	}
}

// ── API → Terraform ────────────────────────────────────────────────────────

// flattenSteps maps the API steps (position order) to the `steps` list.
// prior is the plan or the prior state (null for the data source): the
// runbook of a step keeps the spelling it has there when the API stored the
// same text (runbookState).
func flattenSteps(steps []Step, prior types.List) (types.List, diag.Diagnostics) {
	var diags diag.Diagnostics
	elems := make([]attr.Value, 0, len(steps))
	for index, s := range steps {
		targets, d := flattenTargets(s.Targets)
		diags.Append(d...)
		rule, d := flattenRule(s.Rule)
		diags.Append(d...)

		obj, d := types.ObjectValue(stepAttrTypes, map[string]attr.Value{
			"kind":                   types.StringValue(stepKind(s.Kind)),
			"delay_minutes":          types.Int64Value(s.DelayMinutes),
			"methods":                framework.StringSet(s.Methods),
			"uses_incident_severity": types.BoolValue(s.UsesIncidentSeverity),
			"channel_ids":            framework.StringSet(s.ChannelIDs),
			"targets":                targets,
			"run_policy_id":          framework.StringPtr(s.RunPolicyID),
			"rule":                   rule,
			"hand_off_policy_id":     framework.StringPtr(s.HandOffPolicyID),
			"runbook":                runbookState(priorRunbook(prior, index), s.Runbook),
		})
		diags.Append(d...)
		elems = append(elems, obj)
	}
	list, d := types.ListValue(stepObjectType, elems)
	diags.Append(d...)
	return list, diags
}

// flattenTargets maps the targets of a step, in the API's order ([] on a
// rule step, on a runbook step and on a step that runs a policy).
func flattenTargets(targets []Target) (types.List, diag.Diagnostics) {
	var diags diag.Diagnostics
	elems := make([]attr.Value, 0, len(targets))
	for _, t := range targets {
		obj, d := types.ObjectValue(targetAttrTypes, map[string]attr.Value{
			"type":  types.StringValue(t.Type),
			"id":    framework.StringPtr(t.ID),
			"label": types.StringValue(t.Label),
		})
		diags.Append(d...)
		elems = append(elems, obj)
	}
	list, d := types.ListValue(targetObjectType, elems)
	diags.Append(d...)
	return list, diags
}

// stepKind reads an unset kind as a page step: the schema default, and what
// a step without `kind` is to the API.
func stepKind(kind string) string {
	if kind == "" {
		return StepKindPage
	}
	return kind
}

// stepsForState keeps an unset `steps` null when the policy has no step, so
// a configuration without `steps` does not fight the API's `[]`.
func stepsForState(prior types.List, steps []Step) (types.List, diag.Diagnostics) {
	if len(steps) == 0 && prior.IsNull() {
		return types.ListNull(stepObjectType), nil
	}
	return flattenSteps(steps, prior)
}

// ── Terraform → API ────────────────────────────────────────────────────────

// incompleteValue is why a step or target must be known when it is decoded.
const incompleteValue = "The value is null or not known yet; it must be known when the escalation policy is written."

// expandSteps builds the full step list sent on create and on every update.
// A null `steps` is sent as [] (the policy has no step).
func expandSteps(ctx context.Context, steps types.List) ([]StepInput, diag.Diagnostics) {
	var diags diag.Diagnostics
	out := []StepInput{}
	if steps.IsNull() || steps.IsUnknown() {
		return out, diags
	}
	for i, elem := range steps.Elements() {
		at := path.Root("steps").AtListIndex(i)
		var step stepModel
		diags.Append(framework.ObjectAs(ctx, elem, &step, at, incompleteValue)...)
		if diags.HasError() {
			return nil, diags
		}
		rule, d := expandRule(ctx, step.Rule, at.AtName("rule"))
		diags.Append(d...)
		if diags.HasError() {
			return nil, diags
		}
		in := StepInput{
			Kind:         stepKind(step.Kind.ValueString()), // null/unknown → page, the schema default
			DelayMinutes: step.DelayMinutes.ValueInt64(),    // null/unknown → 0, the schema default
			Methods:      framework.InOrder(setStrings(ctx, step.Methods, &diags), notificationMethods),
			// null/unknown → false, the schema default.
			UsesIncidentSeverity: step.UsesIncidentSeverity.ValueBool(),
			ChannelIDs:           sortedStrings(setStrings(ctx, step.ChannelIDs, &diags)),
			Targets:              []TargetInput{},
			Rule:                 rule,
		}
		if id := step.RunPolicyID; framework.Known(id) {
			in.RunPolicyID = id.ValueStringPointer()
		}
		if id := step.HandOffPolicyID; framework.Known(id) {
			in.HandOffPolicyID = id.ValueStringPointer()
		}
		if runbook := step.Runbook; framework.Known(runbook) {
			in.Runbook = runbook.ValueStringPointer()
		}
		// A rule step, a runbook step, or a step that runs a policy, has no
		// target: null/unknown → [].
		for j, telem := range step.Targets.Elements() {
			var target targetModel
			diags.Append(framework.ObjectAs(ctx, telem, &target, at.AtName("targets").AtListIndex(j), incompleteValue)...)
			if diags.HasError() {
				return nil, diags
			}
			in.Targets = append(in.Targets, expandTarget(target))
		}
		out = append(out, in)
	}
	return out, diags
}

func expandTarget(t targetModel) TargetInput {
	in := TargetInput{Type: t.Type.ValueString()}
	if in.Type != TargetEveryone && framework.Known(t.ID) {
		id := t.ID.ValueString()
		in.ID = &id
	}
	return in
}

// setStrings returns the elements of a string set ([] when null or unknown).
func setStrings(ctx context.Context, s types.Set, diags *diag.Diagnostics) []string {
	out := []string{}
	if s.IsNull() || s.IsUnknown() {
		return out
	}
	diags.Append(s.ElementsAs(ctx, &out, false)...)
	return out
}

// sortedStrings returns a sorted copy, never nil (sent as [], not null).
func sortedStrings(values []string) []string {
	out := append([]string{}, values...)
	sort.Strings(out)
	return out
}
