package acctest

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// StringSetExact is the check of a set that holds exactly values, in a state
// or in a plan.
func StringSetExact(values ...string) knownvalue.Check {
	checks := make([]knownvalue.Check, 0, len(values))
	for _, value := range values {
		checks = append(checks, knownvalue.StringExact(value))
	}
	return knownvalue.SetExact(checks)
}

// AssertJSON fails the test unless got is the JSON document want, whatever
// the order of its keys and its spacing: for a request body the provider
// sent, or an answer of a fake.
func AssertJSON(t testing.TB, got []byte, want string) {
	t.Helper()
	if difference := jsonDifference(got, want); difference != "" {
		t.Fatal(difference)
	}
}

// jsonDifference says how got differs from the JSON document want, "" when
// they are the same document.
func jsonDifference(got []byte, want string) string {
	var gotDocument, wantDocument any
	if err := json.Unmarshal(got, &gotDocument); err != nil {
		return fmt.Sprintf("%s is not JSON: %v", got, err)
	}
	if err := json.Unmarshal([]byte(want), &wantDocument); err != nil {
		return fmt.Sprintf("bad expectation %s: %v", want, err)
	}
	if !reflect.DeepEqual(gotDocument, wantDocument) {
		return fmt.Sprintf("JSON\n got: %s\nwant: %s", got, want)
	}
	return ""
}

// CaptureID records the id of the resource at addr once a step applied it,
// for a later step or check (an out-of-band change, a fake lookup).
func CaptureID(addr string, id *string) tfresource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[addr]
		if !ok || rs.Primary == nil || rs.Primary.ID == "" {
			return fmt.Errorf("%s has no id in the state", addr)
		}
		*id = rs.Primary.ID
		return nil
	}
}

// FakeOnly runs check against the fake: it inspects what the API received,
// which a real platform does not expose. Against a real platform it passes.
func FakeOnly(env *Env, check func(f *FakeAPI) error) tfresource.TestCheckFunc {
	return func(*terraform.State) error {
		if env.Fake == nil {
			return nil
		}
		return check(env.Fake)
	}
}
