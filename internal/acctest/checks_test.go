package acctest

import (
	"strings"
	"testing"
)

func TestJSONDifference(t *testing.T) {
	same := []struct{ got, want string }{
		{`{"a":1,"b":[1,2],"c":null}`, `{ "c": null, "b": [1, 2], "a": 1 }`},
		{`[]`, ` [ ] `},
		{`{"a":{"b":"x"}}`, `{"a":{"b":"x"}}`},
	}
	for _, testCase := range same {
		if difference := jsonDifference([]byte(testCase.got), testCase.want); difference != "" {
			t.Errorf("jsonDifference(%s, %s) = %q, want none", testCase.got, testCase.want, difference)
		}
	}

	different := []struct{ got, want, says string }{
		{`{"a":1}`, `{"a":2}`, `want: {"a":2}`},
		{`{"a":1}`, `{"a":1,"b":null}`, `got: {"a":1}`},
		{`[1,2]`, `[2,1]`, "want: [2,1]"},
		{`{"a":`, `{"a":1}`, "is not JSON"},
		{`{"a":1}`, `{"a":`, "bad expectation"},
	}
	for _, testCase := range different {
		difference := jsonDifference([]byte(testCase.got), testCase.want)
		if !strings.Contains(difference, testCase.says) {
			t.Errorf("jsonDifference(%s, %s) = %q, want it to say %q", testCase.got, testCase.want, difference, testCase.says)
		}
	}

	AssertJSON(t, []byte(`{"b":2,"a":1}`), `{"a":1,"b":2}`)
}

func TestOrdered(t *testing.T) {
	methods := []string{"call", "sms", "email", "push"}
	cases := []struct {
		name                string
		values, order, want []string
	}{
		{"weekdays", []string{"SU", "FR", "MO"}, Weekdays, []string{"MO", "FR", "SU"}},
		{"another list", []string{"push", "email", "call"}, methods, []string{"call", "email", "push"}},
		{"each value once", []string{"TH", "MO", "TH"}, Weekdays, []string{"MO", "TH"}},
		{"none is an empty list, not null", nil, Weekdays, []string{}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got := Ordered(testCase.values, testCase.order)
			if got == nil || strings.Join(got, ",") != strings.Join(testCase.want, ",") {
				t.Fatalf("Ordered(%v) = %#v, want %#v", testCase.values, got, testCase.want)
			}
		})
	}
}
