// Package escalationfake mirrors the `/v1/escalation-policies` API (contract
// §4) inside acctest.FakeAPI.
//
// It is an independent reading of the contract: it does not import the
// escalation package, so a wire mistake in the provider (a json tag, a field
// the provider forgets to send, a key it must not send) fails the tests.
// Request bodies are parsed more strictly than /v1 parses them, on purpose:
// /v1 strips the keys it does not know — the `order` of a step, the `label`
// of a target — and the fake answers 400, so that a key the provider sends by
// mistake fails here.
//
// A step is a page step, a rule step or a runbook step (`kind`). A page step
// pages its targets, or runs another policy (`runPolicyId`, ADR 0036) and then
// pages nobody itself. A rule step pages nobody: it carries a `rule` (a
// condition and an action) and, when the rule hands off, the
// `handOffPolicyId` of another policy, or when it runs one (ADR 0058), its
// `runPolicyId`. A runbook step (ADR 0047) only carries
// the policy's `runbook` (one per policy), which every step answers, null but
// on a runbook step. Rules are answered in canonical form: the condition
// holds only the keys of its type, its lists deduped and ordered (days in
// week order, severity ids ascending, sources in the API's order). The
// severities a condition names are the organization's: they are
// resolved through the "severity" lookup, which a test registers (/v1 has no
// route for them); a deleted one leaves the conditions that named it.
// References are known in the form the API answers them, in lower case.
//
// A write is checked in the order the service checks it: the shape of every
// step (400), then the plan gate on the methods of the page steps (403), then
// the references of the steps (400), then the policies the write names: its
// fallback and the policies its steps run (400).
package escalationfake

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/mihari-inc/terraform-provider-mihari/internal/acctest"
)

const (
	stateKey = "escalation"

	// PlanPlatform and PlanFree are the organization plans the fake knows.
	PlanPlatform = "platform"
	PlanFree     = "free"

	maxSteps   = 20
	maxTargets = 50
	maxDelay   = 10080
	maxRepeats = 9
	// defaultRepeatDelay is the wait after the last step a create without
	// repeatDelayMinutes stores (ADR 0035).
	defaultRepeatDelay = 10
	maxName            = 255
	maxDesc            = 2000
	maxListed          = 20
	freeQuota          = 1
	everyoneLbl        = "Everyone on-call"

	kindPage    = "page"
	kindRule    = "rule"
	kindRunbook = "runbook"

	actionHandOff = "hand_off"
	actionStop    = "stop"
	// actionRun runs the policy of runPolicyId, then the ladder goes on (ADR 0058).
	actionRun = "run"
)

// The API's canonical orders (the days of a time window are
// acctest.Weekdays).
var (
	methodOrder     = []string{"call", "sms", "email", "push"}
	sourceKindOrder = []string{"monitor", "heartbeat", "alert_rule"}
)

// ── stored objects (also the response shapes) ─────────────────────────────

type target struct {
	Type  string  `json:"type"`
	ID    *string `json:"id"`
	Label string  `json:"label"`
}

// condition is what a rule tests; the fields of another type are unset.
type condition struct {
	Type        string
	Timezone    string
	Days        []string
	From        string
	To          string
	SeverityIDs []string
	Sources     []string
}

// MarshalJSON answers the keys of the condition's type, all of them and no
// other: a severity condition keeps its `severityIds` once it is empty.
func (stored condition) MarshalJSON() ([]byte, error) {
	keys := map[string]any{"type": stored.Type}
	switch stored.Type {
	case "time":
		keys["timezone"], keys["days"], keys["from"], keys["to"] = stored.Timezone, stored.Days, stored.From, stored.To
	case "severity":
		keys["severityIds"] = append([]string{}, stored.SeverityIDs...)
	case "source":
		keys["sources"] = stored.Sources
	}
	return json.Marshal(keys)
}

type rule struct {
	Condition condition `json:"condition"`
	Action    string    `json:"action"`
}

type step struct {
	Position             int      `json:"position"`
	Kind                 string   `json:"kind"`
	DelayMinutes         int      `json:"delayMinutes"`
	Targets              []target `json:"targets"`
	Methods              []string `json:"methods"`
	UsesIncidentSeverity bool     `json:"usesIncidentSeverity"`
	ChannelIDs           []string `json:"channelIds"`
	// RunPolicyID is the policy a page step runs instead of paging (ADR
	// 0036), or a `run` rule runs on a match (ADR 0058); null on any other
	// rule step.
	RunPolicyID *string `json:"runPolicyId"`
	// Rule is null on a page step; HandOffPolicyID is set on a rule that
	// hands off, until the policy it names is deleted.
	Rule            *rule   `json:"rule"`
	HandOffPolicyID *string `json:"handOffPolicyId"`
	// Runbook is the Markdown of a runbook step (ADR 0047), null on any other.
	Runbook *string `json:"runbook"`
}

type usedBy struct {
	Monitors   int `json:"monitors"`
	Heartbeats int `json:"heartbeats"`
	AlertRules int `json:"alertRules"`
	// EscalationPolicies counts the policies whose fallback it is or with a
	// step running it, each once.
	EscalationPolicies int `json:"escalationPolicies"`
}

type policy struct {
	ID                 string  `json:"id"`
	Name               string  `json:"name"`
	Description        *string `json:"description"`
	Steps              []step  `json:"steps"`
	RepeatCount        int     `json:"repeatCount"`
	RepeatDelayMinutes int     `json:"repeatDelayMinutes"`
	FallbackPolicyID   *string `json:"fallbackPolicyId"`
	UsedBy             usedBy  `json:"usedBy"`
	CreatedAt          string  `json:"createdAt"`
	UpdatedAt          string  `json:"updatedAt"`
}

type store struct {
	plan     string
	policies map[string]*policy
}

func getStore(f *acctest.FakeAPI) *store {
	return acctest.State(f, stateKey, func() *store {
		return &store{plan: PlanPlatform, policies: map[string]*policy{}}
	})
}

// SetPlan switches the fake organization's plan (default PlanPlatform):
// the Free plan allows one policy, a policy that holds only its runbook step
// not counted (ADR 0047), and refuses the `sms`/`call` methods (403).
func SetPlan(f *acctest.FakeAPI, plan string) {
	f.Do(func() { getStore(f).plan = plan })
}

// Count returns how many policies the fake holds (for destroy checks).
func Count(f *acctest.FakeAPI) int {
	n := 0
	f.Do(func() { n = len(getStore(f).policies) })
	return n
}

// Register installs the routes, the "escalation_policy" lookup and the
// referrer that reports the policies targeting an on-call schedule.
func Register(f *acctest.FakeAPI) {
	f.RegisterLookup("escalation_policy", func(id string) (string, bool) {
		p, ok := getStore(f).policies[id]
		if !ok {
			return "", false
		}
		return p.Name, true
	})
	f.RegisterReferrer(func(kind, id string) []string {
		if kind != "on_call_schedule" {
			return nil
		}
		var names []string
		for _, p := range getStore(f).policies {
			if targetsSchedule(p, id) {
				names = append(names, p.Name)
			}
		}
		return names
	})

	f.Handle("GET /v1/escalation-policies", func(w http.ResponseWriter, r *http.Request) {
		s := getStore(f)
		scrub(f, s)
		name, filtered := r.URL.Query()["name"]
		out := []policy{}
		for _, p := range s.policies {
			if filtered && p.Name != name[0] {
				continue
			}
			out = append(out, view(s, p))
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].Name != out[j].Name {
				return out[i].Name < out[j].Name
			}
			return out[i].ID < out[j].ID
		})
		acctest.WriteJSON(w, http.StatusOK, out)
	})

	f.Handle("POST /v1/escalation-policies", func(w http.ResponseWriter, r *http.Request) {
		s := getStore(f)
		in, ok := decodeBody(w, r, true)
		if !ok {
			return
		}
		steps, status, msgs := buildSteps(f, s, in.steps, nil)
		if status != 0 {
			acctest.WriteError(w, status, msgs...)
			return
		}
		if !holdsOnlyItsRunbook(steps) && atFreeCap(s) {
			writeFreeCap(w)
			return
		}
		if msgs := referenceProblems(s, "", in, steps); len(msgs) > 0 {
			acctest.WriteError(w, http.StatusBadRequest, msgs...)
			return
		}
		now := f.Now()
		p := &policy{
			ID: f.NewID(), Name: *in.name, Description: in.description, Steps: steps,
			RepeatCount: 0, RepeatDelayMinutes: defaultRepeatDelay,
			CreatedAt: now, UpdatedAt: now,
		}
		in.applyLadderEnd(p)
		s.policies[p.ID] = p
		acctest.WriteJSON(w, http.StatusCreated, view(s, p))
	})

	f.Handle("GET /v1/escalation-policies/{id}", func(w http.ResponseWriter, r *http.Request) {
		s := getStore(f)
		scrub(f, s)
		p, ok := findPolicy(w, r, s)
		if !ok {
			return
		}
		acctest.WriteJSON(w, http.StatusOK, view(s, p))
	})

	f.Handle("PATCH /v1/escalation-policies/{id}", func(w http.ResponseWriter, r *http.Request) {
		s := getStore(f)
		scrub(f, s)
		p, ok := findPolicy(w, r, s)
		if !ok {
			return
		}
		in, ok := decodeBody(w, r, false)
		if !ok {
			return
		}
		next := *p
		if in.name != nil {
			next.Name = *in.name
		}
		if in.descriptionSet {
			next.Description = in.description
		}
		var steps []step
		if in.stepsSet {
			built, status, msgs := buildSteps(f, s, in.steps, p)
			if status != 0 {
				acctest.WriteError(w, status, msgs...)
				return
			}
			// A policy that held only its runbook step counts once it gets
			// another, or none (ADR 0047).
			if holdsOnlyItsRunbook(p.Steps) && !holdsOnlyItsRunbook(built) && atFreeCap(s) {
				writeFreeCap(w)
				return
			}
			steps = built
			next.Steps = built
		}
		if msgs := referenceProblems(s, p.ID, in, steps); len(msgs) > 0 {
			acctest.WriteError(w, http.StatusBadRequest, msgs...)
			return
		}
		in.applyLadderEnd(&next)
		next.UpdatedAt = f.Now() // bumped on every write, steps-only included
		s.policies[p.ID] = &next
		acctest.WriteJSON(w, http.StatusOK, view(s, &next))
	})

	f.Handle("DELETE /v1/escalation-policies/{id}", func(w http.ResponseWriter, r *http.Request) {
		s := getStore(f)
		p, ok := findPolicy(w, r, s)
		if !ok {
			return
		}
		delete(s.policies, p.ID)
		// The fallback, run-a-policy and hand-off foreign keys are ON DELETE
		// SET NULL: a rule that handed off to the policy stays a hand-off,
		// without a target.
		for _, other := range s.policies {
			if other.FallbackPolicyID != nil && *other.FallbackPolicyID == p.ID {
				other.FallbackPolicyID = nil
			}
			for i := range other.Steps {
				if run := other.Steps[i].RunPolicyID; run != nil && *run == p.ID {
					other.Steps[i].RunPolicyID = nil
				}
				if id := other.Steps[i].HandOffPolicyID; id != nil && *id == p.ID {
					other.Steps[i].HandOffPolicyID = nil
				}
			}
		}
		acctest.WriteJSON(w, http.StatusNoContent, nil)
	})
}

func findPolicy(w http.ResponseWriter, r *http.Request, s *store) (*policy, bool) {
	id, ok := acctest.PathID(w, r, "id")
	if !ok {
		return nil, false
	}
	p, ok := s.policies[id]
	if !ok {
		acctest.NotFound(w, "Escalation policy", id)
		return nil, false
	}
	return p, true
}

func targetsSchedule(p *policy, scheduleID string) bool {
	for _, st := range p.Steps {
		for _, t := range st.Targets {
			if t.Type == "schedule" && t.ID != nil && *t.ID == scheduleID {
				return true
			}
		}
	}
	return false
}

// scrub mirrors the platform's server-side cascades: a member who left the
// organization is removed from every step (MemberOffboardingService), so is a
// deleted team (OrganizationTeamsService.remove), a deleted notification
// channel disappears from the steps (join rows cascade), and a deleted
// severity leaves the rule conditions that named it (sweepRuleSeverity),
// which can be left with none.
func scrub(f *acctest.FakeAPI, s *store) {
	for _, p := range s.policies {
		for i := range p.Steps {
			st := &p.Steps[i]
			targets := make([]target, 0, len(st.Targets))
			for _, t := range st.Targets {
				if (t.Type == "user" || t.Type == "team") && t.ID != nil {
					if _, ok := f.Lookup(t.Type, *t.ID); !ok {
						continue
					}
				}
				targets = append(targets, t)
			}
			st.Targets = targets
			channels := make([]string, 0, len(st.ChannelIDs))
			for _, id := range st.ChannelIDs {
				if _, ok := f.Lookup("notification_channel", id); ok {
					channels = append(channels, id)
				}
			}
			st.ChannelIDs = channels
			if st.Rule != nil && st.Rule.Condition.Type == "severity" {
				kept := make([]string, 0, len(st.Rule.Condition.SeverityIDs))
				for _, id := range st.Rule.Condition.SeverityIDs {
					if _, ok := f.Lookup("severity", id); ok {
						kept = append(kept, id)
					}
				}
				st.Rule.Condition.SeverityIDs = kept
			}
		}
	}
}

// ── request parsing ────────────────────────────────────────────────────────

type targetIn struct {
	typ string
	id  *string
}

type stepIn struct {
	kind  string
	delay int
	// targets are those of a page step. Those of a rule or runbook step are
	// not read: targetsSent says it sent some, anything but null or an empty
	// list.
	targets              []targetIn
	targetsSent          bool
	methods              []string
	usesIncidentSeverity bool
	channelIDs           []string
	// runPolicyID is the policy a page step runs (ADR 0036), or a `run`
	// rule runs (ADR 0058); any other rule step that sends one is refused.
	runPolicyID *string
	// rule is the submitted object, nil when absent or null; its content is
	// checked by the service rules.
	rule            map[string]json.RawMessage
	handOffPolicyID *string
	// runbook is the submitted text, nil when absent or null.
	runbook *string
}

type policyIn struct {
	name           *string
	descriptionSet bool
	description    *string
	stepsSet       bool
	steps          []stepIn
	repeatCount    *int
	repeatDelay    *int
	fallbackSet    bool
	fallback       *string
}

// decodeBody parses a create (create=true) or PATCH body; on failure it has
// answered 400 with every validation message.
func decodeBody(w http.ResponseWriter, r *http.Request, create bool) (policyIn, bool) {
	var raw json.RawMessage
	if !acctest.ReadJSON(w, r, &raw) {
		return policyIn{}, false
	}
	v := &validation{}
	in := v.policy(raw, create)
	if len(v.msgs) > 0 {
		acctest.WriteError(w, http.StatusBadRequest, v.msgs...)
		return policyIn{}, false
	}
	return in, true
}

type validation struct{ msgs []string }

func (v *validation) addf(format string, args ...any) {
	v.msgs = append(v.msgs, fmt.Sprintf(format, args...))
}

// object decodes raw as a JSON object and rejects keys outside allowed.
func (v *validation) object(raw json.RawMessage, where string, allowed ...string) (map[string]json.RawMessage, bool) {
	var obj map[string]json.RawMessage
	if isNull(raw) || json.Unmarshal(raw, &obj) != nil {
		v.addf("%s must be an object", where)
		return nil, false
	}
	v.unknownKeys(obj, where, allowed...)
	return obj, true
}

// unknownKeys rejects the keys of obj outside allowed.
func (v *validation) unknownKeys(obj map[string]json.RawMessage, where string, allowed ...string) {
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !contains(allowed, k) {
			v.addf("property %s should not exist", join(where, k))
		}
	}
}

func (v *validation) policy(raw json.RawMessage, create bool) policyIn {
	var in policyIn
	obj, ok := v.object(raw, "", "name", "description", "steps", "repeatCount", "repeatDelayMinutes", "fallbackPolicyId")
	if !ok {
		return in
	}

	in.repeatCount = v.intIn(obj, "repeatCount", 0, maxRepeats)
	in.repeatDelay = v.intIn(obj, "repeatDelayMinutes", 1, maxDelay)
	if rawFallback, present := obj["fallbackPolicyId"]; present {
		in.fallbackSet = true
		var id string
		switch {
		case isNull(rawFallback):
		case json.Unmarshal(rawFallback, &id) != nil || !acctest.IsUUID(id):
			v.addf("fallbackPolicyId must be a UUID")
		default:
			in.fallback = &id
		}
	}

	if rawName, present := obj["name"]; present || create {
		var name string
		switch {
		case !present || isNull(rawName):
			v.addf("name should not be null or empty")
		case json.Unmarshal(rawName, &name) != nil:
			v.addf("name must be a string")
		default:
			name = strings.TrimSpace(name)
			switch {
			case name == "":
				v.addf("name should not be empty")
			case utf8.RuneCountInString(name) > maxName:
				v.addf("name must be shorter than or equal to %d characters", maxName)
			default:
				in.name = &name
			}
		}
	}

	if rawDesc, present := obj["description"]; present {
		in.descriptionSet = true
		if !isNull(rawDesc) {
			var desc string
			switch {
			case json.Unmarshal(rawDesc, &desc) != nil:
				v.addf("description must be a string")
			case utf8.RuneCountInString(desc) > maxDesc:
				v.addf("description must be shorter than or equal to %d characters", maxDesc)
			case desc != "": // "" is stored as null
				in.description = &desc
			}
		}
	}

	if rawSteps, present := obj["steps"]; present || create {
		in.stepsSet = true
		var items []json.RawMessage
		switch {
		case !present || isNull(rawSteps) || json.Unmarshal(rawSteps, &items) != nil:
			v.addf("steps must be an array")
		case len(items) > maxSteps:
			v.addf("steps must contain no more than %d elements", maxSteps)
		default:
			in.steps = make([]stepIn, 0, len(items))
			for i, item := range items {
				in.steps = append(in.steps, v.step(item, fmt.Sprintf("steps.%d", i)))
			}
		}
	}
	return in
}

func (v *validation) step(raw json.RawMessage, where string) stepIn {
	var st stepIn
	obj, ok := v.object(raw, where, "kind", "delayMinutes", "targets", "methods", "usesIncidentSeverity",
		"channelIds", "runPolicyId", "rule", "handOffPolicyId", "runbook")
	if !ok {
		return st
	}
	if rawRun, present := obj["runPolicyId"]; present && !isNull(rawRun) {
		var id string
		if json.Unmarshal(rawRun, &id) != nil || !acctest.IsUUID(id) {
			v.addf("%s.runPolicyId must be a UUID", where)
		} else {
			st.runPolicyID = &id
		}
	}

	// Absent or null: a page step, what a client written before rule steps sends.
	st.kind = kindPage
	if rawKind, present := obj["kind"]; present && !isNull(rawKind) {
		var kind string
		if json.Unmarshal(rawKind, &kind) != nil || (kind != kindPage && kind != kindRule && kind != kindRunbook) {
			v.addf("%s.kind must be one of: page, rule, runbook", where)
		} else {
			st.kind = kind
		}
	}

	var delay int
	if rawDelay, present := obj["delayMinutes"]; !present || isNull(rawDelay) || json.Unmarshal(rawDelay, &delay) != nil {
		v.addf("%s.delayMinutes must be an integer number", where)
	} else if delay < 0 || delay > maxDelay {
		v.addf("%s.delayMinutes must be between 0 and %d", where, maxDelay)
	}
	st.delay = delay

	var items []json.RawMessage
	rawTargets, present := obj["targets"]
	unset := !present || isNull(rawTargets)
	switch {
	case st.kind == kindRule || st.kind == kindRunbook:
		// The targets of a rule or runbook step are not validated: whatever
		// is sent, a string or 51 targets, is for the rule of its kind to
		// refuse.
		st.targetsSent = !unset && (json.Unmarshal(rawTargets, &items) != nil || len(items) > 0)
	case st.runPolicyID != nil && unset:
		// A step that runs a policy has no targets (ADR 0036).
	case unset || json.Unmarshal(rawTargets, &items) != nil:
		v.addf("%s.targets must be an array", where)
	case len(items) == 0 && st.runPolicyID == nil:
		v.addf("%s.targets should not be empty", where)
	case len(items) > maxTargets:
		v.addf("%s.targets must contain no more than %d elements", where, maxTargets)
	default:
		for j, item := range items {
			st.targets = append(st.targets, v.target(item, fmt.Sprintf("%s.targets.%d", where, j)))
		}
	}

	st.methods = v.stringList(obj["methods"], where+".methods", func(m string) bool {
		return slices.Contains(methodOrder, m)
	}, "must be one of call, sms, email, push")
	st.channelIDs = v.stringList(obj["channelIds"], where+".channelIds", acctest.IsUUID, "must be a UUID")
	if rawFlag, present := obj["usesIncidentSeverity"]; present && !isNull(rawFlag) {
		if json.Unmarshal(rawFlag, &st.usesIncidentSeverity) != nil {
			v.addf("%s.usesIncidentSeverity must be a boolean value", where)
		}
	}

	if rawRule, present := obj["rule"]; present && !isNull(rawRule) {
		st.rule = v.ruleObject(rawRule, where+".rule")
	}
	if rawID, present := obj["handOffPolicyId"]; present && !isNull(rawID) {
		var id string
		// An approximation: /v1 also checks the version and the variant of a
		// UUID (`@IsUUID('all')`), acctest.IsUUID only its layout. An id such
		// as 11111111-1111-1111-1111-111111111111 answers "must be a UUID"
		// there and "unknown escalation policy" here: a 400 either way.
		if json.Unmarshal(rawID, &id) != nil || !acctest.IsUUID(id) {
			v.addf("%s.handOffPolicyId must be a UUID", where)
		} else {
			st.handOffPolicyID = &id
		}
	}
	st.runbook = v.runbookText(obj["runbook"], where)
	return st
}

// ruleObject decodes a submitted rule and rejects the keys /v1 does not know,
// in the rule and in its condition. This is stricter than the platform, which
// passes the rule through and drops what it does not know: a key the provider
// sends by mistake fails here. The keys of another condition type are known,
// and dropped (canonical form). What the keys hold is the service's to check
// (buildRule).
func (v *validation) ruleObject(raw json.RawMessage, where string) map[string]json.RawMessage {
	obj, ok := v.object(raw, where, "condition", "action")
	if !ok {
		return nil
	}
	var conditionKeys map[string]json.RawMessage
	if rawCondition, present := obj["condition"]; present && !isNull(rawCondition) && json.Unmarshal(rawCondition, &conditionKeys) == nil {
		v.unknownKeys(conditionKeys, where+".condition", "type", "timezone", "days", "from", "to", "severityIds", "sources")
	}
	return obj
}

func (v *validation) target(raw json.RawMessage, where string) targetIn {
	var t targetIn
	obj, ok := v.object(raw, where, "type", "id")
	if !ok {
		return t
	}
	if rawType, present := obj["type"]; !present || json.Unmarshal(rawType, &t.typ) != nil ||
		(t.typ != "user" && t.typ != "schedule" && t.typ != "team" && t.typ != "everyone") {
		v.addf("%s.type must be one of the following values: user, schedule, team, everyone", where)
		return t
	}

	rawID, present := obj["id"]
	hasID := present && !isNull(rawID)
	if t.typ == "everyone" {
		if hasID {
			v.addf("%s.id must be null or absent for an everyone target", where)
		}
		return t
	}
	var id string
	switch {
	case !hasID:
		v.addf("%s.id is required for a %s target", where, t.typ)
	case json.Unmarshal(rawID, &id) != nil || !acctest.IsUUID(id):
		v.addf("%s.id must be a UUID", where)
	default:
		t.id = &id
	}
	return t
}

// stringList parses an optional (absent/null → []) array of unique strings.
func (v *validation) stringList(raw json.RawMessage, where string, valid func(string) bool, rule string) []string {
	out := []string{}
	if raw == nil || isNull(raw) {
		return out
	}
	if json.Unmarshal(raw, &out) != nil {
		v.addf("%s must be an array of strings", where)
		return []string{}
	}
	seen := map[string]bool{}
	for _, s := range out {
		if !valid(s) {
			v.addf("each value in %s %s", where, rule)
		}
		if seen[s] {
			v.addf("All %s's elements must be unique", where)
		}
		seen[s] = true
	}
	return out
}

// ── service rules ──────────────────────────────────────────────────────────

// buildSteps applies the service rules in the order the service applies
// them: the shape of every step, then one runbook step at most (400), the
// plan gate on paid methods (403), then the references, labels and canonical
// ordering (400 for an unknown reference). existing is the stored policy on
// update: the paid methods it already uses are grandfathered, and it cannot
// hand off to itself. A non-zero status is an error answer.
func buildSteps(f *acctest.FakeAPI, s *store, in []stepIn, existing *policy) ([]step, int, []string) {
	var messages []string
	rules := make([]*rule, len(in))
	for i, st := range in {
		path := fmt.Sprintf("steps[%d]", i)
		switch st.kind {
		case kindRule:
			built, problems := ruleStepShape(st, path)
			rules[i] = built
			messages = append(messages, problems...)
		case kindRunbook:
			messages = append(messages, runbookStepShape(st, path)...)
		default:
			messages = append(messages, pageStepShape(st, path)...)
		}
	}
	messages = append(messages, extraRunbookSteps(in)...)
	if len(messages) > 0 {
		return nil, http.StatusBadRequest, messages
	}

	if s.plan != PlanPlatform && !paidMethodsGrandfathered(in, existing) {
		return nil, http.StatusForbidden, []string{"SMS & phone call alerts is a Platform feature. Upgrade to Platform to enable it."}
	}

	// The targets and channels of every step first, then what the rules name.
	var ruleMessages []string
	out := make([]step, 0, len(in))
	for i, st := range in {
		switch st.kind {
		case kindRule:
			built, problems := buildRuleStep(f, s, st, rules[i], i, existing)
			ruleMessages = append(ruleMessages, problems...)
			out = append(out, built)
			continue
		case kindRunbook:
			out = append(out, buildRunbookStep(st, i))
			continue
		}
		built, problems := buildPageStep(f, st, i)
		messages = append(messages, problems...)
		out = append(out, built)
	}
	if messages = append(messages, ruleMessages...); len(messages) > 0 {
		return nil, http.StatusBadRequest, messages
	}
	return out, 0, nil
}

// ── helpers ────────────────────────────────────────────────────────────────

func isNull(raw json.RawMessage) bool {
	return strings.TrimSpace(string(raw)) == "null"
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func join(where, key string) string {
	if where == "" {
		return key
	}
	return where + "." + key
}

// holdsOnlyItsRunbook reports whether a ladder holds nothing but its runbook
// step: such a policy does not count toward the plan (ADR 0047).
func holdsOnlyItsRunbook(steps []step) bool {
	if len(steps) == 0 {
		return false
	}
	for _, st := range steps {
		if st.Kind != kindRunbook {
			return false
		}
	}
	return true
}

// atFreeCap reports whether a Free organization has the one policy its plan
// counts already.
func atFreeCap(s *store) bool {
	if s.plan != PlanFree {
		return false
	}
	counted := 0
	for _, p := range s.policies {
		if !holdsOnlyItsRunbook(p.Steps) {
			counted++
		}
	}
	return counted >= freeQuota
}

func writeFreeCap(w http.ResponseWriter) {
	acctest.WriteError(w, http.StatusForbidden, fmt.Sprintf(
		"You've reached your Escalation policies limit (%d) on the Free plan. Upgrade to Platform to add more.", freeQuota))
}
