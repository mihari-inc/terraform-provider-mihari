package acctest

import "slices"

// Weekdays are the weekday codes of /v1 (the `byDays` of an on-call schedule,
// the `days` of a rule's time window), in the order the platform stores them:
// Monday first. The fakes' own list, not the provider's: they are an
// independent reading of the contract (ADR 0018).
var Weekdays = []string{"MO", "TU", "WE", "TH", "FR", "SA", "SU"}

// Ordered answers the values that order lists, once each and in its order:
// how /v1 stores a list of codes (weekdays, notification methods, source
// kinds). Never nil: an empty list is answered [], not null. A value that
// order does not list is left out: a fake orders a list it has validated.
// The fakes' own helper, like Weekdays.
func Ordered(values, order []string) []string {
	ordered := make([]string, 0, len(values))
	for _, code := range order {
		if slices.Contains(values, code) {
			ordered = append(ordered, code)
		}
	}
	return ordered
}
