package escalation

import (
	"context"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/mihari-inc/terraform-provider-mihari/internal/framework"
)

// ── Terraform models ───────────────────────────────────────────────────────

// ruleModel is the `rule` of a rule step.
type ruleModel struct {
	Condition types.Object `tfsdk:"condition"`
	Action    types.String `tfsdk:"action"`
}

// conditionModel is the `condition` of a rule: the attributes of its type
// are set, the others are null.
type conditionModel struct {
	Type        types.String `tfsdk:"type"`
	Timezone    types.String `tfsdk:"timezone"`
	Days        types.Set    `tfsdk:"days"`
	From        types.String `tfsdk:"from"`
	To          types.String `tfsdk:"to"`
	SeverityIDs types.Set    `tfsdk:"severity_ids"`
	Sources     types.Set    `tfsdk:"sources"`
}

var conditionAttrTypes = map[string]attr.Type{
	"type":         types.StringType,
	"timezone":     types.StringType,
	"days":         types.SetType{ElemType: types.StringType},
	"from":         types.StringType,
	"to":           types.StringType,
	"severity_ids": types.SetType{ElemType: types.StringType},
	"sources":      types.SetType{ElemType: types.StringType},
}

var ruleAttrTypes = map[string]attr.Type{
	"condition": types.ObjectType{AttrTypes: conditionAttrTypes},
	"action":    types.StringType,
}

// timeOfDayPattern matches the 24-hour `HH:MM` times of a time condition.
var timeOfDayPattern = regexp.MustCompile(`^([01]\d|2[0-3]):([0-5]\d)$`)

// ── API → Terraform ────────────────────────────────────────────────────────

// flattenRule maps the rule of a step, null on a page step. The attributes
// of the condition's type are known: a list the API answers empty — the
// severities of a condition, once they are all deleted — is an empty set,
// which the configuration shows as drift. The attributes of the other types
// are null, as an unset attribute is in the configuration.
func flattenRule(rule *Rule) (types.Object, diag.Diagnostics) {
	if rule == nil {
		return types.ObjectNull(ruleAttrTypes), nil
	}
	condition := rule.Condition
	attributes := map[string]attr.Value{
		"type":         types.StringValue(condition.Type),
		"timezone":     types.StringNull(),
		"days":         types.SetNull(types.StringType),
		"from":         types.StringNull(),
		"to":           types.StringNull(),
		"severity_ids": types.SetNull(types.StringType),
		"sources":      types.SetNull(types.StringType),
	}
	switch condition.Type {
	case ConditionTime:
		attributes["timezone"] = types.StringValue(condition.Timezone)
		attributes["days"] = framework.StringSet(condition.Days)
		attributes["from"] = types.StringValue(condition.From)
		attributes["to"] = types.StringValue(condition.To)
	case ConditionSeverity:
		attributes["severity_ids"] = framework.StringSet(condition.SeverityIDs)
	case ConditionSource:
		attributes["sources"] = framework.StringSet(condition.Sources)
	}
	conditionObject, diags := types.ObjectValue(conditionAttrTypes, attributes)
	ruleObject, ruleDiags := types.ObjectValue(ruleAttrTypes, map[string]attr.Value{
		"condition": conditionObject,
		"action":    types.StringValue(rule.Action),
	})
	diags.Append(ruleDiags...)
	return ruleObject, diags
}

// ── Terraform → API ────────────────────────────────────────────────────────

// expandRule builds the rule of a rule step, nil on a page step (`rule`
// unset). The condition carries only the keys of its type, each list in the
// API's canonical order.
func expandRule(ctx context.Context, rule types.Object, at path.Path) (*Rule, diag.Diagnostics) {
	var diags diag.Diagnostics
	if rule.IsNull() {
		return nil, diags
	}
	var model ruleModel
	diags.Append(framework.ObjectAs(ctx, rule, &model, at, incompleteValue)...)
	if diags.HasError() {
		return nil, diags
	}
	var configured conditionModel
	diags.Append(framework.ObjectAs(ctx, model.Condition, &configured, at.AtName("condition"), incompleteValue)...)
	if diags.HasError() {
		return nil, diags
	}

	condition := RuleCondition{Type: configured.Type.ValueString()}
	switch condition.Type {
	case ConditionTime:
		condition.Timezone = configured.Timezone.ValueString()
		condition.Days = framework.InOrder(setStrings(ctx, configured.Days, &diags), framework.Weekdays)
		condition.From = configured.From.ValueString()
		condition.To = configured.To.ValueString()
	case ConditionSeverity:
		condition.SeverityIDs = sortedStrings(setStrings(ctx, configured.SeverityIDs, &diags))
	case ConditionSource:
		condition.Sources = framework.InOrder(setStrings(ctx, configured.Sources, &diags), incidentSourceKinds)
	}
	return &Rule{Condition: condition, Action: model.Action.ValueString()}, diags
}
