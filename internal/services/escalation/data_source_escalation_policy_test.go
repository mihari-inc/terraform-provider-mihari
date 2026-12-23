package escalation_test

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/mihari-inc/terraform-provider-mihari/internal/acctest"
)

func TestEscalationPolicyDataSource(t *testing.T) {
	env := newEnv(t)
	name := acctest.RandomName("esc-ds")
	config := memberConfig("a", env.UserEmail()) + fmt.Sprintf(`
resource "mihari_escalation_policy" "test" {
  name        = %q
  description = "Looked up"
  steps = [
    {
      methods = ["email", "push"]
      targets = [{ type = "user", id = data.mihari_member.a.user_id }]
    },
    {
      delay_minutes = 20
      targets       = [{ type = "everyone" }]
    },
  ]
}

data "mihari_escalation_policy" "by_id" {
  id = mihari_escalation_policy.test.id
}

data "mihari_escalation_policy" "by_name" {
  name = mihari_escalation_policy.test.name
}
`, name)

	same := func(ds string, attr tfjsonpath.Path) statecheck.StateCheck {
		return statecheck.CompareValuePairs(policyAddr, attr, ds, attr, compare.ValuesSame())
	}
	var checks []statecheck.StateCheck
	for _, ds := range []string{"data.mihari_escalation_policy.by_id", "data.mihari_escalation_policy.by_name"} {
		checks = append(checks,
			same(ds, tfjsonpath.New("id")),
			same(ds, tfjsonpath.New("name")),
			same(ds, tfjsonpath.New("description")),
			same(ds, tfjsonpath.New("steps")),
			same(ds, tfjsonpath.New("repeat_count")),
			same(ds, tfjsonpath.New("repeat_delay_minutes")),
			same(ds, tfjsonpath.New("fallback_policy_id")),
			same(ds, tfjsonpath.New("created_at")),
			statecheck.ExpectKnownValue(ds, tfjsonpath.New("updated_at"), knownvalue.NotNull()),
			statecheck.ExpectKnownValue(ds, tfjsonpath.New("used_by"), knownvalue.ObjectExact(map[string]knownvalue.Check{
				"monitors":    knownvalue.Int64Exact(0),
				"heartbeats":  knownvalue.Int64Exact(0),
				"alert_rules": knownvalue.Int64Exact(0),
			})),
		)
	}
	checks = append(checks,
		statecheck.ExpectKnownValue("data.mihari_escalation_policy.by_id", stepPath(1).AtMapKey("delay_minutes"), knownvalue.Int64Exact(20)),
		statecheck.ExpectKnownValue("data.mihari_escalation_policy.by_id", targetPath(1, 0).AtMapKey("id"), knownvalue.Null()),
	)

	env.Test(resource.TestCase{
		CheckDestroy: checkDestroyed(env),
		Steps: []resource.TestStep{{
			Config:            config,
			ConfigStateChecks: checks,
		}},
	})
}

// TestEscalationPolicyDataSource_ruleSteps: the data source reads a rule
// that hands off, then one that runs a policy (ADR 0058).
func TestEscalationPolicyDataSource_ruleSteps(t *testing.T) {
	env := newEnv(t)
	name := acctest.RandomName("esc-ds")
	const dataSource = "data.mihari_escalation_policy.day"
	const readDay = `
data "mihari_escalation_policy" "day" {
  id = mihari_escalation_policy.test.id
}
`
	config := nightPolicy(name) + dayPolicy(name, nightHandOff) + readDay
	runs := nightPolicy(name) + dayPolicy(name, monitorRunRule(nightAddr+".id")) + readDay
	at := func(attribute tfjsonpath.Path, want knownvalue.Check) statecheck.StateCheck {
		return statecheck.ExpectKnownValue(dataSource, attribute, want)
	}
	env.Test(resource.TestCase{
		CheckDestroy: checkDestroyed(env),
		Steps: []resource.TestStep{{
			Config: config,
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.CompareValuePairs(policyAddr, tfjsonpath.New("steps"), dataSource, tfjsonpath.New("steps"), compare.ValuesSame()),
				at(stepPath(0).AtMapKey("kind"), knownvalue.StringExact("rule")),
				at(stepPath(0).AtMapKey("targets"), knownvalue.ListSizeExact(0)),
				at(rulePath(0).AtMapKey("action"), knownvalue.StringExact("hand_off")),
				at(conditionPath(0, "type"), knownvalue.StringExact("time")),
				at(conditionPath(0, "timezone"), knownvalue.StringExact("Europe/Paris")),
				at(conditionPath(0, "days"), acctest.StringSetExact("MO", "TU", "WE", "TH", "FR")),
				at(conditionPath(0, "from"), knownvalue.StringExact("20:00")),
				at(conditionPath(0, "to"), knownvalue.StringExact("08:00")),
				at(conditionPath(0, "severity_ids"), knownvalue.Null()),
				at(conditionPath(0, "sources"), knownvalue.Null()),
				statecheck.CompareValuePairs(dataSource, stepPath(0).AtMapKey("hand_off_policy_id"),
					nightAddr, tfjsonpath.New("id"), compare.ValuesSame()),
				at(stepPath(1).AtMapKey("kind"), knownvalue.StringExact("page")),
				at(rulePath(1), knownvalue.Null()),
				at(stepPath(1).AtMapKey("hand_off_policy_id"), knownvalue.Null()),
			},
		}, {
			Config: runs,
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.CompareValuePairs(policyAddr, tfjsonpath.New("steps"), dataSource, tfjsonpath.New("steps"), compare.ValuesSame()),
				at(rulePath(0).AtMapKey("action"), knownvalue.StringExact("run")),
				statecheck.CompareValuePairs(dataSource, stepPath(0).AtMapKey("run_policy_id"),
					nightAddr, tfjsonpath.New("id"), compare.ValuesSame()),
				at(stepPath(0).AtMapKey("hand_off_policy_id"), knownvalue.Null()),
			},
		}},
	})
}

// TestEscalationPolicyDataSource_ladderEnd: the data source reads how the
// ladder ends: its repeats and its fallback.
func TestEscalationPolicyDataSource_ladderEnd(t *testing.T) {
	env := newEnv(t)
	name := acctest.RandomName("esc-ds")
	const dataSource = "data.mihari_escalation_policy.ending"
	config := endingWith(name, `
  repeat_count         = 3
  repeat_delay_minutes = 25
  fallback_policy_id   = mihari_escalation_policy.night.id`) + `
data "mihari_escalation_policy" "ending" {
  id = mihari_escalation_policy.test.id
}
`
	env.Test(resource.TestCase{
		CheckDestroy: checkDestroyed(env),
		Steps: []resource.TestStep{{
			Config: config,
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("repeat_count"), knownvalue.Int64Exact(3)),
				statecheck.ExpectKnownValue(dataSource, tfjsonpath.New("repeat_delay_minutes"), knownvalue.Int64Exact(25)),
				statecheck.CompareValuePairs(dataSource, tfjsonpath.New("fallback_policy_id"),
					nightAddr, tfjsonpath.New("id"), compare.ValuesSame()),
			},
		}},
	})
}

func TestEscalationPolicyDataSource_errors(t *testing.T) {
	env := newEnv(t)
	duplicate := acctest.RandomName("esc-dup")
	env.Test(resource.TestCase{
		CheckDestroy: checkDestroyed(env),
		Steps: []resource.TestStep{
			{
				Config:      `data "mihari_escalation_policy" "x" {}`,
				ExpectError: words("Exactly one of these attributes must be configured"),
			},
			{
				Config: `
data "mihari_escalation_policy" "x" {
  id   = "0f0f0f0f-0000-4000-8000-00000000abcd"
  name = "both"
}`,
				ExpectError: words("Exactly one of these attributes must be configured"),
			},
			{
				Config:      `data "mihari_escalation_policy" "x" { id = "0f0f0f0f-0000-4000-8000-00000000abcd" }`,
				ExpectError: words("Escalation policy not found"),
			},
			{
				Config:      `data "mihari_escalation_policy" "x" { name = "` + acctest.RandomName("missing") + `" }`,
				ExpectError: words("Escalation policy not found"),
			},
			{
				// Names are not unique: an ambiguous name is an error.
				Config: fmt.Sprintf(`
resource "mihari_escalation_policy" "one" { name = %[1]q }
resource "mihari_escalation_policy" "two" { name = %[1]q }

data "mihari_escalation_policy" "x" {
  name       = %[1]q
  depends_on = [mihari_escalation_policy.one, mihari_escalation_policy.two]
}`, duplicate),
				ExpectError: words("Several escalation policies match"),
			},
		},
	})
}
