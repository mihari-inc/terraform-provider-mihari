package escalationfake_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/mihari-inc/terraform-provider-mihari/internal/acctest"
	"github.com/mihari-inc/terraform-provider-mihari/internal/client"
	"github.com/mihari-inc/terraform-provider-mihari/internal/services/escalation/escalationfake"
)

const (
	scheduleID = "5c4ed01e-0000-4000-8000-000000000001"
	teamID     = "7ea70000-0000-4000-8000-000000000001"
	channelA   = "c4a77e10-0000-4000-8000-00000000000a"
	channelB   = "c4a77e10-0000-4000-8000-00000000000b"
)

type policyView struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Description *string `json:"description"`
	Steps       []struct {
		Position     int    `json:"position"`
		Kind         string `json:"kind"`
		DelayMinutes int    `json:"delayMinutes"`
		Targets      []struct {
			Type  string  `json:"type"`
			ID    *string `json:"id"`
			Label string  `json:"label"`
		} `json:"targets"`
		Methods              []string `json:"methods"`
		UsesIncidentSeverity bool     `json:"usesIncidentSeverity"`
		ChannelIDs           []string `json:"channelIds"`
		// Rule is kept raw: the tests assert the exact keys of a condition.
		Rule            json.RawMessage `json:"rule"`
		HandOffPolicyID *string         `json:"handOffPolicyId"`
		RunPolicyID     *string         `json:"runPolicyId"`
		Runbook         *string         `json:"runbook"`
	} `json:"steps"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

type harness struct {
	t          *testing.T
	f          *acctest.FakeAPI
	c          *client.Client
	channels   map[string]string
	teams      map[string]string
	severities map[string]string
}

// newHarness starts a fake with the escalation routes plus stand-ins for the
// lookups other domains register (one schedule, two channels, one team, two
// severities).
func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{
		t:          t,
		channels:   map[string]string{channelA: "ops-slack", channelB: "ops-mail"},
		teams:      map[string]string{teamID: "Payments"},
		severities: map[string]string{severityLow: "Low", severityHigh: "High"},
	}
	h.f = acctest.NewFakeAPI(t, escalationfake.Register, func(f *acctest.FakeAPI) {
		f.RegisterLookup("on_call_schedule", func(id string) (string, bool) { return "Primary", id == scheduleID })
		f.RegisterLookup("notification_channel", func(id string) (string, bool) {
			name, ok := h.channels[id]
			return name, ok
		})
		f.RegisterLookup("team", func(id string) (string, bool) {
			name, ok := h.teams[id]
			return name, ok
		})
		f.RegisterLookup("severity", func(id string) (string, bool) {
			name, ok := h.severities[id]
			return name, ok
		})
	})
	c, err := client.New(client.Config{BaseURL: h.f.URL, Token: h.f.Token, MaxRetries: -1})
	if err != nil {
		t.Fatal(err)
	}
	h.c = c
	return h
}

func (h *harness) do(method, path, body string, out any) error {
	h.t.Helper()
	var payload any
	if body != "" {
		payload = json.RawMessage(body)
	}
	return h.c.Do(context.Background(), method, path, nil, payload, out)
}

func (h *harness) create(body string) policyView {
	h.t.Helper()
	var p policyView
	if err := h.do(http.MethodPost, "/v1/escalation-policies", body, &p); err != nil {
		h.t.Fatalf("create: %v", err)
	}
	return p
}

func expectError(t *testing.T, err error, status int, fragment string) {
	t.Helper()
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != status {
		t.Fatalf("err = %v, want HTTP %d", err, status)
	}
	if !strings.Contains(strings.Join(apiErr.Messages, "\n"), fragment) {
		t.Fatalf("messages %q do not mention %q", apiErr.Messages, fragment)
	}
}

// expectOnly is expectError for an answer that says fragment and nothing of
// later: a check that runs after the one that refused was not reached.
func expectOnly(t *testing.T, err error, status int, fragment, later string) {
	t.Helper()
	expectError(t, err, status, fragment)
	var apiErr *client.APIError
	if errors.As(err, &apiErr) && strings.Contains(strings.Join(apiErr.Messages, "\n"), later) {
		t.Fatalf("messages %q mention %q, which is checked later", apiErr.Messages, later)
	}
}

func TestCreateNormalizesAndResolves(t *testing.T) {
	h := newHarness(t)
	p := h.create(`{"name":"  Payments  ","description":"","steps":[
		{"delayMinutes":0,"targets":[{"type":"schedule","id":"` + scheduleID + `"},{"type":"user","id":"` + acctest.FakeOwnerUserID + `"},{"type":"everyone"}],
		 "methods":["push","email","call"],"channelIds":["` + channelB + `","` + channelA + `"]},
		{"delayMinutes":15,"targets":[{"type":"everyone","id":null}]}]}`)

	if p.Name != "Payments" || p.Description != nil || p.CreatedAt == "" || p.CreatedAt != p.UpdatedAt {
		t.Fatalf("policy = %+v", p)
	}
	if len(p.Steps) != 2 || p.Steps[0].Position != 0 || p.Steps[1].Position != 1 || p.Steps[1].DelayMinutes != 15 {
		t.Fatalf("steps = %+v", p.Steps)
	}
	var labels []string
	for _, tg := range p.Steps[0].Targets {
		labels = append(labels, tg.Label)
	}
	if !reflect.DeepEqual(labels, []string{"Primary", "Olivia Owner", "Everyone on-call"}) {
		t.Fatalf("labels = %v", labels)
	}
	if p.Steps[0].Targets[2].ID != nil {
		t.Fatalf("everyone id = %v", *p.Steps[0].Targets[2].ID)
	}
	if !reflect.DeepEqual(p.Steps[0].Methods, []string{"call", "email", "push"}) {
		t.Fatalf("methods = %v", p.Steps[0].Methods)
	}
	if !reflect.DeepEqual(p.Steps[0].ChannelIDs, []string{channelA, channelB}) {
		t.Fatalf("channelIds = %v", p.Steps[0].ChannelIDs)
	}
	if p.Steps[1].Methods == nil || p.Steps[1].ChannelIDs == nil {
		t.Fatalf("arrays must be [] not null: %+v", p.Steps[1])
	}
	// A step sent without `kind` is a page step: no rule, no hand-off, no
	// policy to run.
	for _, step := range p.Steps {
		if step.Kind != "page" || string(step.Rule) != "null" || step.HandOffPolicyID != nil || step.RunPolicyID != nil {
			t.Fatalf("page step = kind %q, rule %s, handOffPolicyId %v", step.Kind, step.Rule, step.HandOffPolicyID)
		}
	}

	// Lookups and referrers for the other domains.
	if name, ok := h.f.Lookup("escalation_policy", p.ID); !ok || name != "Payments" {
		t.Fatalf("lookup = %q, %v", name, ok)
	}
	var refs []string
	h.f.Do(func() { refs = h.f.ReferencedBy("on_call_schedule", scheduleID) })
	if !reflect.DeepEqual(refs, []string{"Payments"}) {
		t.Fatalf("referrers = %v", refs)
	}
}

func TestCreateValidation(t *testing.T) {
	h := newHarness(t)
	const unknown = "0f0f0f0f-0000-4000-8000-00000000abcd"
	step := func(s string) string { return `{"name":"x","steps":[` + s + `]}` }
	cases := []struct{ body, fragment string }{
		{`{"steps":[]}`, "name should not be null"},
		{`{"name":"   ","steps":[]}`, "name should not be empty"},
		{`{"name":"x"}`, "steps must be an array"},
		{`{"name":"x","steps":[],"color":"red"}`, "property color should not exist"},
		{step(`{"order":0,"delayMinutes":0,"targets":[{"type":"everyone"}]}`), "property steps.0.order should not exist"},
		{step(`{"delayMinutes":0,"targets":[{"type":"everyone","label":"All"}]}`), "property steps.0.targets.0.label should not exist"},
		{step(`{"targets":[{"type":"everyone"}]}`), "steps.0.delayMinutes must be an integer"},
		{step(`{"delayMinutes":10081,"targets":[{"type":"everyone"}]}`), "between 0 and 10080"},
		{step(`{"delayMinutes":0,"targets":[]}`), "steps.0.targets should not be empty"},
		{step(`{"delayMinutes":0,"targets":[{"type":"group"}]}`), "steps.0.targets.0.type must be one of"},
		{step(`{"delayMinutes":0,"targets":[{"type":"team"}]}`), "steps.0.targets.0.id is required for a team target"},
		{step(`{"delayMinutes":0,"targets":[{"type":"user"}]}`), "steps.0.targets.0.id is required"},
		{step(`{"delayMinutes":0,"targets":[{"type":"everyone","id":"` + unknown + `"}]}`), "must be null or absent"},
		{step(`{"delayMinutes":0,"targets":[{"type":"user","id":"nope"}]}`), "steps.0.targets.0.id must be a UUID"},
		{step(`{"delayMinutes":0,"targets":[{"type":"everyone"}],"methods":["email","email"]}`), "must be unique"},
		{step(`{"delayMinutes":0,"targets":[{"type":"everyone"}],"methods":["pager"]}`), "must be one of call, sms, email, push"},
		{step(`{"delayMinutes":0,"targets":[{"type":"everyone"}],"channelIds":["nope"]}`), "must be a UUID"},
		{step(`{"delayMinutes":0,"targets":[{"type":"everyone"}],"usesIncidentSeverity":"yes"}`), "steps.0.usesIncidentSeverity must be a boolean"},
		{step(`{"delayMinutes":0,"targets":[{"type":"everyone"}],"methods":["email"],"usesIncidentSeverity":true}`),
			"steps[0].methods: must be empty when the step uses the incident's severity"},
		{step(`{"delayMinutes":0,"targets":[{"type":"user","id":"` + unknown + `"}]}`), "steps[0].targets[0].id: unknown user " + unknown},
		{step(`{"delayMinutes":0,"targets":[{"type":"user","id":"` + acctest.FakeOwnerUserID + `"},{"type":"schedule","id":"` + unknown + `"}]}`),
			"steps[0].targets[1].id: unknown on-call schedule " + unknown},
		{step(`{"delayMinutes":0,"targets":[{"type":"team","id":"` + unknown + `"}]}`), "steps[0].targets[0].id: unknown team " + unknown},
		{step(`{"delayMinutes":0,"targets":[{"type":"everyone"}],"channelIds":["` + unknown + `"]}`),
			"steps[0].channelIds[0]: unknown notification channel " + unknown},
	}
	for _, c := range cases {
		err := h.do(http.MethodPost, "/v1/escalation-policies", c.body, nil)
		expectError(t, err, http.StatusBadRequest, c.fragment)
	}
	if n := escalationfake.Count(h.f); n != 0 {
		t.Fatalf("%d policies created by invalid requests", n)
	}

	many := make([]string, 21)
	for i := range many {
		many[i] = `{"delayMinutes":0,"targets":[{"type":"everyone"}]}`
	}
	err := h.do(http.MethodPost, "/v1/escalation-policies", `{"name":"x","steps":[`+strings.Join(many, ",")+`]}`, nil)
	expectError(t, err, http.StatusBadRequest, "no more than 20 elements")
}

func TestPatchSemantics(t *testing.T) {
	h := newHarness(t)
	p := h.create(`{"name":"P","description":"keep","steps":[{"delayMinutes":5,"targets":[{"type":"everyone"}],"methods":["email"]}]}`)
	path := "/v1/escalation-policies/" + p.ID

	var got policyView
	if err := h.do(http.MethodPatch, path, `{"name":"Renamed"}`, &got); err != nil {
		t.Fatal(err)
	}
	if got.Name != "Renamed" || got.Description == nil || *got.Description != "keep" || len(got.Steps) != 1 {
		t.Fatalf("absent keys must be unchanged: %+v", got)
	}
	if got.UpdatedAt == p.UpdatedAt || got.CreatedAt != p.CreatedAt {
		t.Fatalf("timestamps: created %s→%s updated %s→%s", p.CreatedAt, got.CreatedAt, p.UpdatedAt, got.UpdatedAt)
	}

	if err := h.do(http.MethodPatch, path, `{"description":null,"steps":[]}`, &got); err != nil {
		t.Fatal(err)
	}
	if got.Description != nil || len(got.Steps) != 0 {
		t.Fatalf("null must clear and steps must be replaced: %+v", got)
	}

	expectError(t, h.do(http.MethodPatch, path, `{"name":null}`, nil), http.StatusBadRequest, "name should not be null")
	expectError(t, h.do(http.MethodPatch, path, `{"steps":null}`, nil), http.StatusBadRequest, "steps must be an array")
	expectError(t, h.do(http.MethodPatch, "/v1/escalation-policies/nope", `{}`, nil), http.StatusBadRequest, "uuid is expected")
	expectError(t, h.do(http.MethodPatch, "/v1/escalation-policies/0f0f0f0f-0000-4000-8000-00000000abcd", `{}`, nil),
		http.StatusNotFound, "not found")
}

func TestListGetDelete(t *testing.T) {
	h := newHarness(t)
	b := h.create(`{"name":"B","steps":[]}`)
	h.create(`{"name":"A","steps":[]}`)
	h.create(`{"name":"B","steps":[]}`)

	var all []policyView
	if err := h.do(http.MethodGet, "/v1/escalation-policies", "", &all); err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || all[0].Name != "A" || all[1].Name != "B" {
		t.Fatalf("list = %+v", all)
	}
	var named []policyView
	if err := h.c.Get(context.Background(), "/v1/escalation-policies", map[string][]string{"name": {"B"}}, &named); err != nil {
		t.Fatal(err)
	}
	if len(named) != 2 {
		t.Fatalf("?name=B = %d policies, want 2", len(named))
	}

	path := "/v1/escalation-policies/" + b.ID
	var one policyView
	if err := h.do(http.MethodGet, path, "", &one); err != nil || one.ID != b.ID {
		t.Fatalf("get = %+v, %v", one, err)
	}
	if err := h.do(http.MethodDelete, path, "", nil); err != nil {
		t.Fatal(err)
	}
	expectError(t, h.do(http.MethodGet, path, "", nil), http.StatusNotFound, "not found")
	expectError(t, h.do(http.MethodDelete, path, "", nil), http.StatusNotFound, "not found")
	expectError(t, h.do(http.MethodGet, "/v1/escalation-policies/nope", "", nil), http.StatusBadRequest, "uuid is expected")
}

func TestFreePlan(t *testing.T) {
	h := newHarness(t)
	escalationfake.SetPlan(h.f, escalationfake.PlanFree)
	sms := `{"name":"P","steps":[{"delayMinutes":0,"targets":[{"type":"everyone"}],"methods":["sms"]}]}`
	expectError(t, h.do(http.MethodPost, "/v1/escalation-policies", sms, nil), http.StatusForbidden, "Platform feature")

	p := h.create(`{"name":"P","steps":[{"delayMinutes":0,"targets":[{"type":"everyone"}],"methods":["email"]}]}`)
	expectError(t, h.do(http.MethodPost, "/v1/escalation-policies", `{"name":"Q","steps":[]}`, nil),
		http.StatusForbidden, "limit (1) on the Free plan")
	expectError(t, h.do(http.MethodPatch, "/v1/escalation-policies/"+p.ID, sms, nil), http.StatusForbidden, "Platform feature")

	// A paid method the policy already carries (set while on Platform) is grandfathered.
	escalationfake.SetPlan(h.f, escalationfake.PlanPlatform)
	if err := h.do(http.MethodPatch, "/v1/escalation-policies/"+p.ID, sms, nil); err != nil {
		t.Fatal(err)
	}
	escalationfake.SetPlan(h.f, escalationfake.PlanFree)
	if err := h.do(http.MethodPatch, "/v1/escalation-policies/"+p.ID, sms, nil); err != nil {
		t.Fatalf("grandfathered sms refused: %v", err)
	}
}

func TestServerSideCascades(t *testing.T) {
	h := newHarness(t)
	p := h.create(`{"name":"P","steps":[{"delayMinutes":0,"channelIds":["` + channelA + `","` + channelB + `"],
		"targets":[{"type":"user","id":"` + acctest.FakeOwnerUserID + `"},{"type":"user","id":"` + acctest.FakeResponderID + `"}]}]}`)

	h.f.Do(func() {
		delete(h.channels, channelB)
		members := h.f.Members[:0:0]
		for _, m := range h.f.Members {
			if m.Email != acctest.FakeResponderEmail {
				members = append(members, m)
			}
		}
		h.f.Members = members
	})

	var got policyView
	if err := h.do(http.MethodGet, "/v1/escalation-policies/"+p.ID, "", &got); err != nil {
		t.Fatal(err)
	}
	st := got.Steps[0]
	if !reflect.DeepEqual(st.ChannelIDs, []string{channelA}) || len(st.Targets) != 1 || *st.Targets[0].ID != acctest.FakeOwnerUserID {
		t.Fatalf("after offboarding and channel deletion: %+v", st)
	}
}

func TestTeamTargets(t *testing.T) {
	h := newHarness(t)
	p := h.create(`{"name":"P","steps":[{"delayMinutes":0,
		"targets":[{"type":"team","id":"` + teamID + `"},{"type":"user","id":"` + acctest.FakeOwnerUserID + `"}]}]}`)
	if tg := p.Steps[0].Targets[0]; tg.Type != "team" || tg.Label != "Payments" || *tg.ID != teamID {
		t.Fatalf("team target = %+v", tg)
	}

	// Deleting the team takes it out of every step server-side.
	h.f.Do(func() { delete(h.teams, teamID) })
	var got policyView
	if err := h.do(http.MethodGet, "/v1/escalation-policies/"+p.ID, "", &got); err != nil {
		t.Fatal(err)
	}
	if st := got.Steps[0]; len(st.Targets) != 1 || st.Targets[0].Type != "user" {
		t.Fatalf("after team deletion: %+v", st)
	}
}

const (
	severityLow  = "5e7e0000-0000-4000-8000-000000000001"
	severityHigh = "5e7e0000-0000-4000-8000-000000000002"

	nights      = `{"type":"time","timezone":"Europe/Paris","days":["MO","TU","WE","TH","FR"],"from":"20:00","to":"08:00"}`
	everyoneNow = `{"delayMinutes":0,"targets":[{"type":"everyone"}],"methods":["email"]}`
)

// runRule is a `run` rule step (ADR 0058) running the policy runs, or none.
func runRule(runs string) string {
	step := `{"kind":"rule","delayMinutes":0,"rule":{"condition":` + nights + `,"action":"run"}`
	if runs != "" {
		step += `,"runPolicyId":"` + runs + `"`
	}
	return step + `}`
}

// ruleStep is a rule step with nothing that pages.
func ruleStep(condition, action, handOff string) string {
	step := `{"kind":"rule","delayMinutes":0,"rule":{"condition":` + condition + `,"action":"` + action + `"}`
	if handOff != "" {
		step += `,"handOffPolicyId":"` + handOff + `"`
	}
	return step + `}`
}

func TestRuleStepsAreStoredInCanonicalForm(t *testing.T) {
	h := newHarness(t)
	night := h.create(`{"name":"Night","steps":[]}`)

	p := h.create(`{"name":"Day","steps":[
		{"kind":"rule","delayMinutes":0,"targets":[],"methods":[],"channelIds":[],"usesIncidentSeverity":false,
		 "rule":{"condition":{"type":"time","timezone":"Europe/Paris","days":["FR","MO","SU","MO"],"from":"20:00","to":"08:00",
		         "severityIds":["` + severityLow + `"],"sources":null},"action":"hand_off"},
		 "handOffPolicyId":"` + night.ID + `"},
		{"kind":"rule","delayMinutes":5,"targets":null,"usesIncidentSeverity":null,
		 "rule":{"condition":{"type":"severity","severityIds":["` + severityHigh + `","` + severityLow + `","` + severityHigh + `"]},"action":"stop"},
		 "handOffPolicyId":null},
		` + ruleStep(`{"type":"source","sources":["alert_rule","monitor","alert_rule","heartbeat"]}`, "stop", "") + `,
		{"kind":"page","delayMinutes":10,"targets":[{"type":"everyone"}],"methods":["email"],"rule":null,"handOffPolicyId":null},
		{"kind":null,"delayMinutes":0,"targets":[{"type":"everyone"}]}]}`)

	if len(p.Steps) != 5 {
		t.Fatalf("steps = %+v", p.Steps)
	}
	for index, step := range p.Steps[:3] {
		if step.Kind != "rule" || step.Position != index {
			t.Fatalf("step %d = kind %q at position %d", index, step.Kind, step.Position)
		}
		// A rule step pages nobody, and these rules run no policy: empty arrays, never null.
		if step.Targets == nil || len(step.Targets) != 0 || step.Methods == nil || len(step.Methods) != 0 ||
			step.ChannelIDs == nil || len(step.ChannelIDs) != 0 || step.UsesIncidentSeverity || step.RunPolicyID != nil {
			t.Fatalf("rule step %d pages: %+v", index, step)
		}
	}
	// Only the keys of the condition's type, each list deduped and ordered.
	acctest.AssertJSON(t, p.Steps[0].Rule, `{"condition":{"type":"time","timezone":"Europe/Paris","days":["MO","FR","SU"],"from":"20:00","to":"08:00"},"action":"hand_off"}`)
	acctest.AssertJSON(t, p.Steps[1].Rule, `{"condition":{"type":"severity","severityIds":["`+severityLow+`","`+severityHigh+`"]},"action":"stop"}`)
	acctest.AssertJSON(t, p.Steps[2].Rule, `{"condition":{"type":"source","sources":["monitor","heartbeat","alert_rule"]},"action":"stop"}`)
	if id := p.Steps[0].HandOffPolicyID; id == nil || *id != night.ID {
		t.Fatalf("handOffPolicyId = %v, want %s", id, night.ID)
	}
	if p.Steps[1].HandOffPolicyID != nil || p.Steps[2].HandOffPolicyID != nil || p.Steps[1].DelayMinutes != 5 {
		t.Fatalf("stop rules = %+v, %+v", p.Steps[1], p.Steps[2])
	}
	for _, step := range p.Steps[3:] {
		if step.Kind != "page" || string(step.Rule) != "null" || step.HandOffPolicyID != nil || len(step.Targets) != 1 {
			t.Fatalf("page step = %+v", step)
		}
	}

	// The whole ladder is replaced by a PATCH, rule steps included.
	var got policyView
	if err := h.do(http.MethodPatch, "/v1/escalation-policies/"+p.ID, `{"steps":[`+everyoneNow+`]}`, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Steps) != 1 || got.Steps[0].Kind != "page" {
		t.Fatalf("steps after PATCH = %+v", got.Steps)
	}
}

func TestRuleStepValidation(t *testing.T) {
	h := newHarness(t)
	const unknown = "0f0f0f0f-0000-4000-8000-00000000abcd"
	h.f.Do(h.f.UseLetterIDs) // so that the case of an id matters
	other := h.create(`{"name":"Other","steps":[]}`)
	stops := `"rule":{"condition":` + nights + `,"action":"stop"}`
	rule := func(extra string) string { return `{"kind":"rule","delayMinutes":0,` + stops + extra + `}` }
	timeWith := func(key, value string) string {
		keys := map[string]string{"timezone": `"UTC"`, "days": `["MO"]`, "from": `"09:00"`, "to": `"18:00"`}
		keys[key] = value
		return `{"type":"time","timezone":` + keys["timezone"] + `,"days":` + keys["days"] + `,"from":` + keys["from"] + `,"to":` + keys["to"] + `}`
	}
	many := `["` + strings.Repeat(severityLow+`","`, 20) + severityLow + `"]`

	cases := []struct{ step, fragment string }{
		// The DTO.
		{`{"kind":"branch","delayMinutes":0,"targets":[{"type":"everyone"}]}`, "steps.0.kind must be one of: page, rule, runbook"},
		{`{"kind":7,"delayMinutes":0,"targets":[{"type":"everyone"}]}`, "steps.0.kind must be one of: page, rule, runbook"},
		{`{"kind":"rule","delayMinutes":0,"rule":"stop"}`, "steps.0.rule must be an object"},
		{`{"kind":"rule","delayMinutes":0,"rule":[]}`, "steps.0.rule must be an object"},
		{ruleStep(nights, "hand_off", "nope"), "steps.0.handOffPolicyId must be a UUID"},
		{`{"kind":"rule","delayMinutes":0,"rule":{"condition":` + nights + `,"action":"stop","then":"page"}}`,
			"property steps.0.rule.then should not exist"},
		{ruleStep(`{"type":"source","sources":["monitor"],"origin":"monitor"}`, "stop", ""),
			"property steps.0.rule.condition.origin should not exist"},
		{`{"kind":"rule","delayMinutes":0,"hand_off_policy_id":"` + other.ID + `",` + stops + `}`,
			"property steps.0.hand_off_policy_id should not exist"},
		{`{"kind":"rule",` + stops + `}`, "steps.0.delayMinutes must be an integer"},

		// A rule step pages nobody.
		{rule(`,"targets":[{"type":"everyone"}]`), "steps[0].targets: must be empty on a rule step"},
		{rule(`,"methods":["email"]`), "steps[0].methods: must be empty on a rule step"},
		{rule(`,"channelIds":["` + channelA + `"]`), "steps[0].channelIds: must be empty on a rule step"},
		{rule(`,"usesIncidentSeverity":true`), "steps[0].usesIncidentSeverity: must be false on a rule step"},
		// It runs a policy only when its action is `run` (ADR 0058).
		{rule(`,"runPolicyId":"` + other.ID + `"`), "steps[0].runPolicyId: must be empty when the rule stops the escalation"},
		{`{"kind":"rule","delayMinutes":0}`, "steps[0].rule: must be an object"},
		{`{"kind":"rule","delayMinutes":0,"rule":null}`, "steps[0].rule: must be an object"},

		// A page step carries no rule.
		{`{"delayMinutes":0,"targets":[{"type":"everyone"}],` + stops + `}`, "steps[0].rule: must be empty on a page step"},
		{`{"kind":"page","delayMinutes":0,"targets":[{"type":"everyone"}],"rule":{}}`, "steps[0].rule: must be empty on a page step"},
		{`{"delayMinutes":0,"targets":[{"type":"everyone"}],"handOffPolicyId":"` + other.ID + `"}`,
			"steps[0].handOffPolicyId: must be empty on a page step"},
		{`{"kind":"page","delayMinutes":0,"targets":[]}`, "steps.0.targets should not be empty"},
		{`{"kind":"page","delayMinutes":0}`, "steps.0.targets must be an array"},

		// The hand-off target follows the action.
		{ruleStep(nights, "hand_off", ""), "steps[0].handOffPolicyId: required when the rule hands off"},
		{ruleStep(nights, "stop", other.ID), "steps[0].handOffPolicyId: must be empty when the rule stops the escalation"},
		{ruleStep(nights, "hand_off", unknown), "steps[0].handOffPolicyId: unknown escalation policy " + unknown},
		// A policy is known by its id in lower case, as the API answers it.
		{ruleStep(nights, "hand_off", strings.ToUpper(other.ID)),
			"steps[0].handOffPolicyId: unknown escalation policy " + strings.ToUpper(other.ID)},
		// So does the policy a `run` rule runs (ADR 0058), and none other.
		{runRule(""), "steps[0].runPolicyId: required when the rule runs a policy"},
		{runRule(unknown), "steps[0].runPolicyId: unknown escalation policy " + unknown},
		{strings.TrimSuffix(runRule(other.ID), "}") + `,"handOffPolicyId":"` + other.ID + `"}`,
			"steps[0].handOffPolicyId: must be empty when the rule runs a policy"},
		{strings.TrimSuffix(ruleStep(nights, "hand_off", other.ID), "}") + `,"runPolicyId":"` + other.ID + `"}`,
			"steps[0].runPolicyId: must be empty when the rule hands off"},

		// The rule.
		{ruleStep(nights, "page", ""), "steps[0].rule.action: must be hand_off, stop or run"},
		{`{"kind":"rule","delayMinutes":0,"rule":{"condition":` + nights + `}}`, "steps[0].rule.action: must be hand_off, stop or run"},
		{`{"kind":"rule","delayMinutes":0,"rule":{"action":"stop"}}`, "steps[0].rule.condition: must be an object"},
		{`{"kind":"rule","delayMinutes":0,"rule":{"condition":"always","action":"stop"}}`, "steps[0].rule.condition: must be an object"},
		{ruleStep(`{"type":"weekday","days":["MO"]}`, "stop", ""), "steps[0].rule.condition.type: must be time, severity or source"},
		{ruleStep(`{"days":["MO"]}`, "stop", ""), "steps[0].rule.condition.type: must be time, severity or source"},
		{ruleStep(timeWith("timezone", `"Paris"`), "stop", ""), "steps[0].rule.condition.timezone: must be an IANA time zone"},
		{ruleStep(timeWith("timezone", `"+01:00"`), "stop", ""), "steps[0].rule.condition.timezone: must be an IANA time zone"},
		// Files of the zone database that are not zones.
		{ruleStep(timeWith("timezone", `"Factory"`), "stop", ""), "steps[0].rule.condition.timezone: must be an IANA time zone"},
		{ruleStep(timeWith("timezone", `"posixrules"`), "stop", ""), "steps[0].rule.condition.timezone: must be an IANA time zone"},
		{ruleStep(timeWith("timezone", `"localtime"`), "stop", ""), "steps[0].rule.condition.timezone: must be an IANA time zone"},
		{ruleStep(timeWith("timezone", `"posix/Europe/Paris"`), "stop", ""), "steps[0].rule.condition.timezone: must be an IANA time zone"},
		{ruleStep(timeWith("timezone", `"right/UTC"`), "stop", ""), "steps[0].rule.condition.timezone: must be an IANA time zone"},
		// The key is `timezone`, as everywhere in /v1: another spelling is not known.
		{ruleStep(`{"type":"time","timeZone":"UTC","days":["MO"],"from":"09:00","to":"18:00"}`, "stop", ""),
			"property steps.0.rule.condition.timeZone should not exist"},
		{ruleStep(timeWith("timezone", `""`), "stop", ""), "steps[0].rule.condition.timezone: must be an IANA time zone"},
		{ruleStep(`{"type":"time","days":["MO"],"from":"09:00","to":"18:00"}`, "stop", ""), "steps[0].rule.condition.timezone: must be an IANA time zone"},
		{ruleStep(timeWith("days", `["MO","MON"]`), "stop", ""), "steps[0].rule.condition.days[1]: must be MO, TU, WE, TH, FR, SA or SU"},
		{ruleStep(timeWith("days", `[]`), "stop", ""), "steps[0].rule.condition.days: must list at least one value"},
		{ruleStep(timeWith("days", `"MO"`), "stop", ""), "steps[0].rule.condition.days: must list at least one value"},
		{ruleStep(timeWith("from", `"9:00"`), "stop", ""), "steps[0].rule.condition.from: must be a time HH:MM"},
		{ruleStep(timeWith("from", `"24:00"`), "stop", ""), "steps[0].rule.condition.from: must be a time HH:MM"},
		{ruleStep(timeWith("to", `"18:60"`), "stop", ""), "steps[0].rule.condition.to: must be a time HH:MM"},
		{ruleStep(timeWith("to", `1800`), "stop", ""), "steps[0].rule.condition.to: must be a time HH:MM"},
		{ruleStep(`{"type":"severity","severityIds":[]}`, "stop", ""), "steps[0].rule.condition.severityIds: must list at least one value"},
		{ruleStep(`{"type":"severity"}`, "stop", ""), "steps[0].rule.condition.severityIds: must list at least one value"},
		{ruleStep(`{"type":"severity","severityIds":`+many+`}`, "stop", ""), "steps[0].rule.condition.severityIds: must list at most 20 values"},
		{ruleStep(`{"type":"severity","severityIds":["`+severityLow+`",""]}`, "stop", ""), "steps[0].rule.condition.severityIds[1]: must be a severity id"},
		{ruleStep(`{"type":"severity","severityIds":[7]}`, "stop", ""), "steps[0].rule.condition.severityIds[0]: must be a severity id"},
		// A severity is one of the organization's, known by its id in lower
		// case. An unknown one is named without an index: the list checked is
		// the stored one, whose order is not the request's.
		{ruleStep(`{"type":"severity","severityIds":["`+severityLow+`","low"]}`, "stop", ""), "steps[0].rule.condition.severityIds: unknown severity low"},
		{ruleStep(`{"type":"severity","severityIds":["`+severityLow+`","`+unknown+`"]}`, "stop", ""),
			"steps[0].rule.condition.severityIds: unknown severity " + unknown},
		{ruleStep(`{"type":"severity","severityIds":["`+strings.ToUpper(severityLow)+`"]}`, "stop", ""),
			"steps[0].rule.condition.severityIds: unknown severity " + strings.ToUpper(severityLow)},
		{ruleStep(timeWith("days", `["MO",1]`), "stop", ""), "steps[0].rule.condition.days[1]: must be MO, TU, WE, TH, FR, SA or SU"},
		{ruleStep(`{"type":"source","sources":["monitor","incident"]}`, "stop", ""),
			"steps[0].rule.condition.sources[1]: must be monitor, heartbeat or alert_rule"},
		{ruleStep(`{"type":"source","sources":[]}`, "stop", ""), "steps[0].rule.condition.sources: must list at least one value"},
	}
	for _, testCase := range cases {
		err := h.do(http.MethodPost, "/v1/escalation-policies", `{"name":"x","steps":[`+testCase.step+`]}`, nil)
		expectError(t, err, http.StatusBadRequest, testCase.fragment)
	}
	if n := escalationfake.Count(h.f); n != 1 {
		t.Fatalf("%d policies, want only the hand-off target: invalid requests created some", n)
	}

	// Whatever a rule step sends as targets, but nothing or an empty list, is
	// refused by the rule of rule steps: the targets themselves are not read.
	manyTargets := `[` + strings.Repeat(`{"type":"everyone"},`, 50) + `{"type":"everyone"}]`
	for _, targets := range []string{`"everyone"`, `""`, `{}`, `0`, `[{"type":"group"}]`, `[{"type":"user"}]`, `["everyone"]`, manyTargets} {
		err := h.do(http.MethodPost, "/v1/escalation-policies", `{"name":"x","steps":[`+rule(`,"targets":`+targets)+`]}`, nil)
		expectOnly(t, err, http.StatusBadRequest, "steps[0].targets: must be empty on a rule step", "steps.0.targets")
	}
	if n := escalationfake.Count(h.f); n != 1 {
		t.Fatalf("%d policies, want only the hand-off target: a rule step with targets created some", n)
	}

	// The path names the step: the second one here.
	err := h.do(http.MethodPost, "/v1/escalation-policies",
		`{"name":"x","steps":[`+everyoneNow+`,`+ruleStep(nights, "hand_off", "")+`]}`, nil)
	expectError(t, err, http.StatusBadRequest, "steps[1].handOffPolicyId: required when the rule hands off")
}

func TestHandOffTarget(t *testing.T) {
	h := newHarness(t)
	night := h.create(`{"name":"Night","steps":[` + everyoneNow + `]}`)
	day := h.create(`{"name":"Day","steps":[` + ruleStep(nights, "hand_off", night.ID) + `,` + everyoneNow + `]}`)
	dayPath := "/v1/escalation-policies/" + day.ID

	// A policy hands off to another policy, never to itself.
	self := `{"steps":[` + ruleStep(nights, "hand_off", day.ID) + `]}`
	expectError(t, h.do(http.MethodPatch, dayPath, self, nil), http.StatusBadRequest,
		"steps[0].handOffPolicyId: a policy cannot hand off to itself")

	// Two policies may hand off to each other.
	back := `{"steps":[` + ruleStep(`{"type":"source","sources":["heartbeat"]}`, "hand_off", day.ID) + `]}`
	if err := h.do(http.MethodPatch, "/v1/escalation-policies/"+night.ID, back, nil); err != nil {
		t.Fatalf("mutual hand-off refused: %v", err)
	}

	// Deleting the target leaves the rule a hand-off without a target.
	if err := h.do(http.MethodDelete, "/v1/escalation-policies/"+night.ID, "", nil); err != nil {
		t.Fatal(err)
	}
	var got policyView
	if err := h.do(http.MethodGet, dayPath, "", &got); err != nil {
		t.Fatal(err)
	}
	if got.Steps[0].HandOffPolicyID != nil {
		t.Fatalf("handOffPolicyId = %s after the target was deleted, want null", *got.Steps[0].HandOffPolicyID)
	}
	acctest.AssertJSON(t, got.Steps[0].Rule, `{"condition":`+nights+`,"action":"hand_off"}`)
	if len(got.Steps) != 2 || got.Steps[1].Kind != "page" {
		t.Fatalf("steps = %+v", got.Steps)
	}

	// Sent back as read, the step is refused: the hand-off needs a target again.
	asRead := `{"steps":[` + ruleStep(nights, "hand_off", "") + `,` + everyoneNow + `]}`
	expectError(t, h.do(http.MethodPatch, dayPath, asRead, nil), http.StatusBadRequest,
		"steps[0].handOffPolicyId: required when the rule hands off")
}

// TestRunRule: a `run` rule runs another policy then lets its ladder go on
// (ADR 0058). Its policy is checked as a page step's, and set to null when
// that policy is deleted.
func TestRunRule(t *testing.T) {
	h := newHarness(t)
	runbook := h.create(`{"name":"Runbook: Database","steps":[]}`)
	day := h.create(`{"name":"Day","steps":[` + runRule(runbook.ID) + `,` + everyoneNow + `]}`)
	dayPath := "/v1/escalation-policies/" + day.ID

	acctest.AssertJSON(t, day.Steps[0].Rule, `{"condition":`+nights+`,"action":"run"}`)
	if id := day.Steps[0].RunPolicyID; day.Steps[0].Kind != "rule" || id == nil || *id != runbook.ID ||
		day.Steps[0].HandOffPolicyID != nil || len(day.Steps[0].Targets) != 0 {
		t.Fatalf("run rule = %+v", day.Steps[0])
	}

	// Never itself, nor a policy that leads back to it.
	expectError(t, h.do(http.MethodPatch, dayPath, `{"steps":[`+runRule(day.ID)+`]}`, nil), http.StatusBadRequest,
		"steps[0].runPolicyId: A policy cannot run itself.")
	back := `{"steps":[{"delayMinutes":0,"targets":[],"runPolicyId":"` + day.ID + `"}]}`
	expectError(t, h.do(http.MethodPatch, "/v1/escalation-policies/"+runbook.ID, back, nil), http.StatusBadRequest,
		"steps[0].runPolicyId: The policy it runs leads back to this one")

	// Deleting the policy it runs leaves the rule, running nothing.
	if err := h.do(http.MethodDelete, "/v1/escalation-policies/"+runbook.ID, "", nil); err != nil {
		t.Fatal(err)
	}
	var got policyView
	if err := h.do(http.MethodGet, dayPath, "", &got); err != nil {
		t.Fatal(err)
	}
	if got.Steps[0].RunPolicyID != nil {
		t.Fatalf("runPolicyId = %s after the policy was deleted, want null", *got.Steps[0].RunPolicyID)
	}
	acctest.AssertJSON(t, got.Steps[0].Rule, `{"condition":`+nights+`,"action":"run"}`)
}

// TestChecksRunInTheServiceOrder: the shape of the steps (400), then the plan
// gate on the methods of the page steps (403), then the references (400).
func TestChecksRunInTheServiceOrder(t *testing.T) {
	h := newHarness(t)
	const unknown = "0f0f0f0f-0000-4000-8000-00000000abcd"
	post := func(steps string) error {
		return h.do(http.MethodPost, "/v1/escalation-policies", `{"name":"x","steps":[`+steps+`]}`, nil)
	}
	stops := `"rule":{"condition":` + nights + `,"action":"stop"}`
	smsToNobody := `{"delayMinutes":0,"targets":[{"type":"user","id":"` + unknown + `"}],"methods":["sms"]}`

	// A reference is looked up only in a ladder whose shape is right.
	expectOnly(t, post(smsToNobody+`,`+ruleStep(nights, "hand_off", "")), http.StatusBadRequest,
		"steps[1].handOffPolicyId: required when the rule hands off", "unknown user")
	expectOnly(t, post(ruleStep(nights, "hand_off", unknown)+`,{"delayMinutes":0,"targets":[{"type":"everyone"}],`+stops+`}`),
		http.StatusBadRequest, "steps[1].rule: must be empty on a page step", "unknown escalation policy")
	expectOnly(t, post(ruleStep(`{"type":"severity","severityIds":["`+unknown+`",""]}`, "stop", "")), http.StatusBadRequest,
		"steps[0].rule.condition.severityIds[1]: must be a severity id", "unknown severity")

	escalationfake.SetPlan(h.f, escalationfake.PlanFree)
	// On Free, a paid method on a rule step is a step of the wrong shape, not
	// a method to pay for; so is one next to the incident's severity.
	expectError(t, post(`{"kind":"rule","delayMinutes":0,"methods":["sms"],`+stops+`}`), http.StatusBadRequest,
		"steps[0].methods: must be empty on a rule step")
	expectError(t, post(`{"delayMinutes":0,"targets":[{"type":"everyone"}],"methods":["call"],"usesIncidentSeverity":true}`),
		http.StatusBadRequest, "steps[0].methods: must be empty when the step uses the incident's severity")
	// The plan is checked before the references are.
	expectError(t, post(smsToNobody), http.StatusForbidden, "Platform feature")
	expectError(t, post(`{"delayMinutes":0,"targets":[{"type":"everyone"}],"methods":["sms"],"channelIds":["`+unknown+`"]}`),
		http.StatusForbidden, "Platform feature")

	escalationfake.SetPlan(h.f, escalationfake.PlanPlatform)
	expectError(t, post(smsToNobody), http.StatusBadRequest, "steps[0].targets[0].id: unknown user "+unknown)
	if n := escalationfake.Count(h.f); n != 0 {
		t.Fatalf("%d policies created by refused requests", n)
	}
}

// TestDeletedSeverityLeavesTheCondition: deleting a severity takes its id out
// of every rule condition; a condition can be left with none, which the API
// answers and refuses to be sent back.
func TestDeletedSeverityLeavesTheCondition(t *testing.T) {
	h := newHarness(t)
	bySeverity := func(ids string) string {
		return `{"steps":[` + ruleStep(`{"type":"severity","severityIds":`+ids+`}`, "stop", "") + `,` + everyoneNow + `]}`
	}
	p := h.create(`{"name":"P",` + bySeverity(`["` + severityHigh + `","` + severityLow + `"]`)[1:])
	path := "/v1/escalation-policies/" + p.ID
	read := func() policyView {
		t.Helper()
		var got policyView
		if err := h.do(http.MethodGet, path, "", &got); err != nil {
			t.Fatal(err)
		}
		return got
	}

	h.f.Do(func() { delete(h.severities, severityLow) })
	acctest.AssertJSON(t, read().Steps[0].Rule, `{"condition":{"type":"severity","severityIds":["`+severityHigh+`"]},"action":"stop"}`)

	h.f.Do(func() { delete(h.severities, severityHigh) })
	got := read()
	// The key stays, with an empty list: the condition is still a severity one.
	acctest.AssertJSON(t, got.Steps[0].Rule, `{"condition":{"type":"severity","severityIds":[]},"action":"stop"}`)
	if got.Steps[0].Kind != "rule" || len(got.Steps) != 2 {
		t.Fatalf("steps = %+v", got.Steps)
	}

	expectError(t, h.do(http.MethodPatch, path, bySeverity(`[]`), nil), http.StatusBadRequest,
		"steps[0].rule.condition.severityIds: must list at least one value")
	expectError(t, h.do(http.MethodPatch, path, bySeverity(`["`+severityLow+`"]`), nil), http.StatusBadRequest,
		"steps[0].rule.condition.severityIds: unknown severity "+severityLow)

	// One line for each severity the organization does not have.
	err := h.do(http.MethodPatch, path, bySeverity(`["`+severityHigh+`","`+severityLow+`"]`), nil)
	expectError(t, err, http.StatusBadRequest, "steps[0].rule.condition.severityIds: unknown severity "+severityLow)
	expectError(t, err, http.StatusBadRequest, "steps[0].rule.condition.severityIds: unknown severity "+severityHigh)
}
