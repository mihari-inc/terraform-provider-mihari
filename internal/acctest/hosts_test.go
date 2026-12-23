package acctest

import "testing"

func TestClassifyHost(t *testing.T) {
	cases := map[string]HostClass{
		"hooks.slack.com":  HostPublic,
		"8.8.8.8":          HostPublic,
		"10.1.2.3":         HostPrivate,
		"169.254.169.254":  HostPrivate,
		"100.64.0.1":       HostPrivate,
		"::ffff:127.0.0.1": HostPrivate,
		"fe80::1":          HostPrivate,
		"LOCALHOST":        HostLoopbackName,
		"app.localhost":    HostLoopbackName,
		"printer.local":    HostUnresolvable,
		"db.internal":      HostUnresolvable,
		"calendar":         HostUnresolvable,
	}
	for host, want := range cases {
		if got := ClassifyHost(host); got != want {
			t.Errorf("ClassifyHost(%q) = %d, want %d", host, got, want)
		}
	}
}
