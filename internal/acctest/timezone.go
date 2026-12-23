package acctest

import (
	"slices"
	"strings"
	"time"
)

// What a zone database holds next to its zones, by name and by directory:
// time.LoadLocation loads any of these files, and the platform refuses them
// all. The same lists as the provider's own check (internal/framework),
// written a second time on purpose: the fakes are an independent reading of
// the contract (ADR 0018, README "How the tests work"), and a list they
// shared with the provider would hide a mistake in it.
var (
	notZones           = []string{"Factory", "posixrules", "localtime"}
	notZoneDirectories = []string{"posix/", "right/"}
)

// IsTimezone reports whether zone is an IANA time zone name, for the fakes
// that validate a `timezone`; raw offsets ("+01:00") are not, nor are the
// files of a zone database that are not zones.
//
// An approximation of the platform's own check, which has the last word: the
// lists above cover the known non-zones, no more, and the platform accepts
// what `Intl.DateTimeFormat` accepts. That includes ICU aliases such as `PST`
// and any letter case (`europe/paris`), which time.LoadLocation refuses on a
// case-sensitive zone database. A zone set that way through another client
// reads into the provider's state, and no configuration can match it until
// the zone is renamed.
func IsTimezone(zone string) bool {
	if zone == "" || zone == "Local" || slices.Contains(notZones, zone) {
		return false
	}
	for _, directory := range notZoneDirectories {
		if strings.HasPrefix(zone, directory) {
			return false
		}
	}
	_, err := time.LoadLocation(zone)
	return err == nil
}
