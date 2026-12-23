package escalationfake

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf16"
)

// runbookText reads the optional text of a step's runbook (absent or null =
// nil); whether the step may carry it, and what it holds, are the service
// rules' to check.
func (v *validation) runbookText(raw json.RawMessage, where string) *string {
	if raw == nil || isNull(raw) {
		return nil
	}
	var text string
	if json.Unmarshal(raw, &text) != nil {
		v.addf("%s.runbook must be text", where)
		return nil
	}
	return &text
}

// ── service rules of a runbook step (ADR 0047) ─────────────────────────────

// maxRunbook caps the Markdown of a runbook step, in UTF-16 code units: the
// characters JavaScript counts (an emoji counts two).
const maxRunbook = 5000

// runbookStepShape: a runbook step pages nobody, runs no policy and tests no
// rule: a delay and its Markdown, required and within the runbook limits.
func runbookStepShape(submitted stepIn, path string) []string {
	messages := notOnKind(path, "runbook", []sentKey{
		{"targets", submitted.targetsSent},
		{"methods", len(submitted.methods) > 0},
		{"channelIds", len(submitted.channelIDs) > 0},
		{"runPolicyId", submitted.runPolicyID != nil},
		{"rule", submitted.rule != nil},
		{"handOffPolicyId", submitted.handOffPolicyID != nil},
	})
	if submitted.usesIncidentSeverity {
		messages = append(messages, path+".usesIncidentSeverity: must be false on a runbook step")
	}
	if problem := runbookProblem(submitted.runbook); problem != "" {
		messages = append(messages, path+".runbook: "+problem)
	}
	return messages
}

// runbookProblem says why the Markdown of a runbook step is refused, "" when
// it is not: required (not blank), at most maxRunbook characters as sent,
// every link and image an absolute http(s) URL without credentials or a
// mailto: address.
func runbookProblem(text *string) string {
	if text == nil || normalizeRunbook(*text) == "" {
		return "required on a runbook step"
	}
	if len(utf16.Encode([]rune(*text))) > maxRunbook {
		return fmt.Sprintf("must be at most %d characters", maxRunbook)
	}
	if unsafe := unsafeRunbookLinks(*text); len(unsafe) > 0 {
		return "links must be absolute http(s) URLs without credentials, or mailto: addresses: " + unsafe[0]
	}
	return ""
}

// extraRunbookSteps: a policy has at most one runbook step; every one after
// the first is refused.
func extraRunbookSteps(in []stepIn) []string {
	var messages []string
	seen := false
	for i, st := range in {
		if st.kind != kindRunbook {
			continue
		}
		if seen {
			messages = append(messages, fmt.Sprintf("steps[%d].kind: a policy has at most one runbook step", i))
		}
		seen = true
	}
	return messages
}

// buildRunbookStep stores a runbook step whose shape was accepted, its
// Markdown as the API stores it.
func buildRunbookStep(submitted stepIn, position int) step {
	text := normalizeRunbook(*submitted.runbook)
	return step{
		Position: position, Kind: kindRunbook, DelayMinutes: submitted.delay,
		Targets: []target{}, Methods: []string{}, ChannelIDs: []string{}, Runbook: &text,
	}
}

// leadingBlankLines are the blank lines above the text of a runbook.
var leadingBlankLines = regexp.MustCompile(`\A(?:[ \t]*\r?\n)+`)

// normalizeRunbook is the stored form of a runbook: without the blank lines
// above its text nor the whitespace after it, "" when blank. The first line
// keeps its indentation (an indented code block).
func normalizeRunbook(markdown string) string {
	text := strings.TrimRightFunc(leadingBlankLines.ReplaceAllString(markdown, ""), unicode.IsSpace)
	if strings.TrimSpace(text) == "" {
		return ""
	}
	return text
}

// ── the links of a runbook ─────────────────────────────────────────────────
//
// An approximation of the platform, which parses the Markdown (markdown-it,
// linkify on): code is skipped, then inline links and images, autolinks and
// link reference definitions are read, and a bare URL counts when it carries
// credentials (the only way one is refused). Edge cases of the Markdown
// syntax — nested brackets, a reference defined but never used — may answer
// differently: a 400 or not, where the platform says otherwise.

var (
	codeBlocks = []*regexp.Regexp{
		regexp.MustCompile("(?ms)^ {0,3}`{3,}.*?(?:^ {0,3}`{3,}[ \\t]*$|\\z)"),
		regexp.MustCompile(`(?ms)^ {0,3}~{3,}.*?(?:^ {0,3}~{3,}[ \t]*$|\z)`),
		regexp.MustCompile("`[^`]*`"),
	}
	linkTargets = []*regexp.Regexp{
		// [label](target "title") and ![alt](src), one level of parentheses.
		regexp.MustCompile(`!?\[[^\]]*\]\(\s*(<[^>\n]*>|(?:[^()\s]|\([^()\s]*\))*)`),
		// <scheme:…>
		regexp.MustCompile(`<([A-Za-z][A-Za-z0-9+.\-]{1,31}:[^<>\s]*)>`),
		// [label]: target
		regexp.MustCompile(`(?m)^ {0,3}\[[^\]]+\]:[ \t]*(<[^>\n]*>|\S+)`),
	}
	bareURL     = regexp.MustCompile(`(?i)\bhttps?://[^\s<>]+`)
	credentials = regexp.MustCompile(`^[A-Za-z]+://[^/?#\s]*@`)
)

// unsafeRunbookLinks lists the links of a runbook isAllowedRunbookLink
// refuses, in the order they appear. An empty one (`[label]()`) is left out.
func unsafeRunbookLinks(markdown string) []string {
	text := markdown
	for _, code := range codeBlocks {
		text = code.ReplaceAllStringFunc(text, func(block string) string { return strings.Repeat(" ", len(block)) })
	}
	found := map[int]string{}
	for _, pattern := range linkTargets {
		for _, match := range pattern.FindAllStringSubmatchIndex(text, -1) {
			found[match[2]] = strings.TrimSuffix(strings.TrimPrefix(text[match[2]:match[3]], "<"), ">")
		}
	}
	for _, match := range bareURL.FindAllStringIndex(text, -1) {
		if _, known := found[match[0]]; !known && credentials.MatchString(text[match[0]:match[1]]) {
			found[match[0]] = text[match[0]:match[1]]
		}
	}
	positions := make([]int, 0, len(found))
	for position := range found {
		positions = append(positions, position)
	}
	sort.Ints(positions)
	var unsafe []string
	for _, position := range positions {
		if href := found[position]; href != "" && !isAllowedRunbookLink(href) {
			unsafe = append(unsafe, href)
		}
	}
	return unsafe
}

// isAllowedRunbookLink: an absolute http(s) URL without credentials, or a
// mailto: address.
func isAllowedRunbookLink(href string) bool {
	if strings.HasPrefix(strings.ToLower(href), "mailto:") {
		return len(href) > len("mailto:")
	}
	parsed, err := url.Parse(href)
	if err != nil || parsed.Host == "" {
		return false
	}
	if scheme := strings.ToLower(parsed.Scheme); scheme != "http" && scheme != "https" {
		return false
	}
	return parsed.User == nil || parsed.User.String() == ""
}
