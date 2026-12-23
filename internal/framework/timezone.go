package framework

import (
	// Time zones are validated, and the hand-offs of an on-call schedule
	// rendered, with time.LoadLocation. Embedding the IANA database keeps that
	// working on hosts without one (Windows, minimal CI images): ~450 KB in
	// the provider binary.
	_ "time/tzdata"

	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// What a zone database holds next to its zones, by name and by directory:
// time.LoadLocation loads any of these files, and the API refuses them all.
var (
	notZones           = []string{"Factory", "posixrules", "localtime"}
	notZoneDirectories = []string{"posix/", "right/"}
)

// isTimezone reports whether zone is an IANA time zone name such as
// `Europe/Paris` or `UTC`: no raw offset, no "Local", no surrounding space,
// and none of the files of a zone database that are not zones.
//
// It is a first filter, and the API has the last word. The lists above cover
// the known non-zones, no more. The API accepts what `Intl.DateTimeFormat`
// accepts, which includes ICU aliases such as `PST` and any letter case
// (`europe/paris`); time.LoadLocation refuses those on a case-sensitive zone
// database. A zone the API holds in such a spelling, set through another
// client, reads into the state, and no configuration can match it until the
// zone is renamed.
func isTimezone(zone string) bool {
	if zone == "" || zone == "Local" || strings.TrimSpace(zone) != zone || slices.Contains(notZones, zone) {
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

// ValidateTimezone answers the diagnostics of a time zone attribute: none
// when value is null, not known yet, or an IANA time zone name. It is what
// TimezoneValidator reports, for the checks that run outside a schema (on a
// plan, when a value was not known at validation): a mistake reported by
// both shows once.
func ValidateTimezone(at path.Path, value types.String) diag.Diagnostics {
	var diags diag.Diagnostics
	if !Known(value) || isTimezone(value.ValueString()) {
		return diags
	}
	diags.AddAttributeError(at, "Invalid timezone", fmt.Sprintf(
		"%q is not an IANA time zone name. Use a name such as \"Europe/Paris\", \"America/New_York\" or \"UTC\".",
		value.ValueString()))
	return diags
}

// TimezoneValidator accepts IANA time zone names on a string attribute.
func TimezoneValidator() validator.String { return timezoneValidator{} }

type timezoneValidator struct{}

func (timezoneValidator) Description(context.Context) string {
	return "value must be an IANA time zone name such as Europe/Paris or UTC"
}

func (v timezoneValidator) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (timezoneValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	resp.Diagnostics.Append(ValidateTimezone(req.Path, req.ConfigValue)...)
}
