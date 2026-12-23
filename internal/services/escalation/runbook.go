package escalation

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/mihari-inc/terraform-provider-mihari/internal/framework"
)

// A runbook step (ADR 0047) holds the policy's runbook, the Markdown steps to
// follow: it pages nobody, runs no policy and tests no rule, and the ladder
// goes on past it. A policy has one runbook step at most.

// leadingBlankLines are the blank lines above the text of a runbook.
var leadingBlankLines = regexp.MustCompile(`\A(?:[ \t]*\r?\n)+`)

// normalizeRunbook is a runbook as the API stores it: without the blank lines
// above its text nor the whitespace after it, "" when it is blank. The first
// line keeps its indentation, which Markdown reads (an indented code block).
func normalizeRunbook(markdown string) string {
	text := strings.TrimRightFunc(leadingBlankLines.ReplaceAllString(markdown, ""), unicode.IsSpace)
	if strings.TrimSpace(text) == "" {
		return ""
	}
	return text
}

// ── API → Terraform ────────────────────────────────────────────────────────

// runbookState is the runbook of a step in the state. The prior value (plan
// or prior state) is kept when the API stored it as the same text: a heredoc
// ends with a newline the API does not store, which must not show as a diff.
// Otherwise the API's text, null on a step that is not a runbook step.
func runbookState(prior types.String, api *string) types.String {
	return framework.KeepPriorSpelling(prior, types.StringPointerValue(api), func(prior, api string) bool {
		return normalizeRunbook(prior) == api
	})
}

// priorRunbook is the runbook of the step at index in prior (plan or prior
// state), null when there is none.
func priorRunbook(prior types.List, index int) types.String {
	if !framework.Known(prior) || index >= len(prior.Elements()) {
		return types.StringNull()
	}
	step, ok := prior.Elements()[index].(types.Object)
	if !ok || !framework.Known(step) {
		return types.StringNull()
	}
	runbook, ok := step.Attributes()["runbook"].(types.String)
	if !ok {
		return types.StringNull()
	}
	return runbook
}

// ── plan-time checks ───────────────────────────────────────────────────────

// validateRunbookStep: a runbook step holds the policy's runbook, not blank,
// and nothing that pages, runs a policy or tests a rule.
func validateRunbookStep(attributes map[string]attr.Value, at path.Path) diag.Diagnostics {
	var diags diag.Diagnostics
	paging := pagingAttributes(attributes)
	var set []string
	for _, name := range unpagedOrder {
		if paging[name] {
			set = append(set, name)
		}
	}
	runPolicy, _ := attributes["run_policy_id"].(types.String)
	rule, _ := attributes["rule"].(types.Object)
	handOff, _ := attributes["hand_off_policy_id"].(types.String)
	for _, other := range []struct {
		name  string
		known bool
	}{
		{"run_policy_id", framework.Known(runPolicy)},
		{"rule", framework.Known(rule)},
		{"hand_off_policy_id", framework.Known(handOff)},
	} {
		if other.known {
			set = append(set, other.name)
		}
	}
	for _, name := range set {
		diags.AddAttributeError(at.AtName(name), "Unexpected "+name, fmt.Sprintf(
			"A runbook step only holds the policy's runbook: it pages nobody, runs no policy and tests no rule. "+
				"Remove %s, or give it a step of its own.", name))
	}

	runbook, _ := attributes["runbook"].(types.String)
	if runbook.IsNull() || (!runbook.IsUnknown() && normalizeRunbook(runbook.ValueString()) == "") {
		diags.AddAttributeError(at.AtName("runbook"), "Missing runbook",
			"A runbook step needs a runbook that is not blank: the Markdown steps the responders follow, or a link to them.")
	}
	return diags
}

// unexpectedRunbook refuses a runbook on a page or rule step: only a runbook
// step holds one.
func unexpectedRunbook(attributes map[string]attr.Value, at path.Path, kind string) diag.Diagnostics {
	var diags diag.Diagnostics
	if runbook, _ := attributes["runbook"].(types.String); framework.Known(runbook) {
		diags.AddAttributeError(at.AtName("runbook"), "Unexpected runbook", fmt.Sprintf(
			"runbook must be empty on a %s step: only a runbook step holds the policy's runbook. "+
				"Give it a step of its own (kind = \"runbook\"), or remove runbook from this step.", kind))
	}
	return diags
}

// extraRunbookSteps: a policy has at most one runbook step, the first of
// runbookSteps (indexes in the ladder); every later one is refused.
func extraRunbookSteps(runbookSteps []int) diag.Diagnostics {
	var diags diag.Diagnostics
	for i := 1; i < len(runbookSteps); i++ {
		diags.AddAttributeError(path.Root("steps").AtListIndex(runbookSteps[i]).AtName("kind"), "Another runbook step",
			fmt.Sprintf("A policy has at most one runbook step, and steps[%d] is one: put this runbook into it, "+
				"or make this step another kind.", runbookSteps[0]))
	}
	return diags
}
