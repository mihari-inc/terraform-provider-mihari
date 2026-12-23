package escalation_test

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/mihari-inc/terraform-provider-mihari/internal/acctest"
	"github.com/mihari-inc/terraform-provider-mihari/internal/client"
	"github.com/mihari-inc/terraform-provider-mihari/internal/services/escalation"
)

// How a ladder ends when nobody acknowledges (ADR 0035): repeat_count and
// repeat_delay_minutes are only managed when set, like the API leaves them
// unchanged when a PATCH omits them; fallback_policy_id is a reference the
// configuration owns, cleared when unset.

// endingWith is the night policy and a one-step policy whose ladder ends as
// ladderEnd (its attributes, possibly none) says.
func endingWith(name, ladderEnd string) string {
	return nightPolicy(name) + fmt.Sprintf(`
resource "mihari_escalation_policy" "test" {
  name  = %q
  steps = [{ methods = ["email"], targets = [{ type = "everyone" }] }]
%s
}
`, name, ladderEnd)
}

// expectLadderEnd checks the repeat count and delay of the state, and a
// fallback that is null.
func expectLadderEnd(repeats, delay int64) []statecheck.StateCheck {
	return []statecheck.StateCheck{
		statecheck.ExpectKnownValue(policyAddr, tfjsonpath.New("repeat_count"), knownvalue.Int64Exact(repeats)),
		statecheck.ExpectKnownValue(policyAddr, tfjsonpath.New("repeat_delay_minutes"), knownvalue.Int64Exact(delay)),
		statecheck.ExpectKnownValue(policyAddr, tfjsonpath.New("fallback_policy_id"), knownvalue.Null()),
	}
}

// remoteLadderEnd checks how the stored policy ends; fallback "" is none.
func remoteLadderEnd(env *acctest.Env, repeats, delay int64, fallback *string) resource.TestCheckFunc {
	return checkRemote(env, func(p *escalation.EscalationPolicy) error {
		stored := ""
		if p.FallbackPolicyID != nil {
			stored = *p.FallbackPolicyID
		}
		if p.RepeatCount != repeats || p.RepeatDelayMinutes != delay || stored != *fallback {
			return fmt.Errorf("ladder end = %d, %d, %q; want %d, %d, %q",
				p.RepeatCount, p.RepeatDelayMinutes, stored, repeats, delay, *fallback)
		}
		return nil
	})
}

// readBackByName is a data source that reads the policy named name back:
// a configuration names its own policy through it, where a reference to the
// resource itself would be a cycle Terraform refuses first.
func readBackByName(name string) string {
	return fmt.Sprintf("data \"mihari_escalation_policy\" \"test\" {\n  name = %q\n}\n", name)
}

func TestEscalationPolicyResource_repeatAndFallback(t *testing.T) {
	env := newEnv(t)
	name := acctest.RandomName("esc-end")
	unset := endingWith(name, "")
	set := endingWith(name, `
  repeat_count         = 2
  repeat_delay_minutes = 15
  fallback_policy_id   = mihari_escalation_policy.night.id`)
	noRepeat := endingWith(name, "  repeat_count = 0")
	none := ""
	var nightID string

	env.Test(resource.TestCase{
		CheckDestroy: checkDestroyed(env),
		Steps: []resource.TestStep{
			{
				// Unset: the API's defaults, the steps run once.
				Config:            unset,
				ConfigStateChecks: expectLadderEnd(0, 10),
				Check:             resource.ComposeAggregateTestCheckFunc(acctest.CaptureID(nightAddr, &nightID), remoteLadderEnd(env, 0, 10, &none)),
			},
			noDiff(unset),
			importVerify(),
			{
				Config: set,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(policyAddr, plancheck.ResourceActionUpdate)},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(policyAddr, tfjsonpath.New("repeat_count"), knownvalue.Int64Exact(2)),
					statecheck.ExpectKnownValue(policyAddr, tfjsonpath.New("repeat_delay_minutes"), knownvalue.Int64Exact(15)),
					statecheck.CompareValuePairs(policyAddr, tfjsonpath.New("fallback_policy_id"),
						nightAddr, tfjsonpath.New("id"), compare.ValuesSame()),
				},
				Check: remoteLadderEnd(env, 2, 15, &nightID),
			},
			noDiff(set),
			importVerify(),
			{
				// Removed from the configuration: the fallback is cleared, the
				// repeats are kept as the API keeps what a PATCH leaves out.
				Config: unset,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(policyAddr, plancheck.ResourceActionUpdate)},
				},
				ConfigStateChecks: expectLadderEnd(2, 15),
				Check:             remoteLadderEnd(env, 2, 15, &none),
			},
			noDiff(unset),
			{
				Config:            noRepeat,
				ConfigStateChecks: expectLadderEnd(0, 15),
				Check:             remoteLadderEnd(env, 0, 15, &none),
			},
			noDiff(noRepeat),
		},
	})
}

// uiLadderEnd sets how the policy of id ends, as the web UI does, keeping
// the name and the one step endingWith gives it.
func uiLadderEnd(ctx context.Context, env *acctest.Env, id, name string, body escalation.PolicyRequest) error {
	body.Name = name
	body.Steps = []escalation.StepInput{{
		Kind:       escalation.StepKindPage,
		Targets:    []escalation.TargetInput{{Type: escalation.TargetEveryone}},
		Methods:    []string{"email"},
		ChannelIDs: []string{},
	}}
	_, err := escalation.UpdateEscalationPolicy(ctx, env.Client, id, body)
	return err
}

// TestEscalationPolicyResource_ladderEndSetInTheUI: repeats set in the web
// UI are kept without a diff while the configuration leaves them unset,
// even between a plan and its apply; a fallback set there is drift.
func TestEscalationPolicyResource_ladderEndSetInTheUI(t *testing.T) {
	env := newEnv(t)
	name := acctest.RandomName("esc-end")
	config := endingWith(name, "")
	renamed := endingWith(name+"-v2", "")
	var id, nightID string

	env.Test(resource.TestCase{
		CheckDestroy: checkDestroyed(env),
		Steps: []resource.TestStep{
			{Config: config, Check: resource.ComposeAggregateTestCheckFunc(acctest.CaptureID(policyAddr, &id), acctest.CaptureID(nightAddr, &nightID))},
			{
				PreConfig: func() {
					err := uiLadderEnd(context.Background(), env, id, name, escalation.PolicyRequest{
						RepeatCount: client.Value[int64](3), RepeatDelayMinutes: client.Value[int64](20),
					})
					if err != nil {
						t.Fatalf("repeats set in the UI: %v", err)
					}
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: expectLadderEnd(3, 20),
			},
			{
				PreConfig: func() {
					err := uiLadderEnd(context.Background(), env, id, name, escalation.PolicyRequest{
						FallbackPolicyID: client.Value(nightID),
					})
					if err != nil {
						t.Fatalf("fallback set in the UI: %v", err)
					}
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(policyAddr, plancheck.ResourceActionUpdate)},
				},
				ConfigStateChecks: expectLadderEnd(3, 20),
			},
			{
				Config: renamed,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectUnknownValue(policyAddr, tfjsonpath.New("repeat_count")),
					acctest.BetweenPlanAndApply("changing the repeats in the UI", func(ctx context.Context) error {
						return uiLadderEnd(ctx, env, id, name, escalation.PolicyRequest{RepeatCount: client.Value[int64](4)})
					}),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(policyAddr, tfjsonpath.New("name"), knownvalue.StringExact(name+"-v2")),
					statecheck.ExpectKnownValue(policyAddr, tfjsonpath.New("repeat_count"), knownvalue.Int64Exact(4)),
				},
			},
			noDiff(renamed),
		},
	})
}

// TestEscalationPolicyResource_fallbackDeletedIsDrift: deleting the fallback
// clears it on the platform; the plan puts it back.
func TestEscalationPolicyResource_fallbackDeletedIsDrift(t *testing.T) {
	env := newEnv(t)
	name := acctest.RandomName("esc-end")
	config := endingWith(name, "  fallback_policy_id = mihari_escalation_policy.night.id")
	var nightID string

	env.Test(resource.TestCase{
		CheckDestroy: checkDestroyed(env),
		Steps: []resource.TestStep{
			{Config: config, Check: acctest.CaptureID(nightAddr, &nightID)},
			{
				PreConfig: func() {
					if err := escalation.DeleteEscalationPolicy(context.Background(), env.Client, nightID); err != nil {
						t.Fatalf("out-of-band delete: %v", err)
					}
				},
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check:              resource.TestCheckNoResourceAttr(policyAddr, "fallback_policy_id"),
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
					statecheck.CompareValuePairs(policyAddr, tfjsonpath.New("fallback_policy_id"),
						nightAddr, tfjsonpath.New("id"), compare.ValuesSame()),
				},
			},
			noDiff(config),
		},
	})
}

// TestEscalationPolicyResource_ladderEndValidation: the ranges are checked
// at plan time, the fallback by the API, which refuses one that leads back
// to the policy.
func TestEscalationPolicyResource_ladderEndValidation(t *testing.T) {
	env := newEnv(t)
	name := acctest.RandomName("esc-end")
	const unknownUUID = "0f0f0f0f-0000-4000-8000-00000000abcd"
	invalid := func(ladderEnd string) string {
		return "resource \"mihari_escalation_policy\" \"test\" {\n  name = \"invalid\"\n" + ladderEnd + "\n}\n"
	}
	cases := []struct {
		config string
		err    *regexp.Regexp
	}{
		{invalid("repeat_count = 10"), words("value must be between 0 and 9, got: 10")},
		{invalid("repeat_count = -1"), words("value must be between 0 and 9, got: -1")},
		{invalid("repeat_delay_minutes = 0"), words("value must be between 1 and 10080, got: 0")},
		{invalid("repeat_delay_minutes = 10081"), words("value must be between 1 and 10080, got: 10081")},
		{invalid(`fallback_policy_id = "not-a-uuid"`), words("must be a UUID in lower-case")},
		{invalid(`fallback_policy_id = "` + unknownUUID + `"`),
			regexp.MustCompile(`answered\s+HTTP\s+400[\s\S]*No\s+escalation\s+policy\s+` + regexp.QuoteMeta(unknownUUID))},
	}
	steps := make([]resource.TestStep, 0, len(cases)+3)
	for _, testCase := range cases {
		steps = append(steps, resource.TestStep{Config: testCase.config, ExpectError: testCase.err})
	}

	fallsBackToNight := endingWith(name, "  fallback_policy_id = mihari_escalation_policy.night.id")
	readBack := readBackByName(name)
	nightFallingBack := readBack + fmt.Sprintf(`
resource "mihari_escalation_policy" "night" {
  name               = "%s-night"
  steps              = [{ methods = ["email"], targets = [{ type = "everyone" }] }]
  fallback_policy_id = data.mihari_escalation_policy.test.id
}

resource "mihari_escalation_policy" "test" {
  name               = %q
  steps              = [{ methods = ["email"], targets = [{ type = "everyone" }] }]
  fallback_policy_id = mihari_escalation_policy.night.id
}
`, name, name)
	itself := readBack + endingWith(name, "  fallback_policy_id = data.mihari_escalation_policy.test.id")
	steps = append(steps,
		resource.TestStep{Config: fallsBackToNight},
		resource.TestStep{
			Config: nightFallingBack,
			ExpectError: regexp.MustCompile(`The\s+fallback\s+leads\s+back\s+to\s+this\s+policy:\s+"` +
				regexp.QuoteMeta(name) + `-night"\s+→\s+"` + regexp.QuoteMeta(name) + `"\s+→\s+"` + regexp.QuoteMeta(name) + `-night"`),
		},
		resource.TestStep{Config: itself, ExpectError: words("A policy cannot fall back to itself.")},
	)
	env.Test(resource.TestCase{CheckDestroy: checkDestroyed(env), Steps: steps})
}
