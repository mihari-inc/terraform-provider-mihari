package framework

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestIsTimezone(t *testing.T) {
	for _, zone := range []string{"UTC", "Europe/Paris", "America/New_York", "America/Argentina/Buenos_Aires", "Asia/Kolkata"} {
		if !isTimezone(zone) {
			t.Errorf("isTimezone(%q) = false", zone)
		}
	}
	refused := []string{
		"", "Local", "Paris", "Mars/Olympus", "+01:00", "-05", " UTC", "Europe/Paris ", "../etc/passwd",
		// Files of a zone database that are not zones.
		"Factory", "posixrules", "localtime", "posix/Europe/Paris", "right/Europe/Paris", "posix/UTC", "right/UTC",
	}
	for _, zone := range refused {
		if isTimezone(zone) {
			t.Errorf("isTimezone(%q) = true", zone)
		}
	}
}

func TestValidateTimezone(t *testing.T) {
	at := path.Root("timezone")
	for _, value := range []types.String{types.StringNull(), types.StringUnknown(), types.StringValue("Europe/Paris")} {
		if diags := ValidateTimezone(at, value); diags.HasError() {
			t.Errorf("ValidateTimezone(%v) = %v, want no error", value, diags)
		}
	}

	diags := ValidateTimezone(at, types.StringValue("Factory"))
	if diags.ErrorsCount() != 1 {
		t.Fatalf("diagnostics = %v, want exactly one error", diags)
	}
	if got := diags.Errors()[0].Summary(); got != "Invalid timezone" {
		t.Errorf("summary = %q", got)
	}
	if detail := diags.Errors()[0].Detail(); !strings.Contains(detail, `"Factory" is not an IANA time zone name`) {
		t.Errorf("detail = %q", detail)
	}
}

// TestTimezoneValidator: the schema validator and ValidateTimezone answer the
// same diagnostic, so one mistake reported by both shows once.
func TestTimezoneValidator(t *testing.T) {
	ctx := context.Background()
	at := path.Root("steps").AtListIndex(0).AtName("timezone")
	validate := func(value types.String) *validator.StringResponse {
		resp := &validator.StringResponse{}
		TimezoneValidator().ValidateString(ctx, validator.StringRequest{Path: at, ConfigValue: value}, resp)
		return resp
	}
	for _, value := range []types.String{types.StringNull(), types.StringUnknown(), types.StringValue("UTC")} {
		if resp := validate(value); resp.Diagnostics.HasError() {
			t.Errorf("validator(%v) = %v, want no error", value, resp.Diagnostics)
		}
	}

	resp := validate(types.StringValue("Mars/Olympus"))
	want := ValidateTimezone(at, types.StringValue("Mars/Olympus"))
	if !resp.Diagnostics.Equal(want) || want.ErrorsCount() != 1 {
		t.Fatalf("validator = %v, ValidateTimezone = %v", resp.Diagnostics, want)
	}
	resp.Diagnostics.Append(want...)
	if resp.Diagnostics.ErrorsCount() != 1 {
		t.Fatalf("the same mistake reported twice shows %d times", resp.Diagnostics.ErrorsCount())
	}
	if TimezoneValidator().Description(ctx) == "" || TimezoneValidator().MarkdownDescription(ctx) == "" {
		t.Error("the validator has no description")
	}
}
