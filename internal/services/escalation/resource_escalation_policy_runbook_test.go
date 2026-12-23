package escalation_test

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"

	"github.com/mihari-inc/terraform-provider-mihari/internal/acctest"
	"github.com/mihari-inc/terraform-provider-mihari/internal/services/escalation"
)

const (
	// heredocRunbook is the runbook of runbookLadder as Terraform reads its
	// heredoc: a blank line above the text, a blank line and a newline after
	// it, none of which the API stores (storedRunbook).
	heredocRunbook = "\n- [ ] Check the [payments dashboard](https://grafana.example.com/d/payments)\n" +
		"- [ ] Roll back the last deploy\n\n"
	storedRunbook = "- [ ] Check the [payments dashboard](https://grafana.example.com/d/payments)\n" +
		"- [ ] Roll back the last deploy"
)

// runbookLadder is a page step, then a runbook step holding heredocRunbook.
func runbookLadder(name string) string {
	return fmt.Sprintf(`
resource "mihari_escalation_policy" "test" {
  name = %q
  steps = [
    {
      methods = ["email"]
      targets = [{ type = "everyone" }]
    },
    {
      kind          = "runbook"
      delay_minutes = 5
      runbook       = <<-EOT

        - [ ] Check the [payments dashboard](https://grafana.example.com/d/payments)
        - [ ] Roll back the last deploy

      EOT
    },
  ]
}
`, name)
}

// holdsTheRunbook: a runbook step has no target, method, channel, policy to
// run, rule nor hand-off.
func holdsTheRunbook(i int, runbook string) []statecheck.StateCheck {
	checks := []statecheck.StateCheck{
		statecheck.ExpectKnownValue(policyAddr, stepPath(i).AtMapKey("kind"), knownvalue.StringExact("runbook")),
		statecheck.ExpectKnownValue(policyAddr, stepPath(i).AtMapKey("runbook"), knownvalue.StringExact(runbook)),
		statecheck.ExpectKnownValue(policyAddr, stepPath(i).AtMapKey("targets"), knownvalue.ListSizeExact(0)),
		statecheck.ExpectKnownValue(policyAddr, stepPath(i).AtMapKey("methods"), knownvalue.SetSizeExact(0)),
		statecheck.ExpectKnownValue(policyAddr, stepPath(i).AtMapKey("channel_ids"), knownvalue.SetSizeExact(0)),
		statecheck.ExpectKnownValue(policyAddr, stepPath(i).AtMapKey("uses_incident_severity"), knownvalue.Bool(false)),
	}
	for _, name := range []string{"run_policy_id", "rule", "hand_off_policy_id"} {
		checks = append(checks, statecheck.ExpectKnownValue(policyAddr, stepPath(i).AtMapKey(name), knownvalue.Null()))
	}
	return checks
}

// storesRunbook checks the policy holds one runbook step, at position, with
// runbook as the API stores it, and no runbook on any other step.
func storesRunbook(env *acctest.Env, position int, runbook string) resource.TestCheckFunc {
	return checkRemote(env, func(p *escalation.EscalationPolicy) error {
		for index, step := range p.OrderedSteps() {
			switch {
			case index == position && (step.Kind != escalation.StepKindRunbook || step.Runbook == nil || *step.Runbook != runbook):
				return fmt.Errorf("step %d = %+v, want the runbook step holding %q", index, step, runbook)
			case index != position && (step.Kind == escalation.StepKindRunbook || step.Runbook != nil):
				return fmt.Errorf("step %d = %+v, want no runbook", index, step)
			}
		}
		return nil
	})
}

func TestEscalationPolicyResource_runbookStep(t *testing.T) {
	env := newEnv(t)
	name := acctest.RandomName("esc-runbook")
	heredoc := runbookLadder(name)
	// The runbook step first, its runbook in a string the API stores as is.
	moved := fmt.Sprintf(`
resource "mihari_escalation_policy" "test" {
  name = %q
  steps = [
    { kind = "runbook", runbook = "- [ ] Page the DBA" },
    {
      delay_minutes = 2
      methods       = ["email"]
      targets       = [{ type = "everyone" }]
    },
  ]
}
`, name)
	pagesOnly := fmt.Sprintf(`
resource "mihari_escalation_policy" "test" {
  name  = %q
  steps = [{ methods = ["email"], targets = [{ type = "everyone" }] }]
}
`, name)

	env.Test(resource.TestCase{
		CheckDestroy: checkDestroyed(env),
		Steps: []resource.TestStep{
			{
				// The heredoc is kept as configured: the API's spelling of the
				// same text is no diff.
				Config: heredoc,
				ConfigStateChecks: append(holdsTheRunbook(1, heredocRunbook),
					statecheck.ExpectKnownValue(policyAddr, stepPath(1).AtMapKey("delay_minutes"), knownvalue.Int64Exact(5)),
					statecheck.ExpectKnownValue(policyAddr, stepPath(0).AtMapKey("kind"), knownvalue.StringExact("page")),
					statecheck.ExpectKnownValue(policyAddr, stepPath(0).AtMapKey("runbook"), knownvalue.Null()),
				),
				Check: storesRunbook(env, 1, storedRunbook),
			},
			noDiff(heredoc),
			{
				Config: moved,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(policyAddr, plancheck.ResourceActionUpdate)},
				},
				ConfigStateChecks: append(holdsTheRunbook(0, "- [ ] Page the DBA"),
					statecheck.ExpectKnownValue(policyAddr, stepPath(1).AtMapKey("kind"), knownvalue.StringExact("page")),
					statecheck.ExpectKnownValue(policyAddr, stepPath(1).AtMapKey("runbook"), knownvalue.Null()),
				),
				Check: storesRunbook(env, 0, "- [ ] Page the DBA"),
			},
			noDiff(moved),
			importVerify(),
			{
				// The runbook step goes: the policy holds no runbook.
				Config: pagesOnly,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(policyAddr, stepPath(0).AtMapKey("kind"), knownvalue.StringExact("page")),
					statecheck.ExpectKnownValue(policyAddr, stepPath(0).AtMapKey("runbook"), knownvalue.Null()),
				},
				Check: storesRunbook(env, -1, ""),
			},
			{
				// And comes back.
				Config:            heredoc,
				ConfigStateChecks: holdsTheRunbook(1, heredocRunbook),
				Check:             storesRunbook(env, 1, storedRunbook),
			},
			noDiff(heredoc),
		},
	})
}

// TestEscalationPolicyResource_runbookEditedInTheAppIsDrift: the configured
// spelling is kept only while the API holds the same text; a runbook edited
// elsewhere shows as drift, and the plan puts it back.
func TestEscalationPolicyResource_runbookEditedInTheAppIsDrift(t *testing.T) {
	env := newEnv(t)
	name := acctest.RandomName("esc-runbook")
	config := runbookLadder(name)
	const edited = "- [ ] Roll back, then tell #payments"

	var id string
	env.Test(resource.TestCase{
		CheckDestroy: checkDestroyed(env),
		Steps: []resource.TestStep{
			{Config: config, Check: acctest.CaptureID(policyAddr, &id)},
			{
				PreConfig: func() {
					text := edited
					_, err := escalation.UpdateEscalationPolicy(context.Background(), env.Client, id, escalation.PolicyRequest{
						Name: name,
						Steps: []escalation.StepInput{{
							Kind: escalation.StepKindRunbook, Targets: []escalation.TargetInput{}, Methods: []string{},
							ChannelIDs: []string{}, Runbook: &text,
						}},
					})
					if err != nil {
						t.Fatalf("out-of-band edit: %v", err)
					}
				},
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(policyAddr, "steps.#", "1"),
					resource.TestCheckResourceAttr(policyAddr, "steps.0.kind", "runbook"),
					resource.TestCheckResourceAttr(policyAddr, "steps.0.runbook", edited),
				),
				RefreshPlanChecks: resource.RefreshPlanChecks{
					PostRefresh: []plancheck.PlanCheck{plancheck.ExpectResourceAction(policyAddr, plancheck.ResourceActionUpdate)},
				},
			},
			{
				Config:            config,
				ConfigStateChecks: holdsTheRunbook(1, heredocRunbook),
				Check:             storesRunbook(env, 1, storedRunbook),
			},
			noDiff(config),
		},
	})
}

func TestEscalationPolicyResource_runbookValidation(t *testing.T) {
	env := newEnv(t)
	const unknownUUID = "0f0f0f0f-0000-4000-8000-00000000abcd"
	policy := func(steps ...string) string {
		return fmt.Sprintf("resource \"mihari_escalation_policy\" \"test\" {\n  name = \"invalid\"\n  steps = [{\n%s\n  }]\n}\n",
			strings.Join(steps, "\n  }, {\n"))
	}
	const holds = "kind = \"runbook\"\nrunbook = \"- [ ] Scale the pool\""
	const everyone = `targets = [{ type = "everyone" }]`
	const stops = "rule = {\n  condition = { type = \"source\", sources = [\"monitor\"] }\n  action = \"stop\"\n}"

	cases := []struct {
		steps []string
		err   *regexp.Regexp
	}{
		{[]string{`kind = "playbook"` + "\n" + `runbook = "x"`}, words("value must be one of")},
		{[]string{`kind = "runbook"`}, words("Missing runbook")},
		{[]string{`kind = "runbook"` + "\n" + `runbook = " "`}, words("Missing runbook")},
		{[]string{`kind = "runbook"` + "\n" + `runbook = "` + strings.Repeat("a", 5001) + `"`}, words("UTF-8 character count must be at most 5000, got: 5001")},

		// A runbook step pages nobody, runs no policy and tests no rule.
		{[]string{holds + "\n" + everyone}, words("Unexpected targets")},
		{[]string{holds + "\n" + `methods = ["email"]`}, words("Unexpected methods")},
		{[]string{holds + "\n" + `channel_ids = ["` + unknownUUID + `"]`}, words("Unexpected channel_ids")},
		{[]string{holds + "\n" + `uses_incident_severity = true`}, words("Unexpected uses_incident_severity")},
		{[]string{holds + "\n" + `run_policy_id = "` + unknownUUID + `"`}, words("Unexpected run_policy_id")},
		{[]string{holds + "\n" + stops}, words("Unexpected rule")},
		{[]string{holds + "\n" + `hand_off_policy_id = "` + unknownUUID + `"`}, words("Unexpected hand_off_policy_id")},

		// Only a runbook step holds a runbook, and a policy has one at most.
		{[]string{everyone + "\n" + `runbook = "- [ ] Scale the pool"`}, words("Unexpected runbook")},
		{[]string{everyone + "\n" + `runbook = ""`}, words("Unexpected runbook")},
		{[]string{"kind = \"rule\"\n" + stops + "\n" + `runbook = "- [ ] Scale the pool"`}, words("Unexpected runbook")},
		{[]string{holds, everyone, holds}, words("Another runbook step")},

		// The API refuses a link it does not allow, naming it.
		{[]string{`kind = "runbook"` + "\n" + `runbook = "[Fail over](javascript:alert(1))"`},
			regexp.MustCompile(`answered\s+HTTP\s+400[\s\S]*links\s+must\s+be\s+absolute[\s\S]*javascript:alert\(1\)`)},
	}
	steps := make([]resource.TestStep, 0, len(cases))
	for _, testCase := range cases {
		steps = append(steps, resource.TestStep{Config: policy(testCase.steps...), ExpectError: testCase.err})
	}
	env.Test(resource.TestCase{Steps: steps})
}

// TestEscalationPolicyResource_runbookUnknownAtPlan: a value not known at
// plan time escapes the check of the plan; once it is known, at apply, the
// provider refuses it before the API is called.
func TestEscalationPolicyResource_runbookUnknownAtPlan(t *testing.T) {
	env := newEnv(t)
	name := acctest.RandomName("esc-runbook")
	// The night policy does not exist yet: its id is unknown until apply.
	config := nightPolicy(name) + fmt.Sprintf(`
resource "mihari_escalation_policy" "test" {
  name  = %q
  steps = [{
    kind          = "runbook"
    runbook       = "- [ ] Scale the pool"
    run_policy_id = mihari_escalation_policy.night.id
  }]
}
`, name)
	env.Test(resource.TestCase{
		CheckDestroy: checkDestroyed(env),
		Steps:        []resource.TestStep{{Config: config, ExpectError: words("A runbook step only holds the policy's runbook")}},
	})
}

func TestEscalationPolicyDataSource_runbookStep(t *testing.T) {
	env := newEnv(t)
	name := acctest.RandomName("esc-ds")
	const dataSource = "data.mihari_escalation_policy.runbook"
	config := runbookLadder(name) + `
data "mihari_escalation_policy" "runbook" {
  id = mihari_escalation_policy.test.id
}
`
	at := func(i int, name string, want knownvalue.Check) statecheck.StateCheck {
		return statecheck.ExpectKnownValue(dataSource, stepPath(i).AtMapKey(name), want)
	}
	env.Test(resource.TestCase{
		CheckDestroy: checkDestroyed(env),
		Steps: []resource.TestStep{{
			Config: config,
			// The data source reads the runbook as the API stores it.
			ConfigStateChecks: []statecheck.StateCheck{
				at(1, "kind", knownvalue.StringExact("runbook")),
				at(1, "runbook", knownvalue.StringExact(storedRunbook)),
				at(1, "delay_minutes", knownvalue.Int64Exact(5)),
				at(1, "targets", knownvalue.ListSizeExact(0)),
				at(1, "rule", knownvalue.Null()),
				at(1, "run_policy_id", knownvalue.Null()),
				at(1, "hand_off_policy_id", knownvalue.Null()),
				at(0, "kind", knownvalue.StringExact("page")),
				at(0, "runbook", knownvalue.Null()),
			},
		}},
	})
}
