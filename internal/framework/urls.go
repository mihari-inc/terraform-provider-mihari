package framework

import (
	"net/url"
	"slices"
	"strings"
)

// URLProblem says why raw is not an absolute URL with one of schemes (case
// ignored), a host and no credentials; "" when it is one. Its words never
// quote raw: a webhook or calendar address is a secret, and Terraform prints
// a provider's error as it is, Sensitive or not. Whether the host is public
// is the platform's to decide (it resolves the name), which answers 400.
func URLProblem(raw string, schemes ...string) string {
	if raw != strings.TrimSpace(raw) || strings.ContainsAny(raw, " \t\r\n") {
		return "it contains whitespace"
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "it cannot be parsed"
	}
	if !slices.ContainsFunc(schemes, func(scheme string) bool { return strings.EqualFold(u.Scheme, scheme) }) {
		return "the scheme is not " + strings.Join(schemes, " or ") +
			" (plain http and other schemes are refused by the platform)"
	}
	if u.Hostname() == "" {
		return "it has no host"
	}
	if u.User != nil {
		return "it embeds credentials (user:password@), which the platform refuses"
	}
	return ""
}
