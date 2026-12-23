package acctest

import "testing"

func TestIsTimezone(t *testing.T) {
	for _, zone := range []string{"UTC", "Europe/Paris", "America/New_York", "America/Argentina/Buenos_Aires"} {
		if !IsTimezone(zone) {
			t.Errorf("IsTimezone(%q) = false", zone)
		}
	}
	refused := []string{
		"", "Local", "Paris", "Mars/Olympus", "+01:00", "-05",
		// Files of a zone database that are not zones.
		"Factory", "posixrules", "localtime", "posix/Europe/Paris", "right/Europe/Paris", "posix/UTC", "right/UTC",
	}
	for _, zone := range refused {
		if IsTimezone(zone) {
			t.Errorf("IsTimezone(%q) = true", zone)
		}
	}
}
