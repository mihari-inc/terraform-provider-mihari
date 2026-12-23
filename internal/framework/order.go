package framework

import "slices"

// Weekdays are the weekday codes of the API (the `byDays` of an on-call
// schedule, the `days` of a rule's time window), in its storage order, Monday
// first.
var Weekdays = []string{"MO", "TU", "WE", "TH", "FR", "SA", "SU"}

// InOrder returns values once each, in the order of order: the order the API
// stores a list of codes in (weekdays, notification methods…), so requests
// are deterministic. Values outside order go last, as given: they cannot pass
// validation, and are kept so that the API names them. Never nil (sent as
// [], not null).
func InOrder(values, order []string) []string {
	ordered := make([]string, 0, len(values))
	for _, value := range order {
		if slices.Contains(values, value) {
			ordered = append(ordered, value)
		}
	}
	for _, value := range values {
		if !slices.Contains(ordered, value) {
			ordered = append(ordered, value)
		}
	}
	return ordered
}
