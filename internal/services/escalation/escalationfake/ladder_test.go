package escalationfake_test

import (
	"encoding/json"
	"net/http"
	"testing"
)

// ladderEnd is how a policy ends when nobody acknowledges (ADR 0035).
type ladderEnd struct {
	ID                 string  `json:"id"`
	RepeatCount        int     `json:"repeatCount"`
	RepeatDelayMinutes int     `json:"repeatDelayMinutes"`
	FallbackPolicyID   *string `json:"fallbackPolicyId"`
	UsedBy             struct {
		EscalationPolicies int `json:"escalationPolicies"`
	} `json:"usedBy"`
}

func TestRepeatAndFallback(t *testing.T) {
	h := newHarness(t)
	var a, b ladderEnd
	if err := h.do(http.MethodPost, "/v1/escalation-policies", `{"name":"A","steps":[]}`, &a); err != nil {
		t.Fatal(err)
	}
	if a.RepeatCount != 0 || a.RepeatDelayMinutes != 10 || a.FallbackPolicyID != nil {
		t.Fatalf("defaults = %+v", a)
	}
	body := `{"name":"B","steps":[],"repeatCount":2,"repeatDelayMinutes":15,"fallbackPolicyId":"` + a.ID + `"}`
	if err := h.do(http.MethodPost, "/v1/escalation-policies", body, &b); err != nil {
		t.Fatal(err)
	}
	if b.RepeatCount != 2 || b.RepeatDelayMinutes != 15 || b.FallbackPolicyID == nil || *b.FallbackPolicyID != a.ID {
		t.Fatalf("created = %+v", b)
	}
	if err := h.do(http.MethodGet, "/v1/escalation-policies/"+a.ID, "", &a); err != nil || a.UsedBy.EscalationPolicies != 1 {
		t.Fatalf("usedBy = %+v, %v", a.UsedBy, err)
	}

	pathA := "/v1/escalation-policies/" + a.ID
	cases := []struct{ body, fragment string }{
		{`{"fallbackPolicyId":"` + a.ID + `"}`, "A policy cannot fall back to itself."},
		{`{"fallbackPolicyId":"` + b.ID + `"}`, `leads back to this policy: "A" → "B" → "A".`},
		{`{"fallbackPolicyId":"0f0f0f0f-0000-4000-8000-00000000abcd"}`, "in this organization."},
		{`{"fallbackPolicyId":"nope"}`, "fallbackPolicyId must be a UUID"},
		{`{"repeatCount":10}`, "repeatCount must not be greater than 9"},
		{`{"repeatCount":null}`, "repeatCount must be an integer number"},
		{`{"repeatDelayMinutes":0}`, "repeatDelayMinutes must not be less than 1"},
	}
	for _, c := range cases {
		expectError(t, h.do(http.MethodPatch, pathA, c.body, nil), http.StatusBadRequest, c.fragment)
	}

	// Deleting the fallback clears it (ON DELETE SET NULL).
	if err := h.do(http.MethodDelete, pathA, "", nil); err != nil {
		t.Fatal(err)
	}
	if err := h.do(http.MethodGet, "/v1/escalation-policies/"+b.ID, "", &b); err != nil || b.FallbackPolicyID != nil {
		t.Fatalf("fallback after delete = %v, %v", b.FallbackPolicyID, err)
	}
}

func TestRunAnotherPolicy(t *testing.T) {
	h := newHarness(t)
	var a, b, c ladderEnd
	for _, p := range []struct {
		name string
		out  *ladderEnd
	}{{"A", &a}, {"B", &b}} {
		if err := h.do(http.MethodPost, "/v1/escalation-policies", `{"name":"`+p.name+`","steps":[]}`, p.out); err != nil {
			t.Fatal(err)
		}
	}
	runs := func(id string) string {
		return `{"steps":[{"delayMinutes":5,"runPolicyId":"` + id + `"}]}`
	}
	var stored struct {
		Steps []struct {
			Kind        string          `json:"kind"`
			Targets     []any           `json:"targets"`
			Methods     []any           `json:"methods"`
			RunPolicyID *string         `json:"runPolicyId"`
			Rule        json.RawMessage `json:"rule"`
		} `json:"steps"`
	}
	if err := h.do(http.MethodPatch, "/v1/escalation-policies/"+b.ID, runs(a.ID), &stored); err != nil {
		t.Fatal(err)
	}
	// A step that runs a policy is a page step that pages nobody itself.
	if len(stored.Steps) != 1 || stored.Steps[0].RunPolicyID == nil || *stored.Steps[0].RunPolicyID != a.ID ||
		stored.Steps[0].Kind != "page" || string(stored.Steps[0].Rule) != "null" ||
		len(stored.Steps[0].Targets) != 0 || len(stored.Steps[0].Methods) != 0 {
		t.Fatalf("stored step = %+v", stored.Steps)
	}
	if err := h.do(http.MethodGet, "/v1/escalation-policies/"+a.ID, "", &a); err != nil || a.UsedBy.EscalationPolicies != 1 {
		t.Fatalf("usedBy = %+v, %v", a.UsedBy, err)
	}
	// C falls back to A and runs it: counted once.
	body := `{"name":"C","fallbackPolicyId":"` + a.ID + `","steps":[{"delayMinutes":0,"runPolicyId":"` + a.ID + `"}]}`
	if err := h.do(http.MethodPost, "/v1/escalation-policies", body, &c); err != nil {
		t.Fatal(err)
	}
	if err := h.do(http.MethodGet, "/v1/escalation-policies/"+a.ID, "", &a); err != nil || a.UsedBy.EscalationPolicies != 2 {
		t.Fatalf("usedBy = %+v, %v", a.UsedBy, err)
	}

	pathA := "/v1/escalation-policies/" + a.ID
	cases := []struct{ body, fragment string }{
		{runs(a.ID), "steps[0].runPolicyId: A policy cannot run itself."},
		{runs(b.ID), `steps[0].runPolicyId: The policy it runs leads back to this one: "A" → "B" → "A".`},
		{`{"fallbackPolicyId":"` + b.ID + `"}`, `fallbackPolicyId The fallback leads back to this policy: "A" → "B" → "A".`},
		{runs("0f0f0f0f-0000-4000-8000-00000000abcd"), "unknown escalation policy"},
		{`{"steps":[{"delayMinutes":0,"runPolicyId":"nope"}]}`, "steps.0.runPolicyId must be a UUID"},
		{`{"steps":[{"delayMinutes":0,"runPolicyId":"` + b.ID + `","targets":[{"type":"everyone"}],"methods":["email"]}]}`,
			"steps[0].targets: a step that runs a policy pages no target"},
		{`{"steps":[{"delayMinutes":0,"runPolicyId":"` + b.ID + `","methods":["email"]}]}`,
			"steps[0].methods: a step that runs a policy has no method"},
		{`{"steps":[{"delayMinutes":0,"runPolicyId":"` + b.ID + `","usesIncidentSeverity":true}]}`,
			"steps[0].usesIncidentSeverity: a step that runs a policy does not page with a severity"},
		{`{"steps":[{"delayMinutes":0,"runPolicyId":"` + b.ID + `","channelIds":["` + channelA + `"]}]}`,
			"steps[0].channelIds: a step that runs a policy posts to no channel"},
		// A run step is a page step: it carries no rule and no hand-off.
		{`{"steps":[{"kind":"page","delayMinutes":0,"runPolicyId":"` + b.ID + `","handOffPolicyId":"` + b.ID + `"}]}`,
			"steps[0].handOffPolicyId: must be empty on a page step"},
		{`{"steps":[{"delayMinutes":0,"runPolicyId":"` + b.ID + `","rule":{"condition":` + nights + `,"action":"stop"}}]}`,
			"steps[0].rule: must be empty on a page step"},
		// A rule step runs a policy only when its action is `run` (ADR 0058).
		{`{"steps":[{"kind":"rule","delayMinutes":0,"runPolicyId":"` + b.ID + `","rule":{"condition":` + nights + `,"action":"stop"}}]}`,
			"steps[0].runPolicyId: must be empty when the rule stops the escalation"},
	}
	for _, tc := range cases {
		expectError(t, h.do(http.MethodPatch, pathA, tc.body, nil), http.StatusBadRequest, tc.fragment)
	}

	// Deleting the policy a step runs leaves the step waiting (ON DELETE SET NULL).
	if err := h.do(http.MethodDelete, pathA, "", nil); err != nil {
		t.Fatal(err)
	}
	if err := h.do(http.MethodGet, "/v1/escalation-policies/"+b.ID, "", &stored); err != nil || stored.Steps[0].RunPolicyID != nil {
		t.Fatalf("step after delete = %+v, %v", stored.Steps, err)
	}
}

// TestUsedByCountsEveryReferencingPolicy: a policy is used by the policies
// that fall back to it, run it or hand off to it in a rule, each once.
func TestUsedByCountsEveryReferencingPolicy(t *testing.T) {
	h := newHarness(t)
	var target, other ladderEnd
	if err := h.do(http.MethodPost, "/v1/escalation-policies", `{"name":"Target","steps":[]}`, &target); err != nil {
		t.Fatal(err)
	}
	// Falls back to Target and hands off to it: one policy.
	body := `{"name":"Day","fallbackPolicyId":"` + target.ID + `","steps":[` + ruleStep(nights, "hand_off", target.ID) + `]}`
	if err := h.do(http.MethodPost, "/v1/escalation-policies", body, &other); err != nil {
		t.Fatal(err)
	}
	body = `{"name":"Night","steps":[` + ruleStep(nights, "hand_off", target.ID) + `]}`
	if err := h.do(http.MethodPost, "/v1/escalation-policies", body, &other); err != nil {
		t.Fatal(err)
	}
	if err := h.do(http.MethodGet, "/v1/escalation-policies/"+target.ID, "", &target); err != nil || target.UsedBy.EscalationPolicies != 2 {
		t.Fatalf("usedBy = %+v, %v", target.UsedBy, err)
	}
	// A hand-off closes no loop: Target may run a policy that hands off to it.
	if err := h.do(http.MethodPatch, "/v1/escalation-policies/"+target.ID,
		`{"steps":[{"delayMinutes":0,"runPolicyId":"`+other.ID+`"}]}`, nil); err != nil {
		t.Fatalf("run of a policy handing off back refused: %v", err)
	}
}
