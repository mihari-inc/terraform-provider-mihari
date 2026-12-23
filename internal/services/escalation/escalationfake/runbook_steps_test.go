package escalationfake_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/mihari-inc/terraform-provider-mihari/internal/services/escalation/escalationfake"
)

const scaleThePool = "- [ ] Scale the pool\n- [ ] Page the [DBA](mailto:dba@example.com)"

// runbookStep is a runbook step holding markdown, with more keys (extra
// starts with a comma).
func runbookStep(markdown, extra string) string {
	return `{"kind":"runbook","delayMinutes":0,"runbook":` + jsonString(markdown) + extra + `}`
}

func jsonString(text string) string {
	encoded, err := json.Marshal(text)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

func TestRunbookStepRoundTrip(t *testing.T) {
	h := newHarness(t)
	// What the provider sends: every key, empty or null but the runbook.
	const unpaged = `,"targets":[],"methods":[],"usesIncidentSeverity":false,"channelIds":[],"runPolicyId":null,` +
		`"rule":null,"handOffPolicyId":null`
	p := h.create(`{"name":"Runbook: Payments","steps":[` + everyoneNow + `,
		{"kind":"runbook","delayMinutes":5,"runbook":` + jsonString("\n \n"+scaleThePool+"\n\n  ") + unpaged + `},
		` + ruleStep(nights, "stop", "") + `]}`)

	if len(p.Steps) != 3 {
		t.Fatalf("steps = %+v", p.Steps)
	}
	step := p.Steps[1]
	if step.Kind != "runbook" || step.Position != 1 || step.DelayMinutes != 5 {
		t.Fatalf("runbook step = kind %q at %d after %d minutes", step.Kind, step.Position, step.DelayMinutes)
	}
	// It pages nobody: empty arrays, never null.
	if step.Targets == nil || len(step.Targets) != 0 || step.Methods == nil || len(step.Methods) != 0 ||
		step.ChannelIDs == nil || len(step.ChannelIDs) != 0 || step.UsesIncidentSeverity || step.RunPolicyID != nil ||
		string(step.Rule) != "null" || step.HandOffPolicyID != nil {
		t.Fatalf("runbook step pages: %+v", step)
	}
	// Stored without the blank lines above it nor the whitespace after it.
	if step.Runbook == nil || *step.Runbook != scaleThePool {
		t.Fatalf("runbook = %q, want %q", deref(step.Runbook), scaleThePool)
	}

	// Every step answers its runbook, null but on the runbook step.
	var raw struct {
		Steps []map[string]json.RawMessage `json:"steps"`
	}
	path := "/v1/escalation-policies/" + p.ID
	if err := h.do(http.MethodGet, path, "", &raw); err != nil {
		t.Fatal(err)
	}
	for index, answered := range raw.Steps {
		value, ok := answered["runbook"]
		if !ok {
			t.Fatalf("step %d has no runbook key: %v", index, answered)
		}
		if index != 1 && string(value) != "null" {
			t.Fatalf("step %d runbook = %s, want null", index, value)
		}
	}

	// The whole ladder is replaced by a PATCH: a runbook step alone, whose
	// first line keeps its indentation (Markdown reads a code block), and a
	// page step that sends a null runbook.
	var got struct {
		Steps []struct {
			Kind    string  `json:"kind"`
			Runbook *string `json:"runbook"`
		} `json:"steps"`
	}
	body := `{"steps":[` + runbookStep("\n    pg_ctl promote\n", "") + `,` +
		`{"delayMinutes":0,"targets":[{"type":"everyone"}],"runbook":null}]}`
	if err := h.do(http.MethodPatch, path, body, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Steps) != 2 || got.Steps[0].Kind != "runbook" || deref(got.Steps[0].Runbook) != "    pg_ctl promote" ||
		got.Steps[1].Runbook != nil {
		t.Fatalf("steps after PATCH = %+v", got.Steps)
	}
	if err := h.do(http.MethodPatch, path, `{"steps":[`+everyoneNow+`]}`, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Steps) != 1 || got.Steps[0].Kind != "page" || got.Steps[0].Runbook != nil {
		t.Fatalf("steps after the runbook step was removed = %+v", got.Steps)
	}

	// The limits are measured as sent, in UTF-16 code units: 5000 is the most.
	for _, markdown := range []string{strings.Repeat("a", 5000), strings.Repeat("🔥", 2500), "[empty]()", "`[x](javascript:void)`",
		"```\n[x](javascript:void)\ncurl https://user:pw@example.com\n```", "See https://grafana.example.com/d/payments.",
		"[wiki][w]\n\n[w]: https://wiki.example.com/payments"} {
		if err := h.do(http.MethodPatch, path, `{"steps":[`+runbookStep(markdown, "")+`]}`, nil); err != nil {
			t.Fatalf("runbook %.40q refused: %v", markdown, err)
		}
	}
}

func TestRunbookStepValidation(t *testing.T) {
	h := newHarness(t)
	other := h.create(`{"name":"Other","steps":[]}`)
	stops := `"rule":{"condition":` + nights + `,"action":"stop"}`
	unsafeLink := "links must be absolute http(s) URLs without credentials, or mailto: addresses: "

	cases := []struct{ step, fragment string }{
		// The DTO.
		{`{"kind":"playbook","delayMinutes":0,"runbook":"x"}`, "steps.0.kind must be one of: page, rule, runbook"},
		{`{"kind":"runbook","delayMinutes":0,"runbook":42}`, "steps.0.runbook must be text"},
		{`{"kind":"runbook","delayMinutes":0,"runbook":["x"]}`, "steps.0.runbook must be text"},
		{`{"kind":"runbook","runbook":"x"}`, "steps.0.delayMinutes must be an integer"},
		{`{"kind":"runbook","delayMinutes":0,"run_book":"x"}`, "property steps.0.run_book should not exist"},

		// Its Markdown: required, then the runbook limits.
		{`{"kind":"runbook","delayMinutes":0}`, "steps[0].runbook: required on a runbook step"},
		{`{"kind":"runbook","delayMinutes":0,"runbook":null}`, "steps[0].runbook: required on a runbook step"},
		{runbookStep("", ""), "steps[0].runbook: required on a runbook step"},
		{runbookStep(" \n\t\n ", ""), "steps[0].runbook: required on a runbook step"},
		{runbookStep(strings.Repeat("a", 5001), ""), "steps[0].runbook: must be at most 5000 characters"},
		{runbookStep(strings.Repeat("🔥", 2501), ""), "steps[0].runbook: must be at most 5000 characters"},
		{runbookStep("- [ ] [Fail over](javascript:alert(1))", ""), "steps[0].runbook: " + unsafeLink + "javascript:alert(1)"},
		{runbookStep("![graph](/img/payments.png)", ""), "steps[0].runbook: " + unsafeLink + "/img/payments.png"},
		{runbookStep("<ftp://files.example.com/dump>", ""), "steps[0].runbook: " + unsafeLink + "ftp://files.example.com/dump"},
		{runbookStep("[wiki][w]\n\n[w]: //wiki/payments", ""), "steps[0].runbook: " + unsafeLink + "//wiki/payments"},
		{runbookStep("Open https://ops:secret@grafana.example.com/d", ""),
			"steps[0].runbook: " + unsafeLink + "https://ops:secret@grafana.example.com/d"},
		// The first link refused is named.
		{runbookStep("[ok](https://ok.example.com) [db](file:///etc/db) [b](data:x)", ""), "steps[0].runbook: " + unsafeLink + "file:///etc/db"},

		// A runbook step pages nobody, runs no policy and tests no rule.
		{runbookStep("x", `,"targets":[{"type":"everyone"}]`), "steps[0].targets: must be empty on a runbook step"},
		{runbookStep("x", `,"methods":["email"]`), "steps[0].methods: must be empty on a runbook step"},
		{runbookStep("x", `,"channelIds":["`+channelA+`"]`), "steps[0].channelIds: must be empty on a runbook step"},
		{runbookStep("x", `,"usesIncidentSeverity":true`), "steps[0].usesIncidentSeverity: must be false on a runbook step"},
		{runbookStep("x", `,"runPolicyId":"`+other.ID+`"`), "steps[0].runPolicyId: must be empty on a runbook step"},
		{runbookStep("x", `,`+stops), "steps[0].rule: must be empty on a runbook step"},
		{runbookStep("x", `,"handOffPolicyId":"`+other.ID+`"`), "steps[0].handOffPolicyId: must be empty on a runbook step"},

		// Only a runbook step holds a runbook, an empty one included.
		{`{"delayMinutes":0,"targets":[{"type":"everyone"}],"runbook":"x"}`, "steps[0].runbook: must be empty on a page step"},
		{`{"kind":"page","delayMinutes":0,"targets":[{"type":"everyone"}],"runbook":""}`, "steps[0].runbook: must be empty on a page step"},
		{`{"delayMinutes":0,"runPolicyId":"` + other.ID + `","runbook":"x"}`, "steps[0].runbook: must be empty on a page step"},
		{`{"kind":"rule","delayMinutes":0,` + stops + `,"runbook":"x"}`, "steps[0].runbook: must be empty on a rule step"},
	}
	for _, testCase := range cases {
		err := h.do(http.MethodPost, "/v1/escalation-policies", `{"name":"x","steps":[`+testCase.step+`]}`, nil)
		expectError(t, err, http.StatusBadRequest, testCase.fragment)
	}

	// Whatever a runbook step sends as targets, but nothing or an empty list,
	// is refused by the rule of runbook steps: the targets are not read.
	for _, targets := range []string{`"everyone"`, `{}`, `[{"type":"group"}]`, `[{"type":"user"}]`} {
		err := h.do(http.MethodPost, "/v1/escalation-policies", `{"name":"x","steps":[`+runbookStep("x", `,"targets":`+targets)+`]}`, nil)
		expectOnly(t, err, http.StatusBadRequest, "steps[0].targets: must be empty on a runbook step", "steps.0.targets")
	}

	// One runbook step per policy: every one after the first is named.
	err := h.do(http.MethodPost, "/v1/escalation-policies", `{"name":"x","steps":[`+
		runbookStep("a", "")+`,`+everyoneNow+`,`+runbookStep("b", "")+`,`+runbookStep("c", "")+`]}`, nil)
	expectError(t, err, http.StatusBadRequest, "steps[2].kind: a policy has at most one runbook step")
	expectOnly(t, err, http.StatusBadRequest, "steps[3].kind: a policy has at most one runbook step", "steps[0].kind")
	if n := escalationfake.Count(h.f); n != 1 {
		t.Fatalf("%d policies, want only the one made first: invalid requests created some", n)
	}
}

// TestRunbookStepOnFree: a paid method on a runbook step is a step of the
// wrong shape (400), not a method to pay for (403).
func TestRunbookStepOnFree(t *testing.T) {
	h := newHarness(t)
	escalationfake.SetPlan(h.f, escalationfake.PlanFree)
	err := h.do(http.MethodPost, "/v1/escalation-policies", `{"name":"x","steps":[`+runbookStep("x", `,"methods":["sms"]`)+`]}`, nil)
	expectError(t, err, http.StatusBadRequest, "steps[0].methods: must be empty on a runbook step")
	if p := h.create(`{"name":"Runbook","steps":[` + runbookStep(scaleThePool, "") + `]}`); deref(p.Steps[0].Runbook) != scaleThePool {
		t.Fatalf("runbook step on Free = %+v", p.Steps[0])
	}
}

// TestRunbookOnlyPolicyOnFree: a policy that holds only its runbook step does
// not count toward the Free plan's one policy (ADR 0047); it counts once it
// gets another step.
func TestRunbookOnlyPolicyOnFree(t *testing.T) {
	h := newHarness(t)
	escalationfake.SetPlan(h.f, escalationfake.PlanFree)
	h.create(`{"name":"P","steps":[{"delayMinutes":0,"targets":[{"type":"everyone"}],"methods":["email"]}]}`)

	runbook := h.create(`{"name":"Runbook: DB","steps":[` + runbookStep(scaleThePool, "") + `]}`)
	paging := `{"steps":[` + runbookStep(scaleThePool, "") + `,{"delayMinutes":0,"targets":[{"type":"everyone"}],"methods":["email"]}]}`
	expectError(t, h.do(http.MethodPatch, "/v1/escalation-policies/"+runbook.ID, paging, nil),
		http.StatusForbidden, "limit (1) on the Free plan")
	if err := h.do(http.MethodPatch, "/v1/escalation-policies/"+runbook.ID, `{"steps":[`+runbookStep("Fixed", "")+`]}`, nil); err != nil {
		t.Fatalf("runbook fix refused: %v", err)
	}
}

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}
