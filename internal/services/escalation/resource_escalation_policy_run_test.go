package escalation_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/mihari-inc/terraform-provider-mihari/internal/acctest"
	"github.com/mihari-inc/terraform-provider-mihari/internal/services/escalation"
)

// runsNight is a ladder whose first step runs the night policy (ADR 0036),
// followed by a page step.
func runsNight(name string) string {
	return nightPolicy(name) + fmt.Sprintf(`
resource "mihari_escalation_policy" "test" {
  name = %q
  steps = [
    { run_policy_id = mihari_escalation_policy.night.id },
    {
      delay_minutes = 5
      methods       = ["email"]
      targets       = [{ type = "everyone" }]
    },
  ]
}
`, name)
}

func TestEscalationPolicyResource_runPolicyStep(t *testing.T) {
	env := newEnv(t)
	name := acctest.RandomName("esc-run")
	config := runsNight(name)

	env.Test(resource.TestCase{
		CheckDestroy: checkDestroyed(env),
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigStateChecks: []statecheck.StateCheck{
					// A step that runs a policy is a page step that pages nobody itself.
					statecheck.ExpectKnownValue(policyAddr, stepPath(0).AtMapKey("kind"), knownvalue.StringExact("page")),
					statecheck.CompareValuePairs(policyAddr, stepPath(0).AtMapKey("run_policy_id"),
						nightAddr, tfjsonpath.New("id"), compare.ValuesSame()),
					statecheck.ExpectKnownValue(policyAddr, stepPath(0).AtMapKey("targets"), knownvalue.ListSizeExact(0)),
					statecheck.ExpectKnownValue(policyAddr, stepPath(0).AtMapKey("methods"), knownvalue.SetSizeExact(0)),
					statecheck.ExpectKnownValue(policyAddr, stepPath(0).AtMapKey("channel_ids"), knownvalue.SetSizeExact(0)),
					statecheck.ExpectKnownValue(policyAddr, stepPath(0).AtMapKey("uses_incident_severity"), knownvalue.Bool(false)),
					statecheck.ExpectKnownValue(policyAddr, rulePath(0), knownvalue.Null()),
					statecheck.ExpectKnownValue(policyAddr, stepPath(1).AtMapKey("run_policy_id"), knownvalue.Null()),
				},
				Check: checkRemote(env, func(p *escalation.EscalationPolicy) error {
					steps := p.OrderedSteps()
					if len(steps) != 2 || steps[0].RunPolicyID == nil || steps[0].Kind != escalation.StepKindPage ||
						len(steps[0].Targets) != 0 || steps[1].RunPolicyID != nil {
						return fmt.Errorf("steps = %+v, want a step that runs a policy then a page step", steps)
					}
					return nil
				}),
			},
			noDiff(config),
			importVerify(),
		},
	})
}

// TestEscalationPolicyResource_runPolicyStepValidation: a step that runs a
// policy pages nobody itself, and a rule that does not run a policy names
// none in run_policy_id.
func TestEscalationPolicyResource_runPolicyStepValidation(t *testing.T) {
	env := newEnv(t)
	policy := func(step string) string {
		return fmt.Sprintf("resource \"mihari_escalation_policy\" \"test\" {\n  name  = \"x\"\n  steps = [{\n%s\n  }]\n}\n", step)
	}
	const unknownUUID = "0f0f0f0f-0000-4000-8000-00000000abcd"
	const runs = `run_policy_id = "` + unknownUUID + `"`
	cases := []struct {
		step string
		err  *regexp.Regexp
	}{
		{runs + "\n" + `targets = [{ type = "everyone" }]`, words("A step that runs a policy pages no target")},
		{runs + "\n" + `methods = ["email"]`, words("A step that runs a policy has no method")},
		{runs + "\n" + `uses_incident_severity = true`, words("A step that runs a policy does not page with a severity")},
		{runs + "\n" + `channel_ids = ["` + unknownUUID + `"]`, words("A step that runs a policy posts to no channel")},
		{`run_policy_id = "not-a-uuid"`, words("must be a UUID in lower-case")},
		{"kind = \"rule\"\nrule = {\n  condition = { type = \"source\", sources = [\"monitor\"] }\n  action = \"stop\"\n}\n" + runs,
			words("A rule that stops the escalation does not use run_policy_id")},
		// The API refuses a policy it does not know, naming it.
		{runs, regexp.MustCompile(`answered\s+HTTP\s+400[\s\S]*unknown\s+escalation\s+policy\s+` + regexp.QuoteMeta(unknownUUID))},
	}
	steps := make([]resource.TestStep, 0, len(cases))
	for _, testCase := range cases {
		steps = append(steps, resource.TestStep{Config: policy(testCase.step), ExpectError: testCase.err})
	}
	env.Test(resource.TestCase{Steps: steps})
}
