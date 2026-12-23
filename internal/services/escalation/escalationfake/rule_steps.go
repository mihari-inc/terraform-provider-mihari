package escalationfake

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"

	"github.com/mihari-inc/terraform-provider-mihari/internal/acctest"
)

// ── service rules of a rule step ───────────────────────────────────────────

var timeOfDayPattern = regexp.MustCompile(`^([01]\d|2[0-3]):([0-5]\d)$`)

// ruleStepShape checks the shape of a rule step: nothing that pages and no
// runbook, a well-formed rule, and the policy its action names — a
// hand-off's target, or the policy a `run` rule runs (ADR 0058) — when, and
// only when, its action asks for one. It returns the rule in its canonical
// form.
func ruleStepShape(submitted stepIn, path string) (*rule, []string) {
	messages := notOnKind(path, "rule", []sentKey{
		{"targets", submitted.targetsSent},
		{"methods", len(submitted.methods) > 0},
		{"channelIds", len(submitted.channelIDs) > 0},
		{"runbook", submitted.runbook != nil},
	})
	if submitted.usesIncidentSeverity {
		messages = append(messages, path+".usesIncidentSeverity: must be false on a rule step")
	}
	built, problems := buildRule(submitted.rule, path+".rule")
	messages = append(messages, problems...)
	if len(problems) > 0 {
		return nil, messages
	}
	return built, append(messages, ruleTargetProblems(built.Action, submitted, path)...)
}

// ruleActionWords is what each action is called in a 400 that names it.
var ruleActionWords = map[string]string{
	actionHandOff: "when the rule hands off",
	actionRun:     "when the rule runs a policy",
	actionStop:    "when the rule stops the escalation",
}

// ruleTargetProblems: `hand_off` names its handOffPolicyId, `run` its
// runPolicyId, each required there and empty elsewhere; `stop` names none
// (the service's ruleTargetErrors).
func ruleTargetProblems(action string, submitted stepIn, path string) []string {
	var messages []string
	for _, named := range []struct {
		key, action string
		sent        bool
	}{
		{"handOffPolicyId", actionHandOff, submitted.handOffPolicyID != nil},
		{"runPolicyId", actionRun, submitted.runPolicyID != nil},
	} {
		switch {
		case action == named.action && !named.sent:
			messages = append(messages, path+"."+named.key+": required "+ruleActionWords[action])
		case action != named.action && named.sent:
			messages = append(messages, path+"."+named.key+": must be empty "+ruleActionWords[action])
		}
	}
	return messages
}

// buildRuleStep checks what the rule of a rule step names, once its shape was
// accepted: the severities of a severity condition, then the policy it hands
// off to, which is another policy of the organization (existing is the one
// being saved on update). The policy a `run` rule runs is checked with the
// other policies the write names (referenceProblems), as a page step's. Both are known by their id as the API answers it,
// in lower case. An unknown severity is named without its index: the list
// checked is the stored one, whose order is not the request's.
func buildRuleStep(f *acctest.FakeAPI, s *store, submitted stepIn, built *rule, position int, existing *policy) (step, []string) {
	var messages []string
	for _, id := range built.Condition.SeverityIDs {
		if _, ok := f.Lookup("severity", id); !ok {
			messages = append(messages, fmt.Sprintf("steps[%d].rule.condition.severityIds: unknown severity %s", position, id))
		}
	}
	if id := submitted.handOffPolicyID; id != nil {
		switch {
		case existing != nil && *id == existing.ID:
			messages = append(messages, fmt.Sprintf("steps[%d].handOffPolicyId: a policy cannot hand off to itself", position))
		case s.policies[*id] == nil:
			messages = append(messages, fmt.Sprintf("steps[%d].handOffPolicyId: unknown escalation policy %s", position, *id))
		}
	}
	return step{
		Position:        position,
		Kind:            kindRule,
		DelayMinutes:    submitted.delay,
		Targets:         []target{},
		Methods:         []string{},
		ChannelIDs:      []string{},
		Rule:            built,
		HandOffPolicyID: submitted.handOffPolicyID,
		RunPolicyID:     submitted.runPolicyID,
	}, messages
}

// buildRule checks a submitted rule and returns its canonical form.
func buildRule(raw map[string]json.RawMessage, path string) (*rule, []string) {
	if raw == nil {
		return nil, []string{path + ": must be an object"}
	}
	tested, messages := buildCondition(raw["condition"], path+".condition")
	var action string
	if json.Unmarshal(raw["action"], &action) != nil || !slices.Contains([]string{actionHandOff, actionStop, actionRun}, action) {
		messages = append(messages, path+".action: must be hand_off, stop or run")
	}
	if len(messages) > 0 {
		return nil, messages
	}
	return &rule{Condition: tested, Action: action}, nil
}

// buildCondition keeps the keys of the condition's type, each list deduped
// and in the API's order.
func buildCondition(raw json.RawMessage, path string) (condition, []string) {
	var keys map[string]json.RawMessage
	if raw == nil || isNull(raw) || json.Unmarshal(raw, &keys) != nil {
		return condition{}, []string{path + ": must be an object"}
	}
	var conditionType string
	_ = json.Unmarshal(keys["type"], &conditionType) // anything but a known type is refused below
	built := condition{Type: conditionType}
	var messages []string
	switch conditionType {
	case "time":
		if json.Unmarshal(keys["timezone"], &built.Timezone) != nil || !acctest.IsTimezone(built.Timezone) {
			messages = append(messages, path+".timezone: must be an IANA time zone")
		}
		days, problems := listed(keys["days"], path+".days", oneOf(acctest.Weekdays, "must be MO, TU, WE, TH, FR, SA or SU"))
		messages = append(messages, problems...)
		built.Days = acctest.Ordered(days, acctest.Weekdays)
		if json.Unmarshal(keys["from"], &built.From) != nil || !timeOfDayPattern.MatchString(built.From) {
			messages = append(messages, path+".from: must be a time HH:MM")
		}
		if json.Unmarshal(keys["to"], &built.To) != nil || !timeOfDayPattern.MatchString(built.To) {
			messages = append(messages, path+".to: must be a time HH:MM")
		}
	case "severity":
		// Whether the organization has them is checked with the references.
		ids, problems := listed(keys["severityIds"], path+".severityIds", func(id string) string {
			if id == "" {
				return "must be a severity id"
			}
			return ""
		})
		messages = append(messages, problems...)
		sort.Strings(ids)
		built.SeverityIDs = ids
	case "source":
		sources, problems := listed(keys["sources"], path+".sources", oneOf(sourceKindOrder, "must be monitor, heartbeat or alert_rule"))
		messages = append(messages, problems...)
		built.Sources = acctest.Ordered(sources, sourceKindOrder)
	default:
		messages = append(messages, path+".type: must be time, severity or source")
	}
	return built, messages
}

// oneOf is the check of a value that must be one of allowed; rule says so.
func oneOf(allowed []string, rule string) func(string) string {
	return func(value string) string {
		if slices.Contains(allowed, value) {
			return ""
		}
		return rule
	}
}

// listed parses a list of 1 to maxListed strings and dedupes it. problem
// answers what is wrong with a value ("" when nothing is); a value that is
// not a string is checked as "".
func listed(raw json.RawMessage, path string, problem func(string) string) ([]string, []string) {
	var items []json.RawMessage
	if raw == nil || isNull(raw) || json.Unmarshal(raw, &items) != nil || len(items) == 0 {
		return nil, []string{path + ": must list at least one value"}
	}
	if len(items) > maxListed {
		return nil, []string{fmt.Sprintf("%s: must list at most %d values", path, maxListed)}
	}
	var messages []string
	values := make([]string, 0, len(items))
	seen := map[string]bool{}
	for index, item := range items {
		var value string
		if json.Unmarshal(item, &value) != nil {
			value = ""
		}
		if why := problem(value); why != "" {
			messages = append(messages, fmt.Sprintf("%s[%d]: %s", path, index, why))
			continue
		}
		if !seen[value] {
			seen[value] = true
			values = append(values, value)
		}
	}
	return values, messages
}
