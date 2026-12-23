package framework

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestKnown(t *testing.T) {
	known := []attr.Value{types.StringValue(""), types.StringValue("x"), types.BoolValue(false), StringSet(nil), types.ObjectValueMust(nil, nil)}
	for _, value := range known {
		if !Known(value) {
			t.Errorf("Known(%v) = false", value)
		}
	}
	notKnown := []attr.Value{
		types.StringNull(), types.StringUnknown(), types.SetNull(types.StringType), types.SetUnknown(types.StringType),
		types.ObjectNull(nil), types.ObjectUnknown(nil), types.String{}, types.List{},
	}
	for _, value := range notKnown {
		if Known(value) {
			t.Errorf("Known(%v) = true", value)
		}
	}
}

func TestKeepPriorSpelling(t *testing.T) {
	tests := []struct {
		name       string
		prior, api types.String
		want       types.String
	}{
		{"keeps the prior spelling of the value the API stored", types.StringValue("Europe/Paris"), types.StringValue("europe/paris"), types.StringValue("Europe/Paris")},
		{"takes the API's value when it differs", types.StringValue("Europe/Paris"), types.StringValue("UTC"), types.StringValue("UTC")},
		{"takes the API's value without a prior", types.StringNull(), types.StringValue("UTC"), types.StringValue("UTC")},
		{"takes the API's value when the prior is unknown", types.StringUnknown(), types.StringValue("UTC"), types.StringValue("UTC")},
		{"stays null when the API holds none", types.StringValue("UTC"), types.StringNull(), types.StringNull()},
	}
	trimmed := func(prior, api string) bool { return strings.TrimSpace(prior) == api }
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := KeepPriorSpelling(test.prior, test.api, strings.EqualFold); !got.Equal(test.want) {
				t.Errorf("KeepPriorSpelling(%v, %v) = %v, want %v", test.prior, test.api, got, test.want)
			}
		})
	}
	// same reads the prior first and the API's value second.
	if got := KeepPriorSpelling(types.StringValue(" UTC "), types.StringValue("UTC"), trimmed); got.ValueString() != " UTC " {
		t.Errorf("KeepPriorSpelling passed the values to same in the wrong order: got %v", got)
	}
}

func TestKeepPriorCase(t *testing.T) {
	upper := types.StringValue("AAAAAAAA-0000-4000-8000-000000000001")
	if got := KeepPriorCase(upper, types.StringValue("aaaaaaaa-0000-4000-8000-000000000001")); !got.Equal(upper) {
		t.Errorf("KeepPriorCase kept %v, want the configured spelling", got)
	}
	if got := KeepPriorCase(upper, types.StringValue("bbbbbbbb-0000-4000-8000-000000000001")); got.ValueString() != "bbbbbbbb-0000-4000-8000-000000000001" {
		t.Errorf("KeepPriorCase = %v, want the API's value", got)
	}
	// A nullable reference: StringPtr reads nil and "" as null, which stays null.
	empty := ""
	for _, api := range []*string{nil, &empty} {
		if got := KeepPriorCase(upper, StringPtr(api)); !got.IsNull() {
			t.Errorf("KeepPriorCase(%v, StringPtr(%v)) = %v, want null", upper, api, got)
		}
	}
}
