package framework

import "testing"

func TestURLProblem(t *testing.T) {
	ok := []string{"https://hooks.slack.com/services/T/B/x", "HTTPS://example.com", "https://8.8.8.8:8443/x?y=1"}
	for _, v := range ok {
		if p := URLProblem(v, "https"); p != "" {
			t.Errorf("%q rejected: %s", v, p)
		}
	}
	bad := []string{"http://example.com", "ftp://example.com", "https://", "https://u:p@example.com", " https://example.com", "https://exa mple.com", "example.com/x", "%zz"}
	for _, v := range bad {
		if p := URLProblem(v, "https"); p == "" {
			t.Errorf("%q accepted", v)
		}
	}
	if p := URLProblem("webcal://calendar.example.com/a.ics", "https", "webcal"); p != "" {
		t.Errorf("a scheme opted in is rejected: %s", p)
	}
	if p := URLProblem("webcal://calendar.example.com/a.ics", "https"); p != "the scheme is not https (plain http and other schemes are refused by the platform)" {
		t.Errorf("a scheme not opted in: %q", p)
	}
}
