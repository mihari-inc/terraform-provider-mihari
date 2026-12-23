package escalationfake

import (
	"encoding/json"
	"fmt"
	"strings"
)

// ── how a ladder ends, and the policies a policy names ────────────────────
//
// A policy repeats its steps (repeatCount, repeatDelayMinutes) and falls back
// to another policy (fallbackPolicyId, ADR 0035); a page step can run another
// policy (runPolicyId, ADR 0036). Neither may lead back to the policy.

// applyLadderEnd writes the repeat count, the repeat delay and the fallback
// a body sets (absent = unchanged).
func (in policyIn) applyLadderEnd(p *policy) {
	if in.repeatCount != nil {
		p.RepeatCount = *in.repeatCount
	}
	if in.repeatDelay != nil {
		p.RepeatDelayMinutes = *in.repeatDelay
	}
	if in.fallbackSet {
		p.FallbackPolicyID = in.fallback
	}
}

// intIn reads an optional NOT NULL integer in [least, most]: absent = nil, null
// or out of range = a 400 message.
func (v *validation) intIn(obj map[string]json.RawMessage, key string, least, most int) *int {
	raw, present := obj[key]
	if !present {
		return nil
	}
	var n int
	if isNull(raw) || json.Unmarshal(raw, &n) != nil {
		v.addf("%s must be an integer number", key)
		return nil
	}
	if n < least {
		v.addf("%s must not be less than %d", key, least)
		return nil
	}
	if n > most {
		v.addf("%s must not be greater than %d", key, most)
		return nil
	}
	return &n
}

// view is a policy as the API returns it: usedBy counts the policies whose
// fallback it is, with a step running it or with a rule handing off to it,
// each once.
func view(s *store, p *policy) policy {
	out := *p
	out.UsedBy.EscalationPolicies = 0
	for _, other := range s.policies {
		if contains(references(other), p.ID) || handsOffTo(other, p.ID) {
			out.UsedBy.EscalationPolicies++
		}
	}
	return out
}

// handsOffTo reports whether a rule step of from hands off to policyID. A
// hand-off is not a reference the loop check walks: it ends the ladder.
func handsOffTo(from *policy, policyID string) bool {
	for _, ladderStep := range from.Steps {
		if id := ladderStep.HandOffPolicyID; id != nil && *id == policyID {
			return true
		}
	}
	return false
}

// references lists the policies p names: its fallback, then each policy one
// of its steps runs.
func references(from *policy) []string {
	var referenced []string
	if from.FallbackPolicyID != nil {
		referenced = append(referenced, *from.FallbackPolicyID)
	}
	for _, ladderStep := range from.Steps {
		if ladderStep.RunPolicyID != nil {
			referenced = append(referenced, *ladderStep.RunPolicyID)
		}
	}
	return referenced
}

// referenceProblems are the 400s of the policies a write names (the
// service's rule): its fallback (when set) and the policies its steps run
// (when steps are written), each another policy of the organization that
// never leads back to policyID ("" on create), through fallbacks and steps
// alike. A nil fallback clears it and is always accepted.
func referenceProblems(s *store, policyID string, in policyIn, steps []step) []string {
	var messages []string
	if in.fallbackSet && in.fallback != nil {
		fallback := *in.fallback
		switch _, ok := s.policies[fallback]; {
		case !ok:
			messages = append(messages, fmt.Sprintf("fallbackPolicyId No escalation policy %s in this organization.", fallback))
		case fallback == policyID:
			messages = append(messages, "fallbackPolicyId A policy cannot fall back to itself.")
		default:
			if loop := loopThrough(s, policyID, fallback); loop != "" {
				messages = append(messages, "fallbackPolicyId The fallback leads back to this policy: "+loop+".")
			}
		}
	}
	for i, stepInput := range steps {
		if stepInput.RunPolicyID == nil {
			continue
		}
		run := *stepInput.RunPolicyID
		path := fmt.Sprintf("steps[%d].runPolicyId:", i)
		switch _, ok := s.policies[run]; {
		case !ok:
			messages = append(messages, fmt.Sprintf("%s unknown escalation policy %s", path, run))
		case run == policyID:
			messages = append(messages, path+" A policy cannot run itself.")
		default:
			if loop := loopThrough(s, policyID, run); loop != "" {
				messages = append(messages, path+" The policy it runs leads back to this one: "+loop+".")
			}
		}
	}
	return messages
}

// loopThrough names the loop a reference from policyID to target closes,
// `"A" → "B" → "A"`, or "" (always "" on create: nothing leads to a policy
// not written yet).
func loopThrough(s *store, policyID, target string) string {
	if policyID == "" {
		return ""
	}
	seen := map[string]bool{}
	var walk func(id string, path []string) []string
	walk = func(id string, path []string) []string {
		path = append(path, fmt.Sprintf("%q", s.policies[id].Name))
		if id == policyID {
			return path
		}
		if seen[id] {
			return nil
		}
		seen[id] = true
		for _, next := range references(s.policies[id]) {
			if loop := walk(next, path); loop != nil {
				return loop
			}
		}
		return nil
	}
	loop := walk(target, []string{fmt.Sprintf("%q", s.policies[policyID].Name)})
	return strings.Join(loop, " → ")
}
