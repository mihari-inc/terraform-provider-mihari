package framework

import (
	"reflect"
	"slices"
	"testing"
)

func TestInOrder(t *testing.T) {
	methods := []string{"call", "sms", "email", "push"}
	cases := []struct {
		name                string
		values, order, want []string
	}{
		{"weekdays", []string{"SU", "FR", "MO"}, Weekdays, []string{"MO", "FR", "SU"}},
		{"another order", []string{"push", "email", "sms", "call"}, methods, methods},
		{"each value once", []string{"SU", "MO", "TH", "MO"}, Weekdays, []string{"MO", "TH", "SU"}},
		{"values outside the order go last, as given", []string{"XX", "FR", "pager", "MO", "XX"}, Weekdays, []string{"MO", "FR", "XX", "pager"}},
		{"none", nil, Weekdays, []string{}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			given := slices.Clone(testCase.values)
			if got := InOrder(testCase.values, testCase.order); !reflect.DeepEqual(got, testCase.want) {
				t.Fatalf("InOrder(%v) = %#v, want %#v", testCase.values, got, testCase.want)
			}
			if !slices.Equal(testCase.values, given) {
				t.Fatalf("InOrder changed its argument: %v, was %v", testCase.values, given)
			}
		})
	}
}

func TestWeekdays(t *testing.T) {
	if want := []string{"MO", "TU", "WE", "TH", "FR", "SA", "SU"}; !slices.Equal(Weekdays, want) {
		t.Fatalf("Weekdays = %v, want Monday first: %v", Weekdays, want)
	}
}
