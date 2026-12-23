package oncallfake

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/mihari-inc/terraform-provider-mihari/internal/acctest"
)

// Calendar rotations (ADR 0054): a rotation with source "calendar" takes its
// people on call from an iCal feed. It has no cadence (its cadence fields are
// not read when sent), no participant and no active window, and reports a
// daily cadence anchored where the stored rotation was (or at the write).
// Its feed's address is a secret: stored, never returned, only its host. A
// new feed needs its address; an update without one keeps the stored one.
// The fake does not fetch the calendar, so nobody is on call for it.

const (
	sourceCadence  = "cadence"
	sourceCalendar = "calendar"
	matchEmail     = "email_in_title_or_attendees"
	maxCalendarURL = 2048
)

var (
	sources      = []string{sourceCadence, sourceCalendar}
	matchModes   = []string{matchEmail, "name_in_title"}
	calendarKeys = keys("url", "matchMode", "provider")
	// guideHosts are the hosts an address may point at per calendar guide
	// (`provider`); none listed: any public host.
	guideHosts = map[string][]string{
		"google_calendar":  {"calendar.google.com"},
		"outlook_calendar": {"outlook.office365.com", "outlook.office.com", "outlook.live.com"},
		"ical_calendar":    nil,
	}
	guideNames = map[string]string{
		"google_calendar":  "Google Calendar",
		"outlook_calendar": "Microsoft Outlook Calendar",
		"ical_calendar":    "Other calendar (iCal)",
	}
	webcalScheme = regexp.MustCompile(`(?i)^webcals?://`)
)

// feed is a calendar rotation's stored feed. URLWrites counts the writes
// that sent an address, for the provider's tests.
type feed struct {
	URL       string
	URLHost   string
	MatchMode string
	URLWrites int
}

// feedWrite is what a write sends of a rotation's feed.
type feedWrite struct {
	URL       *url.URL
	MatchMode string
}

type feedView struct {
	URLHost        string  `json:"urlHost"`
	MatchMode      string  `json:"matchMode"`
	LastAttemptAt  *string `json:"lastAttemptAt"`
	LastSyncedAt   *string `json:"lastSyncedAt"`
	LastError      *string `json:"lastError"`
	LastWarning    *string `json:"lastWarning"`
	ShiftCount     int     `json:"shiftCount"`
	UnmatchedCount int     `json:"unmatchedCount"`
}

// readSource reads a rotation's source: absent or null is cadence.
func readSource(in input, at string, errs *[]string) string {
	source := sourceCadence
	if decode(in, "source", &source, true, errs, at) && !contains(sources, source) {
		*errs = append(*errs, at+"source must be one of the following values: "+strings.Join(sources, ", "))
	}
	return source
}

// readCalendarRotation reads what a calendar rotation holds: its feed. Its
// cadence fields are not read; its participants and active windows must be
// empty.
func readCalendarRotation(r rotation, in input, at string, errs *[]string) rotation {
	if !in.has("participants") {
		*errs = append(*errs, at+"participants should not be empty")
	}
	for _, key := range []string{"participants", "activeWindows"} {
		var list []input
		if decode(in, key, &list, key == "activeWindows", errs, at) && len(list) > 0 {
			*errs = append(*errs, at+key+" must be empty for a calendar rotation")
		}
	}
	r.Source = sourceCalendar
	r.RotationType = "daily"
	r, _ = normalize(r, at) // the daily cadence it reports: no error on empty fields
	r.Participants = []participant{}
	r.Windows = []window{}
	var raw input
	if decode(in, "calendar", &raw, true, errs, at) {
		r.write = readFeedWrite(raw, at+"calendar.", errs)
	}
	return r
}

// readFeedWrite reads a rotation's `calendar`; the address is checked as a
// save checks it, against the guide it was found with when one is named.
func readFeedWrite(in input, at string, errs *[]string) *feedWrite {
	*errs = append(*errs, unknownKeys(in, calendarKeys, at)...)
	w := &feedWrite{}
	if decode(in, "matchMode", &w.MatchMode, false, errs, at) && !contains(matchModes, w.MatchMode) {
		*errs = append(*errs, at+"matchMode must be one of the following values: "+strings.Join(matchModes, ", "))
	}
	var provider string
	if decode(in, "provider", &provider, false, errs, at) {
		if _, ok := guideHosts[provider]; !ok {
			*errs = append(*errs, at+"provider must be one of the following values: google_calendar, outlook_calendar, ical_calendar")
		}
	}
	var raw string
	if decode(in, "url", &raw, false, errs, at) {
		address, refusal := checkAddress(raw, provider)
		if refusal != "" {
			*errs = append(*errs, at+"url "+refusal)
		}
		w.URL = address
	}
	return w
}

// checkAddress is a sent address as stored, or why it is refused.
func checkAddress(raw, provider string) (*url.URL, string) {
	if raw == "" || len(raw) > maxCalendarURL {
		return nil, fmt.Sprintf("must be between 1 and %d characters", maxCalendarURL)
	}
	u, err := url.Parse(webcalScheme.ReplaceAllString(strings.TrimSpace(raw), "https://"))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Hostname() == "" || u.User != nil {
		return nil, "is not a valid calendar address: use its https:// (or webcal://) address, without credentials"
	}
	host := strings.ToLower(u.Hostname())
	switch acctest.ClassifyHost(host) {
	case acctest.HostPrivate, acctest.HostLoopbackName:
		return nil, "points at a private address: the calendar must be on a public host"
	case acctest.HostUnresolvable:
		return nil, fmt.Sprintf("is on host %s, which could not be resolved", host)
	}
	if hosts := guideHosts[provider]; hosts != nil && !contains(hosts, host) {
		return nil, "is not a " + guideNames[provider] + " address: copy it again from the calendar's settings"
	}
	u.Fragment = ""
	return u, ""
}

// calendarFromWrite gives a calendar rotation of a write its anchor and its
// feed: the stored rotation's, kept, with what the write sends applied; a new
// feed needs an address.
func calendarFromWrite(f *acctest.FakeAPI, r, kept rotation, isKept bool, at string) (rotation, []string) {
	r.Anchor = clock(f)
	var stored *feed
	if isKept {
		r.Anchor = kept.Anchor
		if kept.Source == sourceCalendar && kept.Feed != nil {
			copied := *kept.Feed
			stored = &copied
		}
	}
	w := r.write
	r.write = nil
	if stored == nil {
		if w == nil || w.URL == nil {
			return r, []string{at + "calendar.url is required: the rotation has no calendar address yet"}
		}
		stored = &feed{MatchMode: matchEmail}
	}
	if w != nil && w.URL != nil {
		stored.URL = w.URL.String()
		stored.URLHost = w.URL.Hostname()
		stored.URLWrites++
	}
	if w != nil && w.MatchMode != "" {
		stored.MatchMode = w.MatchMode
	}
	r.Feed = stored
	return r, nil
}

// renderFeed is a rotation's feed as `/v1` reads it: never its address. The
// fake never syncs, so no attempt is recorded.
func renderFeed(r rotation) *feedView {
	if r.Source != sourceCalendar || r.Feed == nil {
		return nil
	}
	return &feedView{URLHost: r.Feed.URLHost, MatchMode: r.Feed.MatchMode}
}

// CalendarAddress returns the address the feed of the rotation named name
// (case ignored) of a schedule holds, and how many writes sent one; false
// when the rotation is not a calendar rotation.
func CalendarAddress(f *acctest.FakeAPI, scheduleID, name string) (address string, writes int, ok bool) {
	f.Do(func() {
		for _, r := range getStore(f).schedules[strings.ToLower(scheduleID)].Rotations {
			if strings.EqualFold(r.Name, name) && r.Feed != nil {
				address, writes, ok = r.Feed.URL, r.Feed.URLWrites, true
			}
		}
	})
	return address, writes, ok
}
