package escalation

import (
	"context"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/mihari-inc/terraform-provider-mihari/internal/acctest"
	"github.com/mihari-inc/terraform-provider-mihari/internal/framework"
)

func strPtr(s string) *string { return &s }

func TestFlattenExpandRoundTrip(t *testing.T) {
	ctx := context.Background()
	api := []Step{
		{Position: 0, Kind: StepKindPage, DelayMinutes: 0, Methods: []string{"push", "email", "call"}, ChannelIDs: []string{"b", "a"},
			Targets: []Target{{Type: TargetUser, ID: strPtr(testUserID), Label: "Ana"}, {Type: TargetEveryone, Label: "Everyone on-call"}}},
		// A step without `kind` is a page step.
		{Position: 1, DelayMinutes: 30, Methods: nil, ChannelIDs: nil,
			Targets: []Target{{Type: TargetSchedule, ID: strPtr(testPolicyID), Label: "Primary"}}},
		// A page step that runs another policy pages nobody itself.
		{Position: 2, Kind: StepKindPage, DelayMinutes: 5, Methods: []string{}, ChannelIDs: []string{},
			Targets: []Target{}, RunPolicyID: strPtr(testNightID)},
	}
	list, diags := flattenSteps(api, types.ListNull(stepObjectType))
	if diags.HasError() {
		t.Fatalf("flatten: %v", diags)
	}
	got, diags := expandSteps(ctx, list)
	if diags.HasError() {
		t.Fatalf("expand: %v", diags)
	}
	want := []StepInput{
		{Kind: StepKindPage, DelayMinutes: 0, Methods: []string{"call", "email", "push"}, ChannelIDs: []string{"a", "b"},
			Targets: []TargetInput{{Type: TargetUser, ID: strPtr(testUserID)}, {Type: TargetEveryone}}},
		{Kind: StepKindPage, DelayMinutes: 30, Methods: []string{}, ChannelIDs: []string{},
			Targets: []TargetInput{{Type: TargetSchedule, ID: strPtr(testPolicyID)}}},
		{Kind: StepKindPage, DelayMinutes: 5, Methods: []string{}, ChannelIDs: []string{},
			Targets: []TargetInput{}, RunPolicyID: strPtr(testNightID)},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("expand = %#v\nwant     %#v", got, want)
	}
	runs := []types.String{types.StringNull(), types.StringNull(), types.StringValue(testNightID)}
	for index, element := range list.Elements() {
		attributes := element.(types.Object).Attributes()
		if !attributes["rule"].IsNull() || !attributes["hand_off_policy_id"].IsNull() || !attributes["runbook"].IsNull() {
			t.Fatalf("page step %d carries a rule, a hand-off or a runbook: %v", index, attributes)
		}
		if got := attributes["run_policy_id"]; !got.Equal(runs[index]) {
			t.Fatalf("step %d run_policy_id = %v, want %v", index, got, runs[index])
		}
	}
}

// ruleStep is a rule step as the API answers it.
func ruleStep(position int64, condition RuleCondition, action string, handOff *string) Step {
	return Step{
		Position: position, Kind: StepKindRule, DelayMinutes: 5,
		Targets: []Target{}, Methods: []string{}, ChannelIDs: []string{},
		Rule: &Rule{Condition: condition, Action: action}, HandOffPolicyID: handOff,
	}
}

func TestFlattenExpandRules(t *testing.T) {
	ctx := context.Background()
	night := RuleCondition{Type: ConditionTime, Timezone: "Europe/Paris", Days: []string{"MO", "FR"}, From: "20:00", To: "08:00"}
	low := RuleCondition{Type: ConditionSeverity, SeverityIDs: []string{testSeverityID}}
	probes := RuleCondition{Type: ConditionSource, Sources: []string{"monitor", "heartbeat"}}
	none := RuleCondition{Type: ConditionSeverity, SeverityIDs: []string{}}
	api := []Step{
		ruleStep(0, night, ActionHandOff, strPtr(testNightID)),
		ruleStep(1, low, ActionStop, nil),
		ruleStep(2, probes, ActionStop, nil),
		// The policy this rule handed off to was deleted: no target (drift).
		ruleStep(3, probes, ActionHandOff, nil),
		// Every severity this condition named was deleted: none left (drift).
		ruleStep(4, none, ActionStop, nil),
	}
	list, diags := flattenSteps(api, types.ListNull(stepObjectType))
	if diags.HasError() {
		t.Fatalf("flatten: %v", diags)
	}

	// The attributes of the condition's type are set, an empty list included;
	// those of the other types are null.
	set := map[string][]string{
		ConditionTime:     {"type", "timezone", "days", "from", "to"},
		ConditionSeverity: {"type", "severity_ids"},
		ConditionSource:   {"type", "sources"},
	}
	for index, element := range list.Elements() {
		step := element.(types.Object).Attributes()
		if kind := step["kind"].(types.String).ValueString(); kind != StepKindRule {
			t.Fatalf("step %d kind = %q", index, kind)
		}
		if count := len(step["targets"].(types.List).Elements()); step["targets"].IsNull() || count != 0 {
			t.Fatalf("step %d targets = %v, want []", index, step["targets"])
		}
		if !step["run_policy_id"].IsNull() || !step["runbook"].IsNull() {
			t.Fatalf("rule step %d runs a policy or holds a runbook: %v", index, step)
		}
		condition := step["rule"].(types.Object).Attributes()["condition"].(types.Object).Attributes()
		conditionType := condition["type"].(types.String).ValueString()
		for name, value := range condition {
			if want := slices.Contains(set[conditionType], name); value.IsNull() == want {
				t.Fatalf("step %d: %s condition has %s = %v", index, conditionType, name, value)
			}
		}
	}
	emptied := list.Elements()[4].(types.Object).Attributes()["rule"].(types.Object).
		Attributes()["condition"].(types.Object).Attributes()["severity_ids"]
	if !emptied.Equal(framework.StringSet([]string{})) {
		t.Fatalf("severity_ids of a condition left without a severity = %v, want an empty set", emptied)
	}
	handOffs := []types.String{
		types.StringValue(testNightID), types.StringNull(), types.StringNull(), types.StringNull(), types.StringNull(),
	}
	for index, element := range list.Elements() {
		if got := element.(types.Object).Attributes()["hand_off_policy_id"]; !got.Equal(handOffs[index]) {
			t.Fatalf("step %d hand_off_policy_id = %v, want %v", index, got, handOffs[index])
		}
	}

	got, diags := expandSteps(ctx, list)
	if diags.HasError() {
		t.Fatalf("expand: %v", diags)
	}
	want := []StepInput{
		ruleStepInput(5, night, ActionHandOff, strPtr(testNightID)),
		ruleStepInput(5, low, ActionStop, nil),
		ruleStepInput(5, probes, ActionStop, nil),
		ruleStepInput(5, probes, ActionHandOff, nil),
		ruleStepInput(5, none, ActionStop, nil),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("expand = %#v\nwant     %#v", got, want)
	}
}

func TestFlattenExpandRunbook(t *testing.T) {
	stored := "- [ ] Scale the pool\n- [ ] Page the DBA"
	api := []Step{
		{Position: 0, Kind: StepKindRunbook, DelayMinutes: 5, Targets: []Target{}, Methods: []string{}, ChannelIDs: []string{},
			Runbook: &stored},
		{Position: 1, Kind: StepKindPage, Targets: []Target{{Type: TargetEveryone, Label: "Everyone on-call"}}},
	}
	list, diags := flattenSteps(api, types.ListNull(stepObjectType))
	if diags.HasError() {
		t.Fatalf("flatten: %v", diags)
	}
	runbookStep := list.Elements()[0].(types.Object).Attributes()
	if kind := runbookStep["kind"].(types.String).ValueString(); kind != StepKindRunbook {
		t.Fatalf("kind = %q", kind)
	}
	if got := runbookStep["runbook"]; !got.Equal(types.StringValue(stored)) {
		t.Fatalf("runbook = %v, want %q", got, stored)
	}
	// It pages nobody: [] (known, empty), and no rule, hand-off nor policy to run.
	if targets := runbookStep["targets"].(types.List); targets.IsNull() || len(targets.Elements()) != 0 {
		t.Fatalf("targets = %v, want []", targets)
	}
	for _, name := range []string{"rule", "hand_off_policy_id", "run_policy_id"} {
		if !runbookStep[name].IsNull() {
			t.Fatalf("runbook step %s = %v, want null", name, runbookStep[name])
		}
	}
	if page := list.Elements()[1].(types.Object).Attributes(); !page["runbook"].IsNull() {
		t.Fatalf("page step runbook = %v, want null", page["runbook"])
	}

	got, diags := expandSteps(context.Background(), list)
	if diags.HasError() {
		t.Fatalf("expand: %v", diags)
	}
	want := []StepInput{
		{Kind: StepKindRunbook, DelayMinutes: 5, Targets: []TargetInput{}, Methods: []string{}, ChannelIDs: []string{},
			Runbook: &stored},
		{Kind: StepKindPage, Targets: []TargetInput{{Type: TargetEveryone}}, Methods: []string{}, ChannelIDs: []string{}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("expand = %#v\nwant     %#v", got, want)
	}
}

func TestNormalizeRunbook(t *testing.T) {
	cases := map[string]string{
		"- [ ] x":                  "- [ ] x",
		"- [ ] x\n":                "- [ ] x",
		"\n \n\t\n- [ ] x\n\n  \t": "- [ ] x",
		"\r\n\r\n- [ ] x\r\n":      "- [ ] x",
		"a\n\n  b\n":               "a\n\n  b",
		// The first line keeps its indentation: Markdown reads a code block.
		"\n    pg_ctl promote\n": "    pg_ctl promote",
		"":                       "",
		" \n\t\n ":               "",
	}
	for markdown, want := range cases {
		if got := normalizeRunbook(markdown); got != want {
			t.Errorf("normalizeRunbook(%q) = %q, want %q", markdown, got, want)
		}
	}
}

// TestRunbookState: the runbook as configured is kept when the API stored the
// same text, so that its normalization never shows as a diff; anything else
// is the API's.
func TestRunbookState(t *testing.T) {
	stored := "- [ ] x"
	cases := []struct {
		name  string
		prior types.String
		api   *string
		want  types.String
	}{
		{"as configured", types.StringValue(stored), &stored, types.StringValue(stored)},
		{"a heredoc's final newline", types.StringValue(stored + "\n"), &stored, types.StringValue(stored + "\n")},
		{"blank lines above, spaces after", types.StringValue("\n \n" + stored + "\n\n  "), &stored,
			types.StringValue("\n \n" + stored + "\n\n  ")},
		{"edited in the web UI", types.StringValue("- [ ] y\n"), &stored, types.StringValue(stored)},
		{"indented, which is another text", types.StringValue("  " + stored), &stored, types.StringValue(stored)},
		{"no prior value (import, data source)", types.StringNull(), &stored, types.StringValue(stored)},
		{"prior value not known", types.StringUnknown(), &stored, types.StringValue(stored)},
		{"not a runbook step", types.StringValue(stored), nil, types.StringNull()},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := runbookState(testCase.prior, testCase.api); !got.Equal(testCase.want) {
				t.Fatalf("runbookState = %v, want %v", got, testCase.want)
			}
		})
	}
}

// TestStepsForState_keepsTheConfiguredRunbook: the runbook of a step is kept
// as the plan or the prior state spells it, the step matched by position.
func TestStepsForState_keepsTheConfiguredRunbook(t *testing.T) {
	stored := "- [ ] x"
	heredoc := types.StringValue(stored + "\n")
	prior := configStep(map[string]attr.Value{"kind": types.StringValue(StepKindRunbook), "runbook": heredoc})
	runbookStep := Step{Kind: StepKindRunbook, Targets: []Target{}, Runbook: &stored}
	pageStep := Step{Kind: StepKindPage, Targets: []Target{{Type: TargetEveryone}}}
	runbookAt := func(list types.List, index int) attr.Value {
		return list.Elements()[index].(types.Object).Attributes()["runbook"]
	}

	got, diags := stepsForState(prior, []Step{runbookStep, pageStep})
	if diags.HasError() {
		t.Fatal(diags)
	}
	if !runbookAt(got, 0).Equal(heredoc) || !runbookAt(got, 1).IsNull() {
		t.Fatalf("runbooks = %v, %v; want the configured one, then null", runbookAt(got, 0), runbookAt(got, 1))
	}
	// Moved down the ladder: no step of the prior value at its position.
	if got, _ = stepsForState(prior, []Step{pageStep, runbookStep}); !runbookAt(got, 1).Equal(types.StringValue(stored)) {
		t.Fatalf("runbook moved down = %v, want the API's", runbookAt(got, 1))
	}
}

// TestExpandRule_canonical: whatever the configuration lists, in whatever
// order, the request carries the keys of the condition's type only, each list
// in the API's order.
func TestExpandRule_canonical(t *testing.T) {
	const otherSeverityID = "0a0a0a0a-0000-4000-8000-000000000001"
	everything := func(conditionType string) types.Object {
		return conditionValue(map[string]attr.Value{
			"type":         types.StringValue(conditionType),
			"timezone":     types.StringValue("UTC"),
			"days":         framework.StringSet([]string{"SU", "WE", "MO"}),
			"from":         types.StringValue("09:00"),
			"to":           types.StringValue("18:00"),
			"severity_ids": framework.StringSet([]string{testSeverityID, otherSeverityID}),
			"sources":      framework.StringSet([]string{"alert_rule", "heartbeat", "monitor"}),
		})
	}
	cases := map[string]string{
		ConditionTime:     `{"type":"time","timezone":"UTC","days":["MO","WE","SU"],"from":"09:00","to":"18:00"}`,
		ConditionSeverity: `{"type":"severity","severityIds":["` + otherSeverityID + `","` + testSeverityID + `"]}`,
		ConditionSource:   `{"type":"source","sources":["monitor","heartbeat","alert_rule"]}`,
	}
	for conditionType, want := range cases {
		t.Run(conditionType, func(t *testing.T) {
			rule, diags := expandRule(context.Background(), ruleValue(everything(conditionType), ActionStop), path.Root("rule"))
			if diags.HasError() {
				t.Fatalf("expand: %v", diags)
			}
			got, err := json.Marshal(rule)
			if err != nil {
				t.Fatal(err)
			}
			acctest.AssertJSON(t, got, `{"condition":`+want+`,"action":"stop"}`)
		})
	}
}

func TestExpandRule_unsetIsNoRule(t *testing.T) {
	rule, diags := expandRule(context.Background(), types.ObjectNull(ruleAttrTypes), path.Root("rule"))
	if diags.HasError() || rule != nil {
		t.Fatalf("expand(null) = %+v, %v; want no rule", rule, diags)
	}
	if _, diags := expandRule(context.Background(), types.ObjectUnknown(ruleAttrTypes), path.Root("rule")); !diags.HasError() {
		t.Fatal("a rule not known when the policy is written must be an error")
	}
}

func TestExpandSteps_nullIsEmpty(t *testing.T) {
	got, diags := expandSteps(context.Background(), types.ListNull(stepObjectType))
	if diags.HasError() || got == nil || len(got) != 0 {
		t.Fatalf("expand(null) = %#v, %v; want a non-nil empty slice", got, diags)
	}
}

// TestExpandPolicy_ladderEnd: the repeat count and delay are sent only when
// the configuration sets them, so an unset one keeps the API's default on
// create and the stored value on update; the fallback is sent either way,
// null when unset, which clears it.
func TestExpandPolicy_ladderEnd(t *testing.T) {
	ctx := context.Background()
	config := policyModel{
		Name: types.StringValue("Payments"), Steps: types.ListNull(stepObjectType),
		RepeatCount: types.Int64Null(), RepeatDelayMinutes: types.Int64Null(), FallbackPolicyID: types.StringNull(),
	}
	// Unset Optional+Computed values are unknown in the plan of an update.
	plan := config
	plan.RepeatCount, plan.RepeatDelayMinutes = types.Int64Unknown(), types.Int64Unknown()
	body, diags := expandPolicy(ctx, plan, config)
	if diags.HasError() {
		t.Fatal(diags)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	acctest.AssertJSON(t, raw, `{"name":"Payments","description":null,"steps":[],"fallbackPolicyId":null}`)

	config.RepeatCount, config.RepeatDelayMinutes = types.Int64Value(0), types.Int64Value(30)
	config.FallbackPolicyID = types.StringValue(testNightID)
	if body, diags = expandPolicy(ctx, config, config); diags.HasError() {
		t.Fatal(diags)
	}
	if raw, err = json.Marshal(body); err != nil {
		t.Fatal(err)
	}
	acctest.AssertJSON(t, raw, `{"name":"Payments","description":null,"steps":[],"repeatCount":0,"repeatDelayMinutes":30,
		"fallbackPolicyId":"`+testNightID+`"}`)
}

func TestStepsForState(t *testing.T) {
	if got, _ := stepsForState(types.ListNull(stepObjectType), nil); !got.IsNull() {
		t.Fatalf("unset steps + no API step = %v, want null", got)
	}
	empty := types.ListValueMust(stepObjectType, []attr.Value{})
	if got, _ := stepsForState(empty, nil); got.IsNull() || len(got.Elements()) != 0 {
		t.Fatalf("[] + no API step = %v, want []", got)
	}
	// An unset configuration still shows steps added outside Terraform (drift).
	got, _ := stepsForState(types.ListNull(stepObjectType), []Step{{Targets: []Target{{Type: TargetEveryone}}}})
	if got.IsNull() || len(got.Elements()) != 1 {
		t.Fatalf("unset steps + one API step = %v, want one step", got)
	}
}

func target(typ string, id types.String) attr.Value {
	return types.ObjectValueMust(targetAttrTypes, map[string]attr.Value{
		"type": types.StringValue(typ), "id": id, "label": types.StringUnknown(),
	})
}

// configStep is a ladder of one step as a configuration holds it: the
// attributes it does not set are null.
func configStep(set map[string]attr.Value) types.List {
	attributes := map[string]attr.Value{
		"kind":                   types.StringNull(),
		"delay_minutes":          types.Int64Null(),
		"methods":                types.SetNull(types.StringType),
		"uses_incident_severity": types.BoolNull(),
		"channel_ids":            types.SetNull(types.StringType),
		"targets":                types.ListNull(targetObjectType),
		"run_policy_id":          types.StringNull(),
		"rule":                   types.ObjectNull(ruleAttrTypes),
		"hand_off_policy_id":     types.StringNull(),
		"runbook":                types.StringNull(),
	}
	maps.Copy(attributes, set)
	return types.ListValueMust(stepObjectType, []attr.Value{types.ObjectValueMust(stepAttrTypes, attributes)})
}

// conditionValue is a condition whose other attributes are null.
func conditionValue(set map[string]attr.Value) types.Object {
	attributes := map[string]attr.Value{
		"type":         types.StringNull(),
		"timezone":     types.StringNull(),
		"days":         types.SetNull(types.StringType),
		"from":         types.StringNull(),
		"to":           types.StringNull(),
		"severity_ids": types.SetNull(types.StringType),
		"sources":      types.SetNull(types.StringType),
	}
	maps.Copy(attributes, set)
	return types.ObjectValueMust(conditionAttrTypes, attributes)
}

func ruleValue(condition attr.Value, action string) types.Object {
	return types.ObjectValueMust(ruleAttrTypes, map[string]attr.Value{
		"condition": condition, "action": types.StringValue(action),
	})
}

func stepsWith(targets ...attr.Value) types.List {
	return configStep(map[string]attr.Value{"targets": types.ListValueMust(targetObjectType, targets)})
}

func TestValidateSteps_targetIDs(t *testing.T) {
	cases := []struct {
		name   string
		steps  types.List
		errors int
	}{
		{"user with id", stepsWith(target(TargetUser, types.StringValue(testUserID))), 0},
		{"user id not known yet", stepsWith(target(TargetUser, types.StringUnknown())), 0},
		{"user without id", stepsWith(target(TargetUser, types.StringNull())), 1},
		{"schedule without id", stepsWith(target(TargetSchedule, types.StringNull())), 1},
		{"team with id", stepsWith(target(TargetTeam, types.StringValue(testUserID))), 0},
		{"team without id", stepsWith(target(TargetTeam, types.StringNull())), 1},
		{"everyone", stepsWith(target(TargetEveryone, types.StringNull())), 0},
		{"everyone with id", stepsWith(target(TargetEveryone, types.StringValue(testUserID))), 1},
		{"everyone with unknown id", stepsWith(target(TargetEveryone, types.StringUnknown())), 0},
		{"several", stepsWith(target(TargetUser, types.StringNull()), target(TargetEveryone, types.StringValue(testUserID))), 2},
		{"no steps", types.ListNull(stepObjectType), 0},
		{"unknown steps", types.ListUnknown(stepObjectType), 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := validateSteps(c.steps).ErrorsCount(); got != c.errors {
				t.Fatalf("errors = %d, want %d", got, c.errors)
			}
		})
	}
}
