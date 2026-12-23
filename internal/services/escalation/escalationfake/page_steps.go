package escalationfake

import (
	"fmt"
	"sort"

	"github.com/mihari-inc/terraform-provider-mihari/internal/acctest"
)

// ── service rules of a page step ───────────────────────────────────────────

// pageStepShape: a page step pages with its own methods or with the
// incident's severity, or runs a policy (ADR 0036), and carries no rule, no
// hand-off and no runbook.
func pageStepShape(submitted stepIn, path string) []string {
	var messages []string
	switch {
	case submitted.runPolicyID != nil:
		messages = runStepShape(submitted, path)
	case submitted.usesIncidentSeverity && len(submitted.methods) > 0:
		messages = append(messages, path+".methods: must be empty when the step uses the incident's severity")
	}
	return append(messages, notOnKind(path, "page", []sentKey{
		{"rule", submitted.rule != nil},
		{"handOffPolicyId", submitted.handOffPolicyID != nil},
		{"runbook", submitted.runbook != nil},
	})...)
}

// runStepShape: a step that runs a policy pages nobody itself, so it has no
// target, method, severity or channel.
func runStepShape(submitted stepIn, path string) []string {
	var messages []string
	if len(submitted.targets) > 0 {
		messages = append(messages, path+".targets: a step that runs a policy pages no target")
	}
	if len(submitted.methods) > 0 {
		messages = append(messages, path+".methods: a step that runs a policy has no method")
	}
	if submitted.usesIncidentSeverity {
		messages = append(messages, path+".usesIncidentSeverity: a step that runs a policy does not page with a severity")
	}
	if len(submitted.channelIDs) > 0 {
		messages = append(messages, path+".channelIds: a step that runs a policy posts to no channel")
	}
	return messages
}

// paidMethodsGrandfathered reports whether every `sms`/`call` method of the
// steps is one the stored policy already uses (the Free plan gate).
func paidMethodsGrandfathered(in []stepIn, existing *policy) bool {
	grandfathered := map[string]bool{}
	if existing != nil {
		for _, st := range existing.Steps {
			for _, m := range st.Methods {
				grandfathered[m] = true
			}
		}
	}
	for _, st := range in {
		for _, m := range st.methods {
			if (m == "sms" || m == "call") && !grandfathered[m] {
				return false
			}
		}
	}
	return true
}

// buildPageStep resolves the targets and channels of a page step whose shape
// was accepted. A step that runs a policy has none: the policy it runs is
// checked with the other policies the write names (referenceProblems).
func buildPageStep(f *acctest.FakeAPI, st stepIn, i int) (step, []string) {
	if st.runPolicyID != nil {
		return step{
			Position: i, Kind: kindPage, DelayMinutes: st.delay, Targets: []target{},
			Methods: []string{}, ChannelIDs: []string{}, RunPolicyID: st.runPolicyID,
		}, nil
	}
	var messages []string
	built := step{
		Position:             i,
		Kind:                 kindPage,
		DelayMinutes:         st.delay,
		Targets:              []target{},
		Methods:              acctest.Ordered(st.methods, methodOrder),
		UsesIncidentSeverity: st.usesIncidentSeverity,
	}
	for j, t := range st.targets {
		label, problem := resolveTarget(f, t)
		if problem != "" {
			messages = append(messages, fmt.Sprintf("steps[%d].targets[%d].id: %s", i, j, problem))
			continue
		}
		built.Targets = append(built.Targets, target{Type: t.typ, ID: t.id, Label: label})
	}
	for k, id := range st.channelIDs {
		if _, ok := f.Lookup("notification_channel", id); !ok {
			messages = append(messages, fmt.Sprintf("steps[%d].channelIds[%d]: unknown notification channel %s", i, k, id))
		}
	}
	built.ChannelIDs = append([]string{}, st.channelIDs...)
	sort.Strings(built.ChannelIDs)
	return built, messages
}

func resolveTarget(f *acctest.FakeAPI, t targetIn) (label, problem string) {
	switch t.typ {
	case "user":
		if name, ok := f.Lookup("user", *t.id); ok {
			return name, ""
		}
		return "", "unknown user " + *t.id
	case "schedule":
		if name, ok := f.Lookup("on_call_schedule", *t.id); ok {
			return name, ""
		}
		return "", "unknown on-call schedule " + *t.id
	case "team":
		if name, ok := f.Lookup("team", *t.id); ok {
			return name, ""
		}
		return "", "unknown team " + *t.id
	default:
		return everyoneLbl, ""
	}
}
