package escalation

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/mihari-inc/terraform-provider-mihari/internal/acctest"
	"github.com/mihari-inc/terraform-provider-mihari/internal/client"
)

const (
	testPolicyID   = "11111111-1111-4111-8111-111111111111"
	testUserID     = "22222222-2222-4222-8222-222222222222"
	testNightID    = "44444444-4444-4444-8444-444444444444"
	testSeverityID = "55555555-5555-4555-8555-555555555555"
)

const policyResponse = `{
  "id": "` + testPolicyID + `",
  "name": "Payments",
  "description": null,
  "steps": [
    {"position": 1, "kind": "page", "delayMinutes": 15,
     "targets": [{"type": "everyone", "id": null, "label": "Everyone on-call"}],
     "methods": ["email"], "usesIncidentSeverity": false, "channelIds": [], "runPolicyId": null, "rule": null,
     "handOffPolicyId": null, "runbook": null},
    {"position": 0, "kind": "page", "delayMinutes": 0,
     "targets": [{"type": "user", "id": "` + testUserID + `", "label": "Ana"}],
     "methods": ["sms", "push"], "usesIncidentSeverity": false,
     "channelIds": ["33333333-3333-4333-8333-333333333333"], "runPolicyId": null, "rule": null, "handOffPolicyId": null,
     "runbook": null}
  ],
  "repeatCount": 2,
  "repeatDelayMinutes": 15,
  "fallbackPolicyId": "` + testNightID + `",
  "usedBy": {"monitors": 2, "heartbeats": 1, "alertRules": 3, "escalationPolicies": 0},
  "createdAt": "2026-10-02T09:00:00.000Z",
  "updatedAt": "2026-10-02T09:05:00.000Z"
}`

type recorded struct {
	method, path, query string
	body                []byte
}

// serve answers status/body to every request and records the last one.
func serve(t *testing.T, status int, body string) (*client.Client, *recorded) {
	t.Helper()
	rec := &recorded{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("reading body: %v", err)
		}
		rec.method, rec.path, rec.query, rec.body = r.Method, r.URL.Path, r.URL.RawQuery, raw
		if body != "" {
			w.Header().Set("Content-Type", "application/json")
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	c, err := client.New(client.Config{BaseURL: srv.URL, Token: "tok", MaxRetries: -1})
	if err != nil {
		t.Fatal(err)
	}
	return c, rec
}

func TestCreateEscalationPolicy_wire(t *testing.T) {
	c, rec := serve(t, http.StatusCreated, policyResponse)
	userID := testUserID
	got, err := CreateEscalationPolicy(context.Background(), c, PolicyRequest{
		Name:        "Payments",
		Description: client.Null[string](),
		Steps: []StepInput{{
			Kind:         StepKindPage,
			DelayMinutes: 0,
			Targets:      []TargetInput{{Type: TargetUser, ID: &userID}, {Type: TargetEveryone}},
			Methods:      []string{},
			ChannelIDs:   []string{},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec.method != http.MethodPost || rec.path != "/v1/escalation-policies" {
		t.Fatalf("request = %s %s", rec.method, rec.path)
	}
	// No `order`, no `label`, no id for everyone; empty arrays, never null;
	// a page step says so and carries a null policy to run, rule, hand-off
	// and runbook.
	acctest.AssertJSON(t, rec.body, `{"name":"Payments","description":null,"steps":[{"kind":"page","delayMinutes":0,
		"targets":[{"type":"user","id":"`+testUserID+`"},{"type":"everyone"}],"methods":[],"usesIncidentSeverity":false,"channelIds":[],
		"runPolicyId":null,"rule":null,"handOffPolicyId":null,"runbook":null}]}`)

	if got.ID != testPolicyID || got.Name != "Payments" || got.Description != nil {
		t.Fatalf("decoded policy = %+v", got)
	}
	if got.UsedBy != (UsedBy{Monitors: 2, Heartbeats: 1, AlertRules: 3}) {
		t.Fatalf("usedBy = %+v", got.UsedBy)
	}
	steps := got.OrderedSteps()
	if steps[0].Position != 0 || steps[1].Position != 1 || steps[0].Targets[0].Label != "Ana" {
		t.Fatalf("ordered steps = %+v", steps)
	}
	if steps[1].Targets[0].ID != nil {
		t.Fatalf("everyone target id = %v, want nil", *steps[1].Targets[0].ID)
	}
	for _, st := range steps {
		if st.Kind != StepKindPage || st.RunPolicyID != nil || st.Rule != nil || st.HandOffPolicyID != nil || st.Runbook != nil {
			t.Fatalf("page step = %+v", st)
		}
	}
}

// ruleStepInput is a rule step as the provider sends it: nothing that pages.
func ruleStepInput(delayMinutes int64, condition RuleCondition, action string, handOff *string) StepInput {
	return StepInput{
		Kind:            StepKindRule,
		DelayMinutes:    delayMinutes,
		Targets:         []TargetInput{},
		Methods:         []string{},
		ChannelIDs:      []string{},
		Rule:            &Rule{Condition: condition, Action: action},
		HandOffPolicyID: handOff,
	}
}

func TestCreateEscalationPolicy_ruleStepsWire(t *testing.T) {
	c, rec := serve(t, http.StatusCreated, policyResponse)
	nightID := testNightID
	_, err := CreateEscalationPolicy(context.Background(), c, PolicyRequest{
		Name: "Day",
		Steps: []StepInput{
			ruleStepInput(0, RuleCondition{Type: ConditionTime, Timezone: "Europe/Paris", Days: []string{"MO", "FR"}, From: "20:00", To: "08:00"},
				ActionHandOff, &nightID),
			ruleStepInput(0, RuleCondition{Type: ConditionSeverity, SeverityIDs: []string{testSeverityID}}, ActionStop, nil),
			ruleStepInput(0, RuleCondition{Type: ConditionSource, Sources: []string{"monitor", "alert_rule"}}, ActionStop, nil),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// A condition carries the keys of its type and no other; a rule that
	// stops sends a null hand-off; these rules run no policy and hold no
	// runbook.
	const unpaged = `"delayMinutes":0,"targets":[],"methods":[],"usesIncidentSeverity":false,"channelIds":[],"runPolicyId":null,` +
		`"runbook":null`
	acctest.AssertJSON(t, rec.body, `{"name":"Day","steps":[
		{"kind":"rule",`+unpaged+`,"handOffPolicyId":"`+testNightID+`","rule":{"action":"hand_off",
		 "condition":{"type":"time","timezone":"Europe/Paris","days":["MO","FR"],"from":"20:00","to":"08:00"}}},
		{"kind":"rule",`+unpaged+`,"handOffPolicyId":null,"rule":{"action":"stop",
		 "condition":{"type":"severity","severityIds":["`+testSeverityID+`"]}}},
		{"kind":"rule",`+unpaged+`,"handOffPolicyId":null,"rule":{"action":"stop",
		 "condition":{"type":"source","sources":["monitor","alert_rule"]}}}]}`)
}

func TestGetEscalationPolicy_ruleSteps(t *testing.T) {
	const unpaged = `"delayMinutes": 0, "targets": [], "methods": [], "usesIncidentSeverity": false, "channelIds": [],
     "runPolicyId": null, "runbook": null`
	c, _ := serve(t, http.StatusOK, `{
  "id": "`+testPolicyID+`", "name": "Day", "description": null,
  "steps": [
    {"position": 0, "kind": "rule", `+unpaged+`, "handOffPolicyId": "`+testNightID+`", "rule": {"action": "hand_off",
     "condition": {"type": "time", "timezone": "Europe/Paris", "days": ["MO", "FR"], "from": "20:00", "to": "08:00"}}},
    {"position": 1, "kind": "rule", `+unpaged+`, "handOffPolicyId": null, "rule": {"action": "hand_off",
     "condition": {"type": "severity", "severityIds": ["`+testSeverityID+`"]}}},
    {"position": 2, "kind": "rule", `+unpaged+`, "handOffPolicyId": null, "rule": {"action": "stop",
     "condition": {"type": "source", "sources": ["heartbeat"]}}},
    {"position": 3, "kind": "rule", `+unpaged+`, "handOffPolicyId": null, "rule": {"action": "stop",
     "condition": {"type": "severity", "severityIds": []}}}
  ],
  "usedBy": {"monitors": 0, "heartbeats": 0, "alertRules": 0},
  "createdAt": "2026-10-02T09:00:00.000Z", "updatedAt": "2026-10-02T09:05:00.000Z"
}`)
	got, err := GetEscalationPolicy(context.Background(), c, testPolicyID)
	if err != nil {
		t.Fatal(err)
	}
	nightID := testNightID
	want := []Step{
		{Position: 0, Kind: StepKindRule, Targets: []Target{}, Methods: []string{}, ChannelIDs: []string{}, HandOffPolicyID: &nightID,
			Rule: &Rule{Action: ActionHandOff, Condition: RuleCondition{
				Type: ConditionTime, Timezone: "Europe/Paris", Days: []string{"MO", "FR"}, From: "20:00", To: "08:00"}}},
		// The policy this rule handed off to was deleted.
		{Position: 1, Kind: StepKindRule, Targets: []Target{}, Methods: []string{}, ChannelIDs: []string{},
			Rule: &Rule{Action: ActionHandOff, Condition: RuleCondition{Type: ConditionSeverity, SeverityIDs: []string{testSeverityID}}}},
		{Position: 2, Kind: StepKindRule, Targets: []Target{}, Methods: []string{}, ChannelIDs: []string{},
			Rule: &Rule{Action: ActionStop, Condition: RuleCondition{Type: ConditionSource, Sources: []string{"heartbeat"}}}},
		// Every severity this condition named was deleted: the list is there, empty.
		{Position: 3, Kind: StepKindRule, Targets: []Target{}, Methods: []string{}, ChannelIDs: []string{},
			Rule: &Rule{Action: ActionStop, Condition: RuleCondition{Type: ConditionSeverity, SeverityIDs: []string{}}}},
	}
	if !reflect.DeepEqual(got.Steps, want) {
		t.Fatalf("steps = %+v\nwant    %+v", got.Steps, want)
	}
}

// TestRunStep_wire: a step that runs another policy is a page step that
// pages nobody itself, sent and read with its runPolicyId.
func TestRunStep_wire(t *testing.T) {
	nightID := testNightID
	c, rec := serve(t, http.StatusCreated, `{
  "id": "`+testPolicyID+`", "name": "Day", "description": null,
  "steps": [{"position": 0, "kind": "page", "delayMinutes": 5, "targets": [], "methods": [],
    "usesIncidentSeverity": false, "channelIds": [], "runPolicyId": "`+testNightID+`", "rule": null, "handOffPolicyId": null}],
  "usedBy": {"monitors": 0, "heartbeats": 0, "alertRules": 0},
  "createdAt": "2026-10-02T09:00:00.000Z", "updatedAt": "2026-10-02T09:05:00.000Z"
}`)
	got, err := CreateEscalationPolicy(context.Background(), c, PolicyRequest{Name: "Day", Steps: []StepInput{{
		Kind: StepKindPage, DelayMinutes: 5, Targets: []TargetInput{}, Methods: []string{}, ChannelIDs: []string{},
		RunPolicyID: &nightID,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	acctest.AssertJSON(t, rec.body, `{"name":"Day","steps":[{"kind":"page","delayMinutes":5,"targets":[],"methods":[],
		"usesIncidentSeverity":false,"channelIds":[],"runPolicyId":"`+testNightID+`","rule":null,"handOffPolicyId":null,
		"runbook":null}]}`)
	want := []Step{{Position: 0, Kind: StepKindPage, DelayMinutes: 5, Targets: []Target{}, Methods: []string{},
		ChannelIDs: []string{}, RunPolicyID: &nightID}}
	if !reflect.DeepEqual(got.Steps, want) {
		t.Fatalf("steps = %+v\nwant    %+v", got.Steps, want)
	}
}

// TestRunRule_wire: a rule that runs a policy (ADR 0058) is sent and read
// with its runPolicyId and a null hand-off.
func TestRunRule_wire(t *testing.T) {
	nightID := testNightID
	c, rec := serve(t, http.StatusCreated, `{
  "id": "`+testPolicyID+`", "name": "Day", "description": null,
  "steps": [{"position": 0, "kind": "rule", "delayMinutes": 0, "targets": [], "methods": [],
    "usesIncidentSeverity": false, "channelIds": [], "runPolicyId": "`+testNightID+`", "handOffPolicyId": null,
    "rule": {"action": "run", "condition": {"type": "source", "sources": ["monitor"]}}, "runbook": null}],
  "usedBy": {"monitors": 0, "heartbeats": 0, "alertRules": 0},
  "createdAt": "2026-10-02T09:00:00.000Z", "updatedAt": "2026-10-02T09:05:00.000Z"
}`)
	step := ruleStepInput(0, RuleCondition{Type: ConditionSource, Sources: []string{"monitor"}}, ActionRun, nil)
	step.RunPolicyID = &nightID
	got, err := CreateEscalationPolicy(context.Background(), c, PolicyRequest{Name: "Day", Steps: []StepInput{step}})
	if err != nil {
		t.Fatal(err)
	}
	acctest.AssertJSON(t, rec.body, `{"name":"Day","steps":[{"kind":"rule","delayMinutes":0,"targets":[],"methods":[],
		"usesIncidentSeverity":false,"channelIds":[],"runPolicyId":"`+testNightID+`","handOffPolicyId":null,
		"rule":{"action":"run","condition":{"type":"source","sources":["monitor"]}},"runbook":null}]}`)
	want := []Step{{Position: 0, Kind: StepKindRule, Targets: []Target{}, Methods: []string{}, ChannelIDs: []string{},
		RunPolicyID: &nightID,
		Rule:        &Rule{Action: ActionRun, Condition: RuleCondition{Type: ConditionSource, Sources: []string{"monitor"}}}}}
	if !reflect.DeepEqual(got.Steps, want) {
		t.Fatalf("steps = %+v\nwant    %+v", got.Steps, want)
	}
}

// TestRunbookStep_wire: a runbook step pages nobody, runs no policy and tests
// no rule: it is sent and read with its runbook, null on any other step.
func TestRunbookStep_wire(t *testing.T) {
	const runbook = "- [ ] Scale the pool\n- [ ] Page the DBA"
	c, rec := serve(t, http.StatusCreated, `{
  "id": "`+testPolicyID+`", "name": "Runbook: Payments", "description": null,
  "steps": [{"position": 0, "kind": "runbook", "delayMinutes": 5, "targets": [], "methods": [],
    "usesIncidentSeverity": false, "channelIds": [], "runPolicyId": null, "rule": null, "handOffPolicyId": null,
    "runbook": "- [ ] Scale the pool\n- [ ] Page the DBA"}],
  "usedBy": {"monitors": 0, "heartbeats": 0, "alertRules": 0},
  "createdAt": "2026-10-02T09:00:00.000Z", "updatedAt": "2026-10-02T09:05:00.000Z"
}`)
	text := runbook + "\n"
	got, err := CreateEscalationPolicy(context.Background(), c, PolicyRequest{Name: "Runbook: Payments", Steps: []StepInput{{
		Kind: StepKindRunbook, DelayMinutes: 5, Targets: []TargetInput{}, Methods: []string{}, ChannelIDs: []string{},
		Runbook: &text,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	acctest.AssertJSON(t, rec.body, `{"name":"Runbook: Payments","steps":[{"kind":"runbook","delayMinutes":5,"targets":[],
		"methods":[],"usesIncidentSeverity":false,"channelIds":[],"runPolicyId":null,"rule":null,"handOffPolicyId":null,
		"runbook":"- [ ] Scale the pool\n- [ ] Page the DBA\n"}]}`)
	stored := runbook
	want := []Step{{Position: 0, Kind: StepKindRunbook, DelayMinutes: 5, Targets: []Target{}, Methods: []string{},
		ChannelIDs: []string{}, Runbook: &stored}}
	if !reflect.DeepEqual(got.Steps, want) {
		t.Fatalf("steps = %+v\nwant    %+v", got.Steps, want)
	}
}

func TestUpdateEscalationPolicy_wire(t *testing.T) {
	c, rec := serve(t, http.StatusOK, policyResponse)
	_, err := UpdateEscalationPolicy(context.Background(), c, testPolicyID, PolicyRequest{
		Name:        "Payments",
		Description: client.Value("Primary"),
		Steps:       []StepInput{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec.method != http.MethodPatch || rec.path != "/v1/escalation-policies/"+testPolicyID {
		t.Fatalf("request = %s %s", rec.method, rec.path)
	}
	acctest.AssertJSON(t, rec.body, `{"name":"Payments","description":"Primary","steps":[]}`)
}

func TestUpdateEscalationPolicy_omitsUnsetDescription(t *testing.T) {
	c, rec := serve(t, http.StatusOK, policyResponse)
	if _, err := UpdateEscalationPolicy(context.Background(), c, testPolicyID, PolicyRequest{Name: "P", Steps: []StepInput{}}); err != nil {
		t.Fatal(err)
	}
	acctest.AssertJSON(t, rec.body, `{"name":"P","steps":[]}`)
}

func TestListEscalationPolicies_wire(t *testing.T) {
	c, rec := serve(t, http.StatusOK, `[`+policyResponse+`]`)
	got, err := ListEscalationPolicies(context.Background(), c, "Payments · P1")
	if err != nil {
		t.Fatal(err)
	}
	if rec.method != http.MethodGet || rec.path != "/v1/escalation-policies" || rec.query != "name=Payments+%C2%B7+P1" {
		t.Fatalf("request = %s %s?%s", rec.method, rec.path, rec.query)
	}
	if len(got) != 1 || got[0].ID != testPolicyID {
		t.Fatalf("decoded = %+v", got)
	}

	if _, err := ListEscalationPolicies(context.Background(), c, ""); err != nil {
		t.Fatal(err)
	}
	if rec.query != "" {
		t.Fatalf("query without name = %q, want none", rec.query)
	}
}

func TestGetEscalationPolicy_wire(t *testing.T) {
	c, rec := serve(t, http.StatusOK, policyResponse)
	got, err := GetEscalationPolicy(context.Background(), c, testPolicyID)
	if err != nil {
		t.Fatal(err)
	}
	if rec.method != http.MethodGet || rec.path != "/v1/escalation-policies/"+testPolicyID {
		t.Fatalf("request = %s %s", rec.method, rec.path)
	}
	if got.CreatedAt != "2026-10-02T09:00:00.000Z" || got.UpdatedAt != "2026-10-02T09:05:00.000Z" {
		t.Fatalf("timestamps = %q %q", got.CreatedAt, got.UpdatedAt)
	}
	if got.RepeatCount != 2 || got.RepeatDelayMinutes != 15 || got.FallbackPolicyID == nil || *got.FallbackPolicyID != testNightID {
		t.Fatalf("ladder end = %d, %d, %v", got.RepeatCount, got.RepeatDelayMinutes, got.FallbackPolicyID)
	}
}

// TestPolicyRequest_ladderEndWire: the repeat count and delay are keys the
// request leaves out unless they are set (absent: the API's default on
// create, unchanged on update); a null fallback clears it.
func TestPolicyRequest_ladderEndWire(t *testing.T) {
	c, rec := serve(t, http.StatusOK, policyResponse)
	_, err := UpdateEscalationPolicy(context.Background(), c, testPolicyID, PolicyRequest{
		Name: "P", Steps: []StepInput{}, FallbackPolicyID: client.Null[string](),
	})
	if err != nil {
		t.Fatal(err)
	}
	acctest.AssertJSON(t, rec.body, `{"name":"P","steps":[],"fallbackPolicyId":null}`)

	_, err = CreateEscalationPolicy(context.Background(), c, PolicyRequest{
		Name: "P", Steps: []StepInput{},
		RepeatCount: client.Value[int64](0), RepeatDelayMinutes: client.Value[int64](15),
		FallbackPolicyID: client.Value(testNightID),
	})
	if err != nil {
		t.Fatal(err)
	}
	acctest.AssertJSON(t, rec.body, `{"name":"P","steps":[],"repeatCount":0,"repeatDelayMinutes":15,
		"fallbackPolicyId":"`+testNightID+`"}`)
}

func TestGetEscalationPolicy_notFound(t *testing.T) {
	c, _ := serve(t, http.StatusNotFound, `{"statusCode":404,"message":"Escalation policy x not found","error":"Not Found"}`)
	_, err := GetEscalationPolicy(context.Background(), c, testPolicyID)
	if !client.IsNotFound(err) {
		t.Fatalf("err = %v, want a 404", err)
	}
}

func TestCreateEscalationPolicy_validationError(t *testing.T) {
	c, _ := serve(t, http.StatusBadRequest,
		`{"statusCode":400,"message":["steps[0].targets[0].id: unknown user `+testUserID+`"],"error":"Bad Request"}`)
	_, err := CreateEscalationPolicy(context.Background(), c, PolicyRequest{Name: "P", Steps: []StepInput{}})
	var apiErr *client.APIError
	if !client.IsBadRequest(err) || !errors.As(err, &apiErr) || len(apiErr.Messages) != 1 {
		t.Fatalf("err = %v", err)
	}
}

func TestDeleteEscalationPolicy_wire(t *testing.T) {
	c, rec := serve(t, http.StatusNoContent, "")
	if err := DeleteEscalationPolicy(context.Background(), c, testPolicyID); err != nil {
		t.Fatal(err)
	}
	if rec.method != http.MethodDelete || rec.path != "/v1/escalation-policies/"+testPolicyID {
		t.Fatalf("request = %s %s", rec.method, rec.path)
	}
}
