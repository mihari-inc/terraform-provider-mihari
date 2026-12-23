package escalation_test

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/mihari-inc/terraform-provider-mihari/internal/acctest"
	"github.com/mihari-inc/terraform-provider-mihari/internal/services/escalation"
)

const nightAddr = "mihari_escalation_policy.night"

// nightPolicy is the policy the rules of these tests hand off to or run.
func nightPolicy(name string) string {
	return fmt.Sprintf(`
resource "mihari_escalation_policy" "night" {
  name  = "%s-night"
  steps = [{ methods = ["email"], targets = [{ type = "everyone" }] }]
}
`, name)
}

// dayPolicy is a ladder of one rule step (ruleStep is the body of the step:
// its rule and the policy it names, in hand_off_policy_id or run_policy_id)
// followed by a page step.
func dayPolicy(name, ruleStep string) string {
	return fmt.Sprintf(`
resource "mihari_escalation_policy" "test" {
  name = %q
  steps = [
    {
      kind = "rule"
%s
    },
    {
      delay_minutes = 5
      methods       = ["email"]
      targets       = [{ type = "everyone" }]
    },
  ]
}
`, name, ruleStep)
}

const (
	// Days listed out of week order: a set, so the order the API answers
	// (MO to SU) is not a diff.
	nightHandOff = `
      rule = {
        condition = {
          type     = "time"
          timezone = "Europe/Paris"
          days     = ["FR", "MO", "TU", "WE", "TH"]
          from     = "20:00"
          to       = "08:00"
        }
        action = "hand_off"
      }
      hand_off_policy_id = mihari_escalation_policy.night.id`

	uptimeSourceStop = `
      delay_minutes = 2
      rule = {
        condition = {
          type    = "source"
          sources = ["heartbeat", "monitor"]
        }
        action = "stop"
      }`
)

func rulePath(i int) tfjsonpath.Path { return stepPath(i).AtMapKey("rule") }

func conditionPath(i int, name string) tfjsonpath.Path {
	return rulePath(i).AtMapKey("condition").AtMapKey(name)
}

// pagesNobody: a rule step has no target, no method, no channel.
func pagesNobody(i int) []statecheck.StateCheck {
	return []statecheck.StateCheck{
		statecheck.ExpectKnownValue(policyAddr, stepPath(i).AtMapKey("kind"), knownvalue.StringExact("rule")),
		statecheck.ExpectKnownValue(policyAddr, stepPath(i).AtMapKey("targets"), knownvalue.ListSizeExact(0)),
		statecheck.ExpectKnownValue(policyAddr, stepPath(i).AtMapKey("methods"), knownvalue.SetSizeExact(0)),
		statecheck.ExpectKnownValue(policyAddr, stepPath(i).AtMapKey("channel_ids"), knownvalue.SetSizeExact(0)),
		statecheck.ExpectKnownValue(policyAddr, stepPath(i).AtMapKey("uses_incident_severity"), knownvalue.Bool(false)),
	}
}

func noDiff(config string) resource.TestStep {
	return resource.TestStep{
		Config: config,
		ConfigPlanChecks: resource.ConfigPlanChecks{
			PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
		},
	}
}

func importVerify() resource.TestStep {
	return resource.TestStep{ResourceName: policyAddr, ImportState: true, ImportStateVerify: true}
}

func TestEscalationPolicyResource_ruleSteps(t *testing.T) {
	env := newEnv(t)
	name := acctest.RandomName("esc-rule")
	night := nightPolicy(name)
	handsOff := night + dayPolicy(name, nightHandOff)
	stops := night + dayPolicy(name, uptimeSourceStop)
	pagesOnly := night + fmt.Sprintf(`
resource "mihari_escalation_policy" "test" {
  name  = %q
  steps = [{ methods = ["email"], targets = [{ type = "everyone" }] }]
}
`, name)

	env.Test(resource.TestCase{
		CheckDestroy: checkDestroyed(env),
		Steps: []resource.TestStep{
			{
				Config: handsOff,
				ConfigStateChecks: append(pagesNobody(0),
					statecheck.ExpectKnownValue(policyAddr, stepPath(0).AtMapKey("delay_minutes"), knownvalue.Int64Exact(0)),
					statecheck.ExpectKnownValue(policyAddr, rulePath(0).AtMapKey("action"), knownvalue.StringExact("hand_off")),
					statecheck.ExpectKnownValue(policyAddr, conditionPath(0, "type"), knownvalue.StringExact("time")),
					statecheck.ExpectKnownValue(policyAddr, conditionPath(0, "timezone"), knownvalue.StringExact("Europe/Paris")),
					statecheck.ExpectKnownValue(policyAddr, conditionPath(0, "days"), acctest.StringSetExact("MO", "TU", "WE", "TH", "FR")),
					statecheck.ExpectKnownValue(policyAddr, conditionPath(0, "from"), knownvalue.StringExact("20:00")),
					statecheck.ExpectKnownValue(policyAddr, conditionPath(0, "to"), knownvalue.StringExact("08:00")),
					// The attributes of the other condition types stay null.
					statecheck.ExpectKnownValue(policyAddr, conditionPath(0, "severity_ids"), knownvalue.Null()),
					statecheck.ExpectKnownValue(policyAddr, conditionPath(0, "sources"), knownvalue.Null()),
					statecheck.CompareValuePairs(policyAddr, stepPath(0).AtMapKey("hand_off_policy_id"),
						nightAddr, tfjsonpath.New("id"), compare.ValuesSame()),
					// The page step after it carries no rule.
					statecheck.ExpectKnownValue(policyAddr, stepPath(1).AtMapKey("kind"), knownvalue.StringExact("page")),
					statecheck.ExpectKnownValue(policyAddr, rulePath(1), knownvalue.Null()),
					statecheck.ExpectKnownValue(policyAddr, stepPath(1).AtMapKey("hand_off_policy_id"), knownvalue.Null()),
					statecheck.ExpectKnownValue(policyAddr, stepPath(1).AtMapKey("targets"), knownvalue.ListSizeExact(1)),
				),
				Check: checkRemote(env, func(p *escalation.EscalationPolicy) error {
					steps := p.OrderedSteps()
					if len(steps) != 2 || steps[0].Kind != escalation.StepKindRule || steps[1].Kind != escalation.StepKindPage {
						return fmt.Errorf("steps = %+v, want a rule step then a page step", steps)
					}
					rule := steps[0].Rule
					if rule == nil || rule.Action != escalation.ActionHandOff || steps[0].HandOffPolicyID == nil {
						return fmt.Errorf("rule step = %+v, want a hand-off", steps[0])
					}
					if days := strings.Join(rule.Condition.Days, ","); days != "MO,TU,WE,TH,FR" {
						return fmt.Errorf("days = %s, want them in week order", days)
					}
					if steps[1].Rule != nil || steps[1].HandOffPolicyID != nil {
						return fmt.Errorf("page step = %+v, want no rule", steps[1])
					}
					return nil
				}),
			},
			noDiff(handsOff),
			importVerify(),
			{
				// Another condition, another action: the hand-off target goes.
				Config: stops,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(policyAddr, plancheck.ResourceActionUpdate)},
				},
				ConfigStateChecks: append(pagesNobody(0),
					statecheck.ExpectKnownValue(policyAddr, stepPath(0).AtMapKey("delay_minutes"), knownvalue.Int64Exact(2)),
					statecheck.ExpectKnownValue(policyAddr, rulePath(0).AtMapKey("action"), knownvalue.StringExact("stop")),
					statecheck.ExpectKnownValue(policyAddr, conditionPath(0, "type"), knownvalue.StringExact("source")),
					statecheck.ExpectKnownValue(policyAddr, conditionPath(0, "sources"), acctest.StringSetExact("monitor", "heartbeat")),
					statecheck.ExpectKnownValue(policyAddr, conditionPath(0, "timezone"), knownvalue.Null()),
					statecheck.ExpectKnownValue(policyAddr, conditionPath(0, "days"), knownvalue.Null()),
					statecheck.ExpectKnownValue(policyAddr, stepPath(0).AtMapKey("hand_off_policy_id"), knownvalue.Null()),
				),
				Check: checkRemote(env, func(p *escalation.EscalationPolicy) error {
					step := p.OrderedSteps()[0]
					if step.Rule == nil || step.Rule.Action != escalation.ActionStop || step.HandOffPolicyID != nil {
						return fmt.Errorf("rule step = %+v, want a stop without a target", step)
					}
					if sources := strings.Join(step.Rule.Condition.Sources, ","); sources != "monitor,heartbeat" {
						return fmt.Errorf("sources = %s, want them in the API's order", sources)
					}
					return nil
				}),
			},
			noDiff(stops),
			importVerify(),
			{
				// The rule step becomes a page step: kind and targets are back to
				// what a page step has, the rule is gone.
				Config: pagesOnly,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(policyAddr, tfjsonpath.New("steps"), knownvalue.ListSizeExact(1)),
					statecheck.ExpectKnownValue(policyAddr, stepPath(0).AtMapKey("kind"), knownvalue.StringExact("page")),
					statecheck.ExpectKnownValue(policyAddr, rulePath(0), knownvalue.Null()),
					statecheck.ExpectKnownValue(policyAddr, stepPath(0).AtMapKey("targets"), knownvalue.ListSizeExact(1)),
				},
			},
			{
				// And a page step becomes a rule step again.
				Config: handsOff,
				ConfigStateChecks: append(pagesNobody(0),
					statecheck.ExpectKnownValue(policyAddr, tfjsonpath.New("steps"), knownvalue.ListSizeExact(2)),
				),
			},
			noDiff(handsOff),
		},
	})
}

// TestEscalationPolicyResource_runRule: a rule that runs a policy, then
// lets its ladder go on (ADR 0058): the policy it runs is in run_policy_id,
// read back as written, and leaves with the action.
func TestEscalationPolicyResource_runRule(t *testing.T) {
	env := newEnv(t)
	name := acctest.RandomName("esc-run")
	runs := nightPolicy(name) + dayPolicy(name, monitorRunRule(nightAddr+".id"))
	handsOff := nightPolicy(name) + dayPolicy(name, nightHandOff)

	env.Test(resource.TestCase{
		CheckDestroy: checkDestroyed(env),
		Steps: []resource.TestStep{
			{
				Config: runs,
				ConfigStateChecks: append(pagesNobody(0),
					statecheck.ExpectKnownValue(policyAddr, rulePath(0).AtMapKey("action"), knownvalue.StringExact("run")),
					statecheck.CompareValuePairs(policyAddr, stepPath(0).AtMapKey("run_policy_id"),
						nightAddr, tfjsonpath.New("id"), compare.ValuesSame()),
					statecheck.ExpectKnownValue(policyAddr, stepPath(0).AtMapKey("hand_off_policy_id"), knownvalue.Null()),
				),
				Check: checkRemote(env, func(p *escalation.EscalationPolicy) error {
					step := p.OrderedSteps()[0]
					if step.Kind != escalation.StepKindRule || step.Rule == nil || step.Rule.Action != escalation.ActionRun ||
						step.RunPolicyID == nil || step.HandOffPolicyID != nil {
						return fmt.Errorf("rule step = %+v, want a run of the night policy", step)
					}
					return nil
				}),
			},
			noDiff(runs),
			importVerify(),
			{
				// The action changes, and the policy it names moves with it.
				Config: handsOff,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(policyAddr, rulePath(0).AtMapKey("action"), knownvalue.StringExact("hand_off")),
					statecheck.ExpectKnownValue(policyAddr, stepPath(0).AtMapKey("run_policy_id"), knownvalue.Null()),
					statecheck.CompareValuePairs(policyAddr, stepPath(0).AtMapKey("hand_off_policy_id"),
						nightAddr, tfjsonpath.New("id"), compare.ValuesSame()),
				},
			},
			noDiff(handsOff),
		},
	})
}

// monitorRunRule is the body of a rule step that runs the policy
// policyExpression names (an HCL expression) when a monitor opened the
// incident (ADR 0058).
func monitorRunRule(policyExpression string) string {
	return `
      rule = {
        condition = { type = "source", sources = ["monitor"] }
        action    = "run"
      }
      run_policy_id = ` + policyExpression
}

// TestEscalationPolicyResource_runRuleLoops: the API refuses a rule that
// runs its own policy, and counts a `run` rule in its loop check: a policy
// whose step runs back the policy whose rule runs it is refused (ADR 0058).
func TestEscalationPolicyResource_runRuleLoops(t *testing.T) {
	env := newEnv(t)
	name := acctest.RandomName("esc-run")
	readBack := readBackByName(name)
	nightRunningBack := readBack + fmt.Sprintf(`
resource "mihari_escalation_policy" "night" {
  name  = "%s-night"
  steps = [{ run_policy_id = data.mihari_escalation_policy.test.id }]
}
`, name) + dayPolicy(name, monitorRunRule(nightAddr+".id"))

	env.Test(resource.TestCase{
		CheckDestroy: checkDestroyed(env),
		Steps: []resource.TestStep{
			{Config: nightPolicy(name) + dayPolicy(name, monitorRunRule(nightAddr+".id"))},
			{
				Config:      nightRunningBack,
				ExpectError: words(fmt.Sprintf(`The policy it runs leads back to this one: "%[1]s-night" → "%[1]s" → "%[1]s-night"`, name)),
			},
			{
				Config:      readBack + nightPolicy(name) + dayPolicy(name, monitorRunRule("data.mihari_escalation_policy.test.id")),
				ExpectError: words("A policy cannot run itself."),
			},
		},
	})
}

func TestEscalationPolicyResource_severityRule(t *testing.T) {
	if acctest.RealMode() {
		t.Skip("names severities by ID: /v1 has no route to create or read them, the fake holds stand-ins")
	}
	const low, high = "5e7e0000-0000-4000-8000-000000000001", "5e7e0000-0000-4000-8000-000000000002"
	severities := map[string]string{low: "Low", high: "High"}
	// /v1 has no route for severities, so this package cannot create one: the
	// fake resolves a severity condition against these stand-ins, read and
	// written under its lock (env.Fake.Do).
	env := newEnv(t, func(f *acctest.FakeAPI) {
		f.RegisterLookup("severity", func(id string) (string, bool) {
			name, ok := severities[id]
			return name, ok
		})
	})
	name := acctest.RandomName("esc-rule")
	stopsOn := func(ids ...string) string {
		return dayPolicy(name, fmt.Sprintf(`
      rule = {
        condition = {
          type         = "severity"
          severity_ids = ["%s"]
        }
        action = "stop"
      }`, strings.Join(ids, `", "`)))
	}
	config := stopsOn(high, low)

	env.Test(resource.TestCase{
		CheckDestroy: checkDestroyed(env),
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigStateChecks: append(pagesNobody(0),
					statecheck.ExpectKnownValue(policyAddr, rulePath(0).AtMapKey("action"), knownvalue.StringExact("stop")),
					statecheck.ExpectKnownValue(policyAddr, conditionPath(0, "type"), knownvalue.StringExact("severity")),
					statecheck.ExpectKnownValue(policyAddr, conditionPath(0, "severity_ids"), acctest.StringSetExact(low, high)),
					statecheck.ExpectKnownValue(policyAddr, conditionPath(0, "sources"), knownvalue.Null()),
					statecheck.ExpectKnownValue(policyAddr, conditionPath(0, "from"), knownvalue.Null()),
					statecheck.ExpectKnownValue(policyAddr, stepPath(0).AtMapKey("hand_off_policy_id"), knownvalue.Null()),
				),
				Check: checkRemote(env, func(p *escalation.EscalationPolicy) error {
					rule := p.OrderedSteps()[0].Rule
					if rule == nil || strings.Join(rule.Condition.SeverityIDs, ",") != low+","+high {
						return fmt.Errorf("rule = %+v, want the severity ids sorted", rule)
					}
					return nil
				}),
			},
			noDiff(config),
			importVerify(),
			{
				// Someone deletes both severities: the platform takes them out of
				// the condition, which is left with none. That is drift, not an
				// error: the list is known and empty, and the plan puts the ids back.
				PreConfig: func() {
					env.Fake.Do(func() {
						delete(severities, low)
						delete(severities, high)
					})
				},
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					// Set, and empty: a null list (which a "0" check alone lets
					// through) would be the list of another condition type.
					resource.TestCheckResourceAttrSet(policyAddr, "steps.0.rule.condition.severity_ids.#"),
					resource.TestCheckResourceAttr(policyAddr, "steps.0.rule.condition.severity_ids.#", "0"),
					resource.TestCheckResourceAttr(policyAddr, "steps.0.rule.condition.type", "severity"),
					resource.TestCheckResourceAttr(policyAddr, "steps.0.kind", "rule"),
				),
				RefreshPlanChecks: resource.RefreshPlanChecks{
					PostRefresh: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(policyAddr, plancheck.ResourceActionUpdate),
						plancheck.ExpectKnownValue(policyAddr, conditionPath(0, "severity_ids"), acctest.StringSetExact(low, high)),
					},
				},
			},
			{
				// Putting back a severity that no longer exists is refused by the API.
				Config:      config,
				ExpectError: words("steps[0].rule.condition.severityIds: unknown severity " + low),
			},
			{
				// One of them is created again (same id here): the condition names it.
				PreConfig: func() {
					env.Fake.Do(func() { severities[high] = "High" })
				},
				Config: stopsOn(high),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(policyAddr, conditionPath(0, "severity_ids"), acctest.StringSetExact(high)),
				},
			},
		},
	})
}

// TestEscalationPolicyResource_ruleTargetDeletedIsDrift: once the policy a
// rule hands off to or runs (ADR 0058) is deleted, the rule keeps its action
// without a policy, and the plan puts both back.
func TestEscalationPolicyResource_ruleTargetDeletedIsDrift(t *testing.T) {
	cases := []struct{ action, attribute, ruleStep string }{
		{escalation.ActionHandOff, "hand_off_policy_id", nightHandOff},
		{escalation.ActionRun, "run_policy_id", monitorRunRule(nightAddr + ".id")},
	}
	for _, testCase := range cases {
		t.Run(testCase.action, func(t *testing.T) {
			env := newEnv(t)
			name := acctest.RandomName("esc-rule")
			config := nightPolicy(name) + dayPolicy(name, testCase.ruleStep)
			target := "steps.0." + testCase.attribute

			var nightID string
			env.Test(resource.TestCase{
				CheckDestroy: checkDestroyed(env),
				Steps: []resource.TestStep{
					{
						Config: config,
						Check: resource.ComposeAggregateTestCheckFunc(
							acctest.CaptureID(nightAddr, &nightID),
							resource.TestCheckResourceAttrPair(policyAddr, target, nightAddr, "id"),
						),
					},
					{
						// Someone deletes the night policy: the rule keeps its
						// action, without a policy, and the plan puts both back.
						PreConfig: func() {
							if err := escalation.DeleteEscalationPolicy(context.Background(), env.Client, nightID); err != nil {
								t.Fatalf("out-of-band delete: %v", err)
							}
						},
						RefreshState:       true,
						ExpectNonEmptyPlan: true,
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckNoResourceAttr(policyAddr, target),
							resource.TestCheckResourceAttr(policyAddr, "steps.0.rule.action", testCase.action),
							resource.TestCheckResourceAttr(policyAddr, "steps.0.kind", "rule"),
						),
						RefreshPlanChecks: resource.RefreshPlanChecks{
							PostRefresh: []plancheck.PlanCheck{
								plancheck.ExpectResourceAction(policyAddr, plancheck.ResourceActionUpdate),
								plancheck.ExpectResourceAction(nightAddr, plancheck.ResourceActionCreate),
							},
						},
					},
					{
						Config: config,
						ConfigStateChecks: []statecheck.StateCheck{
							statecheck.CompareValuePairs(policyAddr, stepPath(0).AtMapKey(testCase.attribute),
								nightAddr, tfjsonpath.New("id"), compare.ValuesSame()),
						},
						Check: resource.TestCheckResourceAttrWith(nightAddr, "id", func(v string) error {
							if v == nightID {
								return fmt.Errorf("the night policy %s was not created again", v)
							}
							return nil
						}),
					},
					noDiff(config),
				},
			})
		})
	}
}

func TestEscalationPolicyResource_ruleValidation(t *testing.T) {
	env := newEnv(t)
	const unknownUUID = "0f0f0f0f-0000-4000-8000-00000000abcd"
	policy := func(step string) string {
		return fmt.Sprintf("resource \"mihari_escalation_policy\" \"test\" {\n  name = \"invalid\"\n  steps = [{\n%s\n  }]\n}\n", step)
	}
	const everyone = `targets = [{ type = "everyone" }]`
	const nightWindow = `type = "time", timezone = "Europe/Paris", days = ["MO"], from = "20:00", to = "08:00"`
	rule := func(condition, action string) string {
		return fmt.Sprintf("kind = \"rule\"\nrule = {\n  condition = { %s }\n  action = %q\n}", condition, action)
	}
	stops := func(condition string) string { return rule(condition, "stop") }
	manyIDs := make([]string, 21)
	for i := range manyIDs {
		manyIDs[i] = fmt.Sprintf("%q", fmt.Sprintf("5e7e0000-0000-4000-8000-%012d", i))
	}

	cases := []struct {
		step string
		err  *regexp.Regexp
	}{
		// What a step carries follows its kind.
		{`kind = "branch"` + "\n" + everyone, words("value must be one of")},
		{`kind = "rule"`, words("Missing rule")},
		{stops(nightWindow) + "\n" + everyone, words("Unexpected targets")},
		{stops(nightWindow) + "\n" + `methods = ["email"]`, words("Unexpected methods")},
		{stops(nightWindow) + "\n" + `channel_ids = ["` + unknownUUID + `"]`, words("Unexpected channel_ids")},
		{stops(nightWindow) + "\n" + `uses_incident_severity = true`, words("Unexpected uses_incident_severity")},
		{everyone + "\nrule = {\n  condition = { " + nightWindow + " }\n  action = \"stop\"\n}", words("Unexpected rule")},
		{everyone + "\n" + `hand_off_policy_id = "` + unknownUUID + `"`, words("Unexpected hand_off_policy_id")},

		// The hand-off target follows the action.
		{rule(nightWindow, "hand_off"), words("Missing hand_off_policy_id")},
		{stops(nightWindow) + "\n" + `hand_off_policy_id = "` + unknownUUID + `"`, words("Unexpected hand_off_policy_id")},
		{rule(nightWindow, "hand_off") + "\n" + `hand_off_policy_id = "not-a-uuid"`, words("must be a UUID in lower-case")},
		{rule(nightWindow, "page"), words("value must be one of")},
		{"kind = \"rule\"\nrule = { action = \"stop\" }", words(`attribute "condition" is required`)},

		// A condition sets the attributes of its type, and no other.
		{stops(`type = "weekday", days = ["MO"]`), words("value must be one of")},
		{stops(`type = "time", timezone = "Europe/Paris", from = "20:00", to = "08:00"`), words("Missing days")},
		{stops(`type = "time"`), words(`A "time" condition needs timezone, days, from, to.`)},
		{stops(nightWindow + `, sources = ["monitor"]`), words("Unexpected sources")},
		{stops(`type = "severity"`), words("Missing severity_ids")},
		{stops(`type = "severity", severity_ids = ["` + unknownUUID + `"], timezone = "UTC"`), words("Unexpected timezone")},
		{stops(`type = "source"`), words("Missing sources")},
		{stops(`type = "source", sources = ["monitor"], severity_ids = ["` + unknownUUID + `"]`), words("Unexpected severity_ids")},

		// Each attribute of a condition.
		{stops(`type = "time", timezone = "Paris", days = ["MO"], from = "20:00", to = "08:00"`), words("Invalid timezone")},
		{stops(`type = "time", timezone = "+01:00", days = ["MO"], from = "20:00", to = "08:00"`), words("is not an IANA time zone name")},
		{stops(`type = "time", timezone = "UTC", days = ["MON"], from = "20:00", to = "08:00"`), words("value must be one of")},
		{stops(`type = "time", timezone = "UTC", days = [], from = "20:00", to = "08:00"`), words("must contain at least 1 elements")},
		{stops(`type = "time", timezone = "UTC", days = ["MO"], from = "8:00", to = "08:00"`), words("must be a 24-hour time HH:MM")},
		{stops(`type = "time", timezone = "UTC", days = ["MO"], from = "20:00", to = "24:00"`), words("must be a 24-hour time HH:MM")},
		{stops(`type = "severity", severity_ids = ["low"]`), words("must be a UUID in lower-case")},
		{stops(`type = "severity", severity_ids = []`), words("must contain at least 1 elements")},
		{stops(`type = "severity", severity_ids = [` + strings.Join(manyIDs, ", ") + `]`), words("at most 20 elements, got: 21")},
		{stops(`type = "source", sources = ["incident"]`), words("value must be one of")},
		{stops(`type = "source", sources = []`), words("must contain at least 1 elements")},

		// The API refuses a severity or a hand-off policy it does not know, naming it.
		{stops(`type = "severity", severity_ids = ["` + unknownUUID + `"]`),
			regexp.MustCompile(`answered\s+HTTP\s+400[\s\S]*unknown\s+severity\s+` + regexp.QuoteMeta(unknownUUID))},
		{rule(nightWindow, "hand_off") + "\n" + `hand_off_policy_id = "` + unknownUUID + `"`,
			regexp.MustCompile(`answered\s+HTTP\s+400[\s\S]*unknown\s+escalation\s+policy\s+` + regexp.QuoteMeta(unknownUUID))},
	}
	steps := make([]resource.TestStep, 0, len(cases))
	for _, testCase := range cases {
		steps = append(steps, resource.TestStep{Config: policy(testCase.step), ExpectError: testCase.err})
	}
	env.Test(resource.TestCase{Steps: steps})
}

// TestEscalationPolicyResource_ruleUnknownAtPlan: a value not known at plan
// time escapes the check of the plan; once it is known, at apply, the
// provider refuses it before the API is called (the messages are its own).
func TestEscalationPolicyResource_ruleUnknownAtPlan(t *testing.T) {
	// The night policy does not exist yet: its id is unknown until apply.
	const handOff = "hand_off_policy_id = mihari_escalation_policy.night.id"
	cases := []struct {
		name, steps string
		err         *regexp.Regexp
	}{
		{"on a page step", `[{
    targets = [{ type = "everyone" }]
    ` + handOff + `
  }]`, words("Only a rule step whose rule hands off sets hand_off_policy_id")},
		{"on a rule that stops", `[{
    kind = "rule"
    rule = {
      condition = { type = "source", sources = ["monitor"] }
      action    = "stop"
    }
    ` + handOff + `
  }]`, words("A rule that stops the escalation does not use hand_off_policy_id")},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			env := newEnv(t)
			name := acctest.RandomName("esc-rule")
			config := nightPolicy(name) + fmt.Sprintf("resource \"mihari_escalation_policy\" \"test\" {\n  name  = %q\n  steps = %s\n}\n", name, testCase.steps)
			env.Test(resource.TestCase{
				CheckDestroy: checkDestroyed(env),
				Steps:        []resource.TestStep{{Config: config, ExpectError: testCase.err}},
			})
		})
	}
}
