package escalation

import (
	"context"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/mihari-inc/terraform-provider-mihari/internal/framework"
)

func nightCondition() types.Object {
	return conditionValue(map[string]attr.Value{
		"type":     types.StringValue(ConditionTime),
		"timezone": types.StringValue("Europe/Paris"),
		"days":     framework.StringSet([]string{"MO", "TU"}),
		"from":     types.StringValue("20:00"),
		"to":       types.StringValue("08:00"),
	})
}

// nightWith is nightCondition with some attributes replaced.
func nightWith(set map[string]attr.Value) types.Object {
	attributes := maps.Clone(nightCondition().Attributes())
	maps.Copy(attributes, set)
	return types.ObjectValueMust(conditionAttrTypes, attributes)
}

func severityCondition() types.Object {
	return conditionValue(map[string]attr.Value{
		"type": types.StringValue(ConditionSeverity), "severity_ids": framework.StringSet([]string{testSeverityID}),
	})
}

func sourceCondition() types.Object {
	return conditionValue(map[string]attr.Value{
		"type": types.StringValue(ConditionSource), "sources": framework.StringSet([]string{"heartbeat"}),
	})
}

// ruleConfig is a rule step that stops on condition, with more attributes set.
func ruleConfig(condition attr.Value, more map[string]attr.Value) types.List {
	return ruleStepConfig(condition, ActionStop, more)
}

// ruleStepConfig is a rule step whose rule takes action when condition
// holds, plus the attributes of more.
func ruleStepConfig(condition attr.Value, action string, more map[string]attr.Value) types.List {
	attributes := map[string]attr.Value{
		"kind": types.StringValue(StepKindRule),
		"rule": ruleValue(condition, action),
	}
	maps.Copy(attributes, more)
	return configStep(attributes)
}

func everyone() types.List {
	return types.ListValueMust(targetObjectType, []attr.Value{target(TargetEveryone, types.StringNull())})
}

func TestValidateSteps_pageStep(t *testing.T) {
	noTargets := types.ListValueMust(targetObjectType, []attr.Value{})
	cases := []struct {
		name  string
		steps types.List
		want  []string
	}{
		{"targets", configStep(map[string]attr.Value{"targets": everyone()}), nil},
		{"explicit kind", configStep(map[string]attr.Value{"kind": types.StringValue(StepKindPage), "targets": everyone()}), nil},
		{"no targets", configStep(nil), []string{"Missing targets"}},
		{"empty targets", configStep(map[string]attr.Value{"targets": noTargets}), []string{"Missing targets"}},
		{"targets not known yet", configStep(map[string]attr.Value{"targets": types.ListUnknown(targetObjectType)}), nil},
		{"a rule", configStep(map[string]attr.Value{"targets": everyone(), "rule": ruleValue(sourceCondition(), ActionStop)}),
			[]string{"Unexpected rule"}},
		{"a rule not known yet", configStep(map[string]attr.Value{"targets": everyone(), "rule": types.ObjectUnknown(ruleAttrTypes)}), nil},
		{"a hand-off", configStep(map[string]attr.Value{"targets": everyone(), "hand_off_policy_id": types.StringValue(testNightID)}),
			[]string{"Unexpected hand_off_policy_id"}},
		{"a hand-off not known yet", configStep(map[string]attr.Value{"targets": everyone(), "hand_off_policy_id": types.StringUnknown()}), nil},
		{"a rule and no target", configStep(map[string]attr.Value{
			"rule": ruleValue(sourceCondition(), ActionHandOff), "hand_off_policy_id": types.StringValue(testNightID)}),
			[]string{"Missing targets", "Unexpected rule", "Unexpected hand_off_policy_id"}},
		{"kind not known yet", configStep(map[string]attr.Value{"kind": types.StringUnknown()}), nil},

		// A page step that runs a policy (ADR 0036) pages nobody itself.
		{"runs a policy", configStep(map[string]attr.Value{"run_policy_id": types.StringValue(testNightID)}), nil},
		{"runs a policy, with the defaults of the plan", configStep(map[string]attr.Value{
			"run_policy_id": types.StringValue(testNightID), "targets": noTargets, "methods": framework.StringSet([]string{}),
			"channel_ids": framework.StringSet([]string{}), "uses_incident_severity": types.BoolValue(false)}), nil},
		{"runs a policy not known yet", configStep(map[string]attr.Value{"run_policy_id": types.StringUnknown()}), nil},
		{"runs a policy and pages", configStep(map[string]attr.Value{
			"run_policy_id": types.StringValue(testNightID), "targets": everyone(), "methods": framework.StringSet([]string{"email"}),
			"uses_incident_severity": types.BoolValue(true), "channel_ids": framework.StringSet([]string{testUserID})}),
			[]string{"Unexpected targets", "Unexpected methods", "Unexpected uses_incident_severity", "Unexpected channel_ids"}},
		{"runs a policy with a rule", configStep(map[string]attr.Value{
			"run_policy_id": types.StringValue(testNightID), "rule": ruleValue(sourceCondition(), ActionStop)}),
			[]string{"Unexpected rule"}},

		// Only a runbook step holds a runbook (ADR 0047), an empty one included.
		{"a runbook", configStep(map[string]attr.Value{"targets": everyone(), "runbook": types.StringValue("- [ ] x")}),
			[]string{"Unexpected runbook"}},
		{"an empty runbook", configStep(map[string]attr.Value{"targets": everyone(), "runbook": types.StringValue("")}),
			[]string{"Unexpected runbook"}},
		{"a runbook not known yet", configStep(map[string]attr.Value{"targets": everyone(), "runbook": types.StringUnknown()}), nil},
		{"runs a policy with a runbook", configStep(map[string]attr.Value{
			"run_policy_id": types.StringValue(testNightID), "runbook": types.StringValue("- [ ] x")}),
			[]string{"Unexpected runbook"}},
		{"a runbook and no target", configStep(map[string]attr.Value{"runbook": types.StringValue("- [ ] x")}),
			[]string{"Missing targets", "Unexpected runbook"}},
		{"a kind the schema refuses", configStep(map[string]attr.Value{"kind": types.StringValue("branch")}), nil},
		{"no steps", types.ListNull(stepObjectType), nil},
		{"unknown steps", types.ListUnknown(stepObjectType), nil},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			assertSummaries(t, validateSteps(testCase.steps), testCase.want)
		})
	}
}

func TestValidateSteps_ruleStep(t *testing.T) {
	handsOff := func(id types.String) types.List {
		return ruleStepConfig(nightCondition(), ActionHandOff, map[string]attr.Value{"hand_off_policy_id": id})
	}
	// A run rule names the policy it runs in run_policy_id (ADR 0058).
	runs := func(id types.String) types.List {
		return ruleStepConfig(nightCondition(), ActionRun, map[string]attr.Value{"run_policy_id": id})
	}
	// What the plan holds at apply time: the defaults of the attributes a
	// rule step leaves unset.
	planned := map[string]attr.Value{
		"delay_minutes":          types.Int64Value(0),
		"methods":                framework.StringSet([]string{}),
		"uses_incident_severity": types.BoolValue(false),
		"channel_ids":            framework.StringSet([]string{}),
		"targets":                types.ListValueMust(targetObjectType, []attr.Value{}),
	}
	paging := map[string]attr.Value{
		"targets":                everyone(),
		"methods":                framework.StringSet([]string{"email"}),
		"channel_ids":            framework.StringSet([]string{testUserID}),
		"uses_incident_severity": types.BoolValue(true),
	}
	cases := []struct {
		name  string
		steps types.List
		want  []string
	}{
		{"time window that stops", ruleConfig(nightCondition(), nil), nil},
		{"severities", ruleConfig(severityCondition(), nil), nil},
		{"sources", ruleConfig(sourceCondition(), nil), nil},
		{"with the defaults of the plan", ruleConfig(nightCondition(), planned), nil},
		{"hand-off", handsOff(types.StringValue(testNightID)), nil},
		{"hand-off to a policy not known yet", handsOff(types.StringUnknown()), nil},
		{"hand-off without a policy", handsOff(types.StringNull()), []string{"Missing hand_off_policy_id"}},
		{"stop with a policy", ruleConfig(nightCondition(), map[string]attr.Value{"hand_off_policy_id": types.StringValue(testNightID)}),
			[]string{"Unexpected hand_off_policy_id"}},
		{"stop with a policy not known yet", ruleConfig(nightCondition(), map[string]attr.Value{"hand_off_policy_id": types.StringUnknown()}), nil},
		{"run", runs(types.StringValue(testNightID)), nil},
		{"run of a policy not known yet", runs(types.StringUnknown()), nil},
		{"run without a policy", runs(types.StringNull()), []string{"Missing run_policy_id"}},
		{"run with a hand-off", ruleStepConfig(nightCondition(), ActionRun, map[string]attr.Value{
			"run_policy_id": types.StringValue(testNightID), "hand_off_policy_id": types.StringValue(testNightID),
		}), []string{"Unexpected hand_off_policy_id"}},
		{"hand-off with a policy to run", ruleStepConfig(nightCondition(), ActionHandOff, map[string]attr.Value{
			"hand_off_policy_id": types.StringValue(testNightID), "run_policy_id": types.StringValue(testNightID),
		}), []string{"Unexpected run_policy_id"}},
		{"action not known yet", configStep(map[string]attr.Value{
			"kind": types.StringValue(StepKindRule),
			"rule": types.ObjectValueMust(ruleAttrTypes, map[string]attr.Value{"condition": nightCondition(), "action": types.StringUnknown()}),
		}), nil},

		{"no rule", configStep(map[string]attr.Value{"kind": types.StringValue(StepKindRule)}), []string{"Missing rule"}},
		{"rule not known yet", configStep(map[string]attr.Value{
			"kind": types.StringValue(StepKindRule), "rule": types.ObjectUnknown(ruleAttrTypes)}), nil},
		{"everything a page step has", ruleConfig(nightCondition(), paging),
			[]string{"Unexpected targets", "Unexpected methods", "Unexpected channel_ids", "Unexpected uses_incident_severity"}},
		{"targets", ruleConfig(nightCondition(), map[string]attr.Value{"targets": everyone()}), []string{"Unexpected targets"}},
		// A rule that does not run a policy (ruleConfig stops) names none in
		// run_policy_id (ADR 0058).
		{"stop with a policy to run", ruleConfig(nightCondition(), map[string]attr.Value{"run_policy_id": types.StringValue(testNightID)}),
			[]string{"Unexpected run_policy_id"}},
		{"stop with a policy to run not known yet", ruleConfig(nightCondition(), map[string]attr.Value{"run_policy_id": types.StringUnknown()}), nil},
		{"no rule and targets", configStep(map[string]attr.Value{"kind": types.StringValue(StepKindRule), "targets": everyone()}),
			[]string{"Unexpected targets", "Missing rule"}},
		// Nor holds a runbook: a runbook step does.
		{"a runbook", ruleConfig(nightCondition(), map[string]attr.Value{"runbook": types.StringValue("- [ ] x")}),
			[]string{"Unexpected runbook"}},
		{"a runbook not known yet", ruleConfig(nightCondition(), map[string]attr.Value{"runbook": types.StringUnknown()}), nil},
		{"no rule and a runbook", configStep(map[string]attr.Value{
			"kind": types.StringValue(StepKindRule), "runbook": types.StringValue("- [ ] x")}),
			[]string{"Unexpected runbook", "Missing rule"}},

		{"time without its attributes", ruleConfig(conditionValue(map[string]attr.Value{"type": types.StringValue(ConditionTime)}), nil),
			[]string{"Missing timezone", "Missing days", "Missing from", "Missing to"}},
		{"time without a zone", ruleConfig(nightWith(map[string]attr.Value{"timezone": types.StringNull()}), nil),
			[]string{"Missing timezone"}},
		{"time with attributes not known yet", ruleConfig(nightWith(map[string]attr.Value{
			"timezone": types.StringUnknown(), "days": types.SetUnknown(types.StringType)}), nil), nil},
		{"time with severities and sources", ruleConfig(nightWith(map[string]attr.Value{
			"severity_ids": framework.StringSet([]string{testSeverityID}), "sources": framework.StringSet([]string{"monitor"})}), nil),
			[]string{"Unexpected severity_ids", "Unexpected sources"}},
		{"time with severities not known yet", ruleConfig(nightWith(map[string]attr.Value{
			"severity_ids": types.SetUnknown(types.StringType)}), nil), nil},
		{"a city is not a zone", ruleConfig(nightWith(map[string]attr.Value{"timezone": types.StringValue("Paris")}), nil),
			[]string{"Invalid timezone"}},
		{"a file of the zone database that is not a zone", ruleConfig(nightWith(map[string]attr.Value{"timezone": types.StringValue("Factory")}), nil),
			[]string{"Invalid timezone"}},
		{"an offset is not a zone", ruleConfig(nightWith(map[string]attr.Value{"timezone": types.StringValue("+01:00")}), nil),
			[]string{"Invalid timezone"}},
		{"Local is not a zone", ruleConfig(nightWith(map[string]attr.Value{"timezone": types.StringValue("Local")}), nil),
			[]string{"Invalid timezone"}},
		{"a padded zone", ruleConfig(nightWith(map[string]attr.Value{"timezone": types.StringValue(" UTC")}), nil),
			[]string{"Invalid timezone"}},
		{"UTC", ruleConfig(nightWith(map[string]attr.Value{"timezone": types.StringValue("UTC")}), nil), nil},

		{"severity without ids", ruleConfig(conditionValue(map[string]attr.Value{"type": types.StringValue(ConditionSeverity)}), nil),
			[]string{"Missing severity_ids"}},
		{"severity with a window", ruleConfig(nightWith(map[string]attr.Value{
			"type": types.StringValue(ConditionSeverity), "severity_ids": framework.StringSet([]string{testSeverityID})}), nil),
			[]string{"Unexpected timezone", "Unexpected days", "Unexpected from", "Unexpected to"}},
		{"source without sources", ruleConfig(conditionValue(map[string]attr.Value{"type": types.StringValue(ConditionSource)}), nil),
			[]string{"Missing sources"}},
		{"source with severities", ruleConfig(conditionValue(map[string]attr.Value{
			"type": types.StringValue(ConditionSource), "sources": framework.StringSet([]string{"monitor"}), "severity_ids": framework.StringSet([]string{testSeverityID})}), nil),
			[]string{"Unexpected severity_ids"}},
		{"type not known yet", ruleConfig(conditionValue(map[string]attr.Value{"type": types.StringUnknown()}), nil), nil},
		{"a type the schema refuses", ruleConfig(conditionValue(map[string]attr.Value{"type": types.StringValue("weekday")}), nil), nil},
		{"condition not known yet", configStep(map[string]attr.Value{
			"kind": types.StringValue(StepKindRule),
			"rule": types.ObjectValueMust(ruleAttrTypes, map[string]attr.Value{
				"condition": types.ObjectUnknown(conditionAttrTypes), "action": types.StringValue(ActionStop)}),
		}), nil},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			assertSummaries(t, validateSteps(testCase.steps), testCase.want)
		})
	}
}

// runbookConfig is a runbook step holding markdown, with more attributes set.
func runbookConfig(markdown string, more map[string]attr.Value) types.List {
	attributes := map[string]attr.Value{
		"kind":    types.StringValue(StepKindRunbook),
		"runbook": types.StringValue(markdown),
	}
	maps.Copy(attributes, more)
	return configStep(attributes)
}

func TestValidateSteps_runbookStep(t *testing.T) {
	// What the plan holds at apply time: the defaults of the attributes a
	// runbook step leaves unset.
	planned := map[string]attr.Value{
		"delay_minutes":          types.Int64Value(5),
		"methods":                framework.StringSet([]string{}),
		"uses_incident_severity": types.BoolValue(false),
		"channel_ids":            framework.StringSet([]string{}),
		"targets":                types.ListValueMust(targetObjectType, []attr.Value{}),
	}
	paging := map[string]attr.Value{
		"targets":                everyone(),
		"methods":                framework.StringSet([]string{"email"}),
		"channel_ids":            framework.StringSet([]string{testUserID}),
		"uses_incident_severity": types.BoolValue(true),
	}
	cases := []struct {
		name  string
		steps types.List
		want  []string
	}{
		{"a runbook", runbookConfig("- [ ] Scale the pool\n", nil), nil},
		{"with the defaults of the plan", runbookConfig("- [ ] Scale the pool", planned), nil},
		{"a runbook not known yet", configStep(map[string]attr.Value{
			"kind": types.StringValue(StepKindRunbook), "runbook": types.StringUnknown()}), nil},
		{"no runbook", configStep(map[string]attr.Value{"kind": types.StringValue(StepKindRunbook)}), []string{"Missing runbook"}},
		{"an empty runbook", runbookConfig("", nil), []string{"Missing runbook"}},
		{"a blank runbook", runbookConfig(" \n\t\n ", nil), []string{"Missing runbook"}},

		// It pages nobody, runs no policy and tests no rule.
		{"everything a page step has", runbookConfig("x", paging),
			[]string{"Unexpected targets", "Unexpected methods", "Unexpected channel_ids", "Unexpected uses_incident_severity"}},
		{"a policy to run", runbookConfig("x", map[string]attr.Value{"run_policy_id": types.StringValue(testNightID)}),
			[]string{"Unexpected run_policy_id"}},
		{"a policy to run not known yet", runbookConfig("x", map[string]attr.Value{"run_policy_id": types.StringUnknown()}), nil},
		{"a rule", runbookConfig("x", map[string]attr.Value{"rule": ruleValue(sourceCondition(), ActionStop)}),
			[]string{"Unexpected rule"}},
		{"a hand-off", runbookConfig("x", map[string]attr.Value{"hand_off_policy_id": types.StringValue(testNightID)}),
			[]string{"Unexpected hand_off_policy_id"}},
		{"nothing but its kind", configStep(map[string]attr.Value{
			"kind": types.StringValue(StepKindRunbook), "targets": everyone(), "rule": ruleValue(nightCondition(), ActionHandOff)}),
			[]string{"Unexpected targets", "Unexpected rule", "Missing runbook"}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			assertSummaries(t, validateSteps(testCase.steps), testCase.want)
		})
	}
}

// TestValidateSteps_oneRunbookStep: a policy has at most one runbook step;
// every one after the first is refused, at its kind, after what is wrong with
// each step.
func TestValidateSteps_oneRunbookStep(t *testing.T) {
	ladder := func(steps ...types.List) types.List {
		var elements []attr.Value
		for _, step := range steps {
			elements = append(elements, step.Elements()...)
		}
		return types.ListValueMust(stepObjectType, elements)
	}
	page := configStep(map[string]attr.Value{"targets": everyone()})
	kindNotKnown := configStep(map[string]attr.Value{"kind": types.StringUnknown(), "runbook": types.StringValue("x")})

	assertSummaries(t, validateSteps(ladder(runbookConfig("a", nil), page, kindNotKnown)), nil)
	diags := validateSteps(ladder(runbookConfig("a", nil), page, runbookConfig("", nil), runbookConfig("c", nil)))
	assertSummaries(t, diags, []string{"Missing runbook", "Another runbook step", "Another runbook step"})
	var paths []string
	for _, diagnostic := range diags.Errors() {
		if located, ok := diagnostic.(diag.DiagnosticWithPath); ok {
			paths = append(paths, located.Path().String())
		}
	}
	if want := []string{"steps[2].runbook", "steps[2].kind", "steps[3].kind"}; !slices.Equal(paths, want) {
		t.Fatalf("paths = %q, want %q", paths, want)
	}
	if detail := diags.Errors()[1].Detail(); !strings.Contains(detail, "steps[0] is one") {
		t.Fatalf("detail = %q, want it to name the runbook step kept", detail)
	}
}

// TestValidateSteps_targetIDsAndKind: each step has its target ids checked,
// then what its kind may carry.
func TestValidateSteps_targetIDsAndKind(t *testing.T) {
	steps := configStep(map[string]attr.Value{
		"targets":            types.ListValueMust(targetObjectType, []attr.Value{target(TargetUser, types.StringNull())}),
		"hand_off_policy_id": types.StringValue(testNightID),
	})
	assertSummaries(t, validateSteps(steps), []string{"Missing target id", "Unexpected hand_off_policy_id"})

	// Step after step: what is wrong with the first one, then with the second.
	withoutID := types.ListValueMust(targetObjectType, []attr.Value{target(TargetTeam, types.StringNull())})
	ruleWithTarget := configStep(map[string]attr.Value{"kind": types.StringValue(StepKindRule), "targets": withoutID})
	ladder := types.ListValueMust(stepObjectType, append(steps.Elements(), ruleWithTarget.Elements()...))
	diags := validateSteps(ladder)
	assertSummaries(t, diags, []string{
		"Missing target id", "Unexpected hand_off_policy_id",
		"Missing target id", "Unexpected targets", "Missing rule",
	})
	var paths []string
	for _, diagnostic := range diags.Errors() {
		if located, ok := diagnostic.(diag.DiagnosticWithPath); ok {
			paths = append(paths, located.Path().String())
		}
	}
	wantPaths := []string{
		"steps[0].targets[0].id", "steps[0].hand_off_policy_id",
		"steps[1].targets[0].id", "steps[1].targets", "steps[1].rule",
	}
	if !slices.Equal(paths, wantPaths) {
		t.Fatalf("paths = %q, want %q", paths, wantPaths)
	}
}

// TestExpandPolicy_checksTheSteps: the request is built from the plan, where
// every value is known; a ladder the configuration check let through because
// a value was unknown is refused there, before the API is called.
func TestExpandPolicy_checksTheSteps(t *testing.T) {
	plan := policyModel{Name: types.StringValue("Payments"), Steps: configStep(map[string]attr.Value{
		"targets": everyone(), "hand_off_policy_id": types.StringValue(testNightID),
	})}
	_, diags := expandPolicy(context.Background(), plan, plan)
	assertSummaries(t, diags, []string{"Unexpected hand_off_policy_id"})

	plan.Steps = ruleConfig(nightCondition(), nil)
	body, diags := expandPolicy(context.Background(), plan, plan)
	assertSummaries(t, diags, nil)
	if len(body.Steps) != 1 || body.Steps[0].Kind != StepKindRule || body.Steps[0].Rule == nil {
		t.Fatalf("request = %+v, want one rule step", body)
	}

	// A runbook that was not known at plan time, blank once known.
	plan.Steps = runbookConfig("  \n", nil)
	_, diags = expandPolicy(context.Background(), plan, plan)
	assertSummaries(t, diags, []string{"Missing runbook"})

	plan.Steps = runbookConfig("- [ ] Scale the pool\n", nil)
	body, diags = expandPolicy(context.Background(), plan, plan)
	assertSummaries(t, diags, nil)
	if len(body.Steps) != 1 || body.Steps[0].Kind != StepKindRunbook || body.Steps[0].Runbook == nil ||
		*body.Steps[0].Runbook != "- [ ] Scale the pool\n" {
		t.Fatalf("request = %+v, want one runbook step, its runbook as configured", body)
	}
}

// TestConditionTimezone_schemaValidator: the zone of a window is checked by
// the validator `mihari_on_call_schedule` uses for its own, on the attribute.
func TestConditionTimezone_schemaValidator(t *testing.T) {
	condition, ok := ruleResourceAttributes()["condition"].(schema.SingleNestedAttribute)
	if !ok {
		t.Fatal("rule.condition is not a single nested attribute")
	}
	timezone, ok := condition.Attributes["timezone"].(schema.StringAttribute)
	if !ok {
		t.Fatal("rule.condition.timezone is not a string attribute")
	}
	if !slices.Contains(timezone.Validators, framework.TimezoneValidator()) {
		t.Fatalf("validators of rule.condition.timezone = %v, want the shared time zone validator", timezone.Validators)
	}
}

func assertSummaries(t *testing.T, diags diag.Diagnostics, want []string) {
	t.Helper()
	var got []string
	for _, diagnostic := range diags.Errors() {
		got = append(got, diagnostic.Summary())
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("errors = %q, want %q", got, want)
	}
}
