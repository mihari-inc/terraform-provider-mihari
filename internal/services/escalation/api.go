package escalation

import (
	"context"
	"net/url"
	"sort"

	"github.com/mihari-inc/terraform-provider-mihari/internal/client"
)

// Target types accepted by the API.
const (
	TargetUser     = "user"
	TargetSchedule = "schedule"
	TargetTeam     = "team"
	TargetEveryone = "everyone"
)

// Notification methods accepted by the API, in the API's canonical order.
var notificationMethods = []string{"call", "sms", "email", "push"}

// Step kinds: a page step pages its targets or runs another policy, a rule
// step tests a condition and hands the incident to another policy, runs one
// then lets the ladder go on (ADR 0058), or stops the escalation, a runbook
// step holds the policy's runbook and pages nobody (ADR 0047).
const (
	StepKindPage    = "page"
	StepKindRule    = "rule"
	StepKindRunbook = "runbook"
)

// Condition types of a rule.
const (
	ConditionTime     = "time"
	ConditionSeverity = "severity"
	ConditionSource   = "source"
)

// Actions of a rule.
const (
	ActionHandOff = "hand_off"
	ActionStop    = "stop"
	// ActionRun runs the policy of run_policy_id, then the ladder goes on
	// (ADR 0058).
	ActionRun = "run"
)

// incidentSourceKinds are what a source condition names — the kind of object
// that opened the incident — in the API's canonical order.
var incidentSourceKinds = []string{"monitor", "heartbeat", "alert_rule"}

// Limits of the API (the provider validates them before calling it).
const (
	maxSteps        = 20
	maxTargets      = 50
	maxDelayMinutes = 10080
	maxNameLength   = 255
	maxDescLength   = 2000
	// maxRepeats caps repeatCount: the passes after the first (ADR 0035).
	maxRepeats = 9
	// minRepeatDelayMinutes keeps a repeat from paging everyone again in the
	// same instant; the maximum is maxDelayMinutes.
	minRepeatDelayMinutes = 1
	// maxListed caps each list of a rule condition (days, severity ids, sources).
	maxListed = 20
	// maxRunbookLength caps the Markdown of a runbook step.
	maxRunbookLength = 5000
)

// ── responses ──────────────────────────────────────────────────────────────

// Target is one paging target of a step, as returned by the API.
type Target struct {
	Type string `json:"type"`
	// ID is the users.id (user), on_call_schedules.id (schedule) or teams.id
	// (team); null for everyone.
	ID *string `json:"id"`
	// Label is resolved server-side (user name or email, schedule name, team
	// name, "Everyone on-call").
	Label string `json:"label"`
}

// RuleCondition is what a rule tests. It carries only the keys of its Type,
// in requests and in responses: a time window (Timezone, Days, From, To),
// severities (SeverityIDs) or sources (Sources).
type RuleCondition struct {
	Type        string   `json:"type"`
	Timezone    string   `json:"timezone,omitempty"`
	Days        []string `json:"days,omitempty"`
	From        string   `json:"from,omitempty"`
	To          string   `json:"to,omitempty"`
	SeverityIDs []string `json:"severityIds,omitempty"`
	Sources     []string `json:"sources,omitempty"`
}

// Rule is the rule of a rule step. The policy a `hand_off` hands the incident
// to is the step's handOffPolicyId.
type Rule struct {
	Condition RuleCondition `json:"condition"`
	Action    string        `json:"action"`
}

// Step is one rung of the escalation ladder, as returned by the API.
type Step struct {
	Position int64 `json:"position"`
	// Kind is StepKindPage, StepKindRule or StepKindRunbook.
	Kind         string   `json:"kind"`
	DelayMinutes int64    `json:"delayMinutes"`
	Targets      []Target `json:"targets"`
	Methods      []string `json:"methods"`
	// UsesIncidentSeverity: the step pages with the methods of the incident's
	// severity (Methods is then empty).
	UsesIncidentSeverity bool     `json:"usesIncidentSeverity"`
	ChannelIDs           []string `json:"channelIds"`
	// RunPolicyID is the policy a page step runs instead of paging (it then
	// has no target, method nor channel), or a `run` rule runs on a match;
	// null on any other step, and once that policy is deleted.
	RunPolicyID *string `json:"runPolicyId"`
	// Rule is null on a page step and on a runbook step.
	Rule *Rule `json:"rule"`
	// HandOffPolicyID is set on a `hand_off` rule only; null once the policy
	// it named is deleted.
	HandOffPolicyID *string `json:"handOffPolicyId"`
	// Runbook is the Markdown of a runbook step, as the API stores it (see
	// normalizeRunbook); null on any other step.
	Runbook *string `json:"runbook"`
}

// UsedBy counts the objects that page through a policy.
type UsedBy struct {
	Monitors   int64 `json:"monitors"`
	Heartbeats int64 `json:"heartbeats"`
	AlertRules int64 `json:"alertRules"`
}

// EscalationPolicy is the EscalationPolicyApiView of /v1/escalation-policies.
type EscalationPolicy struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Description *string `json:"description"`
	Steps       []Step  `json:"steps"`
	// RepeatCount is how many more passes of the steps run while nobody
	// acknowledges, RepeatDelayMinutes the wait after the last step before
	// each of them and before the fallback (ADR 0035).
	RepeatCount        int64 `json:"repeatCount"`
	RepeatDelayMinutes int64 `json:"repeatDelayMinutes"`
	// FallbackPolicyID is the policy that takes over once every pass went
	// unacknowledged; null when none, and once that policy is deleted.
	FallbackPolicyID *string `json:"fallbackPolicyId"`
	UsedBy           UsedBy  `json:"usedBy"`
	CreatedAt        string  `json:"createdAt"`
	UpdatedAt        string  `json:"updatedAt"`
}

// OrderedSteps returns the steps sorted by position (the API already answers
// them in that order; sorting again keeps the state deterministic).
func (p *EscalationPolicy) OrderedSteps() []Step {
	out := append([]Step(nil), p.Steps...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Position < out[j].Position })
	return out
}

// ── requests ───────────────────────────────────────────────────────────────

// TargetInput is one target of a step in a create/update request. ID is
// omitted for `everyone` targets; `label` is never sent (server-resolved).
type TargetInput struct {
	Type string  `json:"type"`
	ID   *string `json:"id,omitempty"`
}

// StepInput is one step in a create/update request. There is no `order`
// key: the position of a step is its index in the array. Every key is sent:
// `runPolicyId` is null on a step that runs no policy, `rule` and
// `handOffPolicyId` are null on a page step, `runbook` is null on any step
// but a runbook step.
type StepInput struct {
	Kind                 string        `json:"kind"`
	DelayMinutes         int64         `json:"delayMinutes"`
	Targets              []TargetInput `json:"targets"`
	Methods              []string      `json:"methods"`
	UsesIncidentSeverity bool          `json:"usesIncidentSeverity"`
	ChannelIDs           []string      `json:"channelIds"`
	RunPolicyID          *string       `json:"runPolicyId"`
	Rule                 *Rule         `json:"rule"`
	HandOffPolicyID      *string       `json:"handOffPolicyId"`
	Runbook              *string       `json:"runbook"`
}

// PolicyRequest is the body of POST and PATCH. The provider sends the
// desired state: every step (steps are replaced wholesale), a null
// description and a null fallback when they are unset. RepeatCount and
// RepeatDelayMinutes are sent only when the configuration sets them: absent,
// the API applies its default on create and keeps the stored value on update.
type PolicyRequest struct {
	Name               string             `json:"name"`
	Description        client.Opt[string] `json:"description,omitzero"`
	Steps              []StepInput        `json:"steps"`
	RepeatCount        client.Opt[int64]  `json:"repeatCount,omitzero"`
	RepeatDelayMinutes client.Opt[int64]  `json:"repeatDelayMinutes,omitzero"`
	FallbackPolicyID   client.Opt[string] `json:"fallbackPolicyId,omitzero"`
}

// ── calls ──────────────────────────────────────────────────────────────────

func policiesPath(segments ...string) string {
	return client.Path(append([]string{"v1", "escalation-policies"}, segments...)...)
}

// ListEscalationPolicies returns the policies of the organization ordered by
// name; a non-empty name filters on an exact match server-side.
func ListEscalationPolicies(ctx context.Context, c *client.Client, name string) ([]EscalationPolicy, error) {
	q := url.Values{}
	if name != "" {
		q.Set("name", name)
	}
	var out []EscalationPolicy
	if err := c.Get(ctx, policiesPath(), q, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetEscalationPolicy reads one policy (404 → client.IsNotFound).
func GetEscalationPolicy(ctx context.Context, c *client.Client, id string) (*EscalationPolicy, error) {
	var out EscalationPolicy
	if err := c.Get(ctx, policiesPath(id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateEscalationPolicy creates a policy (201).
func CreateEscalationPolicy(ctx context.Context, c *client.Client, body PolicyRequest) (*EscalationPolicy, error) {
	var out EscalationPolicy
	if err := c.Post(ctx, policiesPath(), body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateEscalationPolicy patches a policy (200); the steps sent replace all
// existing steps.
func UpdateEscalationPolicy(ctx context.Context, c *client.Client, id string, body PolicyRequest) (*EscalationPolicy, error) {
	var out EscalationPolicy
	if err := c.Patch(ctx, policiesPath(id), body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteEscalationPolicy deletes a policy (204; 404 → client.IsNotFound).
func DeleteEscalationPolicy(ctx context.Context, c *client.Client, id string) error {
	return c.Delete(ctx, policiesPath(id))
}
