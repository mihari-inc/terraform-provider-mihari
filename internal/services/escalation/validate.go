package escalation

import (
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/mihari-inc/terraform-provider-mihari/internal/framework"
)

// validateSteps checks the rules of the ladder that span several attributes,
// which the API also enforces: on each step, the id of every target, then
// what a step of its kind may carry; then that the ladder has one runbook
// step at most. An unset kind is a page step (the schema default); a kind the
// schema refuses is left to it. Unknown values (plan time) are skipped; the
// check runs again on the plan at apply time, when every value is known,
// before anything is sent to the API.
func validateSteps(steps types.List) diag.Diagnostics {
	var diags diag.Diagnostics
	if !framework.Known(steps) {
		return diags
	}
	var runbookSteps []int
	for index, element := range steps.Elements() {
		step, ok := element.(types.Object)
		if !ok || !framework.Known(step) {
			continue
		}
		attributes := step.Attributes()
		at := path.Root("steps").AtListIndex(index)
		diags.Append(validateTargetIDs(attributes, at)...)

		kind, _ := attributes["kind"].(types.String)
		if kind.IsUnknown() {
			continue
		}
		switch stepKind(kind.ValueString()) {
		case StepKindPage:
			diags.Append(validatePageStep(attributes, at)...)
		case StepKindRule:
			diags.Append(validateRuleStep(attributes, at)...)
		case StepKindRunbook:
			diags.Append(validateRunbookStep(attributes, at)...)
			runbookSteps = append(runbookSteps, index)
		}
	}
	diags.Append(extraRunbookSteps(runbookSteps)...)
	return diags
}

// validateTargetIDs checks the id of every target of a step against the
// target's type: required for `user`/`schedule`/`team`, forbidden for
// `everyone`.
func validateTargetIDs(attributes map[string]attr.Value, at path.Path) diag.Diagnostics {
	var diags diag.Diagnostics
	targets, ok := attributes["targets"].(types.List)
	if !ok || !framework.Known(targets) {
		return diags
	}
	for index, element := range targets.Elements() {
		target, ok := element.(types.Object)
		if !ok || !framework.Known(target) {
			continue
		}
		targetAttributes := target.Attributes()
		targetType, _ := targetAttributes["type"].(types.String)
		id, _ := targetAttributes["id"].(types.String)
		if !framework.Known(targetType) {
			continue
		}
		idPath := at.AtName("targets").AtListIndex(index).AtName("id")
		switch targetType.ValueString() {
		case TargetUser, TargetSchedule, TargetTeam:
			if id.IsNull() {
				diags.AddAttributeError(idPath, "Missing target id", fmt.Sprintf(
					"A %q target needs an id: the member's user_id (data source mihari_member) for \"user\", "+
						"the on-call schedule ID for \"schedule\", the team ID for \"team\".", targetType.ValueString()))
			}
		case TargetEveryone:
			if framework.Known(id) {
				diags.AddAttributeError(idPath, "Unexpected target id",
					"An \"everyone\" target pages every active owner, admin and responder: remove its id.")
			}
		}
	}
	return diags
}

// validatePageStep: a page step pages at least one target (the schema caps
// the list), or runs a policy and pages nobody itself, and carries no rule
// nor runbook.
func validatePageStep(attributes map[string]attr.Value, at path.Path) diag.Diagnostics {
	var diags diag.Diagnostics
	runPolicy, _ := attributes["run_policy_id"].(types.String)
	switch {
	case framework.Known(runPolicy):
		diags.Append(validateRunStep(attributes, at)...)
	case runPolicy.IsUnknown():
		// Whether the step runs a policy is known at apply time.
	default:
		if targets, _ := attributes["targets"].(types.List); !targets.IsUnknown() && len(targets.Elements()) == 0 {
			diags.AddAttributeError(at.AtName("targets"), "Missing targets", fmt.Sprintf(
				"A page step pages 1 to %d targets, or runs another policy (run_policy_id). A step that tests a rule "+
					"instead of paging is a rule step: set kind = \"rule\". A step that holds the policy's runbook is a "+
					"runbook step: set kind = \"runbook\".", maxTargets))
		}
	}
	if rule, _ := attributes["rule"].(types.Object); framework.Known(rule) {
		diags.AddAttributeError(at.AtName("rule"), "Unexpected rule",
			"Only a rule step carries a rule: set kind = \"rule\" on this step, or remove its rule.")
	}
	if id, _ := attributes["hand_off_policy_id"].(types.String); framework.Known(id) {
		diags.AddAttributeError(at.AtName("hand_off_policy_id"), "Unexpected hand_off_policy_id",
			"Only a rule step whose rule hands off sets hand_off_policy_id: remove it from this page step.")
	}
	diags.Append(unexpectedRunbook(attributes, at, StepKindPage)...)
	return diags
}

// pagingAttributes tells, for each paging attribute, whether a step sets it:
// what a step that runs a policy, a rule step and a runbook step leave unset.
func pagingAttributes(attributes map[string]attr.Value) map[string]bool {
	targets, _ := attributes["targets"].(types.List)
	methods, _ := attributes["methods"].(types.Set)
	channels, _ := attributes["channel_ids"].(types.Set)
	onSeverity, _ := attributes["uses_incident_severity"].(types.Bool)
	return map[string]bool{
		"targets":                len(targets.Elements()) > 0,
		"methods":                len(methods.Elements()) > 0,
		"channel_ids":            len(channels.Elements()) > 0,
		"uses_incident_severity": onSeverity.ValueBool(),
	}
}

// unpagedOrder is the order of a rule or runbook step's paging attributes in
// the API's errors.
var unpagedOrder = []string{"targets", "methods", "channel_ids", "uses_incident_severity"}

// runStepUnpaged is why a step that runs a policy leaves each paging
// attribute unset, in the order of its API errors.
var runStepUnpaged = []struct{ name, why string }{
	{"targets", "pages no target"},
	{"methods", "has no method"},
	{"uses_incident_severity", "does not page with a severity"},
	{"channel_ids", "posts to no channel"},
}

// validateRunStep: a page step that runs a policy (ADR 0036) pages nobody
// itself: no target, no method, no severity to page with, no channel.
func validateRunStep(attributes map[string]attr.Value, at path.Path) diag.Diagnostics {
	var diags diag.Diagnostics
	set := pagingAttributes(attributes)
	for _, attribute := range runStepUnpaged {
		if set[attribute.name] {
			diags.AddAttributeError(at.AtName(attribute.name), "Unexpected "+attribute.name, fmt.Sprintf(
				"A step that runs a policy %s: remove %s, or remove run_policy_id to page from this step.",
				attribute.why, attribute.name))
		}
	}
	return diags
}

// validateRuleStep: a rule step pages nobody, holds no runbook and carries a
// rule, whose action decides which policy the step names: the one it hands
// off to (`hand_off`), the one it runs (`run`, ADR 0058), or none (`stop`).
func validateRuleStep(attributes map[string]attr.Value, at path.Path) diag.Diagnostics {
	var diags diag.Diagnostics
	set := pagingAttributes(attributes)
	for _, name := range unpagedOrder {
		if !set[name] {
			continue
		}
		diags.AddAttributeError(at.AtName(name), "Unexpected "+name, fmt.Sprintf(
			"A rule step pages nobody: remove %s, or make this a page step (kind = \"page\").", name))
	}
	diags.Append(unexpectedRunbook(attributes, at, StepKindRule)...)

	rule, _ := attributes["rule"].(types.Object)
	if rule.IsUnknown() {
		return diags
	}
	if rule.IsNull() {
		diags.AddAttributeError(at.AtName("rule"), "Missing rule",
			"A rule step needs a rule: the condition it tests and the action taken when the condition holds.")
		return diags
	}
	ruleAttributes := rule.Attributes()
	if condition, _ := ruleAttributes["condition"].(types.Object); framework.Known(condition) {
		diags.Append(validateCondition(condition.Attributes(), at.AtName("rule").AtName("condition"))...)
	}

	action, _ := ruleAttributes["action"].(types.String)
	diags.Append(ruleTargetDiagnostics(attributes, at, action.ValueString())...) // "" when null or unknown
	return diags
}

// ruleActionWords is what a rule of each action does, in a diagnostic.
var ruleActionWords = map[string]string{
	ActionHandOff: "hands off",
	ActionRun:     "runs a policy",
	ActionStop:    "stops the escalation",
}

// ruleTargetDiagnostics: `hand_off` names its hand_off_policy_id, `run` its
// run_policy_id (ADR 0058), each required there and unset otherwise; `stop`
// names none (the API's rule).
func ruleTargetDiagnostics(attributes map[string]attr.Value, at path.Path, action string) diag.Diagnostics {
	var diags diag.Diagnostics
	does, known := ruleActionWords[action]
	if !known {
		return diags // not known yet, or refused by the schema's validator
	}
	for _, named := range []struct{ attribute, action, policy string }{
		{"hand_off_policy_id", ActionHandOff, "the escalation policy that takes the incident over"},
		{"run_policy_id", ActionRun, "the escalation policy it runs before its ladder goes on"},
	} {
		id, _ := attributes[named.attribute].(types.String)
		switch {
		case action == named.action && id.IsNull():
			diags.AddAttributeError(at.AtName(named.attribute), "Missing "+named.attribute, fmt.Sprintf(
				"A rule that %s names %s: set %s to the id of another mihari_escalation_policy.",
				does, named.policy, named.attribute))
		case action != named.action && framework.Known(id):
			diags.AddAttributeError(at.AtName(named.attribute), "Unexpected "+named.attribute, fmt.Sprintf(
				"A rule that %s does not use %s: remove it, or set rule.action to %q.",
				does, named.attribute, named.action))
		}
	}
	return diags
}

// conditionAttributes lists the condition types and the attributes of each,
// in the order the schema and the diagnostics name them.
var conditionAttributes = []struct {
	conditionType string
	names         []string
}{
	{ConditionTime, []string{"timezone", "days", "from", "to"}},
	{ConditionSeverity, []string{"severity_ids"}},
	{ConditionSource, []string{"sources"}},
}

// conditionTypes are the types a condition may have: those of
// conditionAttributes.
var conditionTypes = func() []string {
	listed := make([]string, 0, len(conditionAttributes))
	for _, group := range conditionAttributes {
		listed = append(listed, group.conditionType)
	}
	return listed
}()

// validateCondition: a condition sets every attribute of its type and none
// of the other types. The time zone of a window is checked here as well as
// by the schema, which does not see a value that was unknown when the
// configuration was validated.
func validateCondition(attributes map[string]attr.Value, at path.Path) diag.Diagnostics {
	var diags diag.Diagnostics
	configured, _ := attributes["type"].(types.String)
	conditionType := configured.ValueString()
	if !slices.Contains(conditionTypes, conditionType) {
		return diags // null, unknown, or refused by the schema
	}
	for _, group := range conditionAttributes {
		for _, name := range group.names {
			value := attributes[name]
			if value == nil {
				continue
			}
			switch {
			case group.conditionType == conditionType && value.IsNull():
				diags.AddAttributeError(at.AtName(name), "Missing "+name, fmt.Sprintf(
					"A %q condition needs %s.", group.conditionType, strings.Join(group.names, ", ")))
			case group.conditionType != conditionType && framework.Known(value):
				diags.AddAttributeError(at.AtName(name), "Unexpected "+name, fmt.Sprintf(
					"%s belongs to a %q condition: remove it from this %q condition.", name, group.conditionType, conditionType))
			}
		}
	}
	if zone, _ := attributes["timezone"].(types.String); conditionType == ConditionTime {
		diags.Append(framework.ValidateTimezone(at.AtName("timezone"), zone)...)
	}
	return diags
}
