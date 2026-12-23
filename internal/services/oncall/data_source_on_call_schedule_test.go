package oncall_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/mihari-inc/terraform-provider-mihari/internal/acctest"
	"github.com/mihari-inc/terraform-provider-mihari/internal/services/oncall"
)

// expectError compiles pattern with every space matching any whitespace run:
// Terraform wraps diagnostic text at 78 columns.
func expectError(pattern string) *regexp.Regexp {
	return regexp.MustCompile(strings.ReplaceAll(pattern, " ", `\s+`))
}

func TestOnCallScheduleDataSource(t *testing.T) {
	env := acctest.New(t, domain())
	name := acctest.RandomName("oncall")
	config := schedule(env, `
  name     = "`+name+`"
  color    = "green"
  timezone = "Europe/Paris"
  rotations = [{
    name          = "Weekdays"
    start         = "2026-01-05T09:00:00+01:00"
    rotation_type = "weekly"
    weekdays      = ["MO", "TH"]
    participants  = [`+me+`]
  }]`) + `
data "mihari_on_call_schedule" "by_id" {
  id = mihari_on_call_schedule.test.id
}

data "mihari_on_call_schedule" "by_name" {
  name = mihari_on_call_schedule.test.name
}

data "mihari_on_call_schedule" "by_upper_id" {
  id = upper(mihari_on_call_schedule.test.id)
}
`
	same := func(ds, attr string) statecheck.StateCheck {
		return statecheck.CompareValuePairs(addr, tfjsonpath.New(attr), ds, tfjsonpath.New(attr), compare.ValuesSame())
	}
	var checks []statecheck.StateCheck
	for _, ds := range []string{"data.mihari_on_call_schedule.by_id", "data.mihari_on_call_schedule.by_name"} {
		for _, attr := range []string{"id", "name", "color", "timezone", "rotations", "ics_url", "created_at"} {
			checks = append(checks, same(ds, attr))
		}
		checks = append(checks,
			// A rotation around the clock with one participant always pages them.
			statecheck.CompareValuePairs(ds, tfjsonpath.New("responders_now").AtSliceIndex(0).AtMapKey("user_id"),
				"data.mihari_member.me", tfjsonpath.New("user_id"), compare.ValuesSame()),
			statecheck.ExpectKnownValue(ds, tfjsonpath.New("responders_now"), knownvalue.ListExact([]knownvalue.Check{
				knownvalue.ObjectPartial(map[string]knownvalue.Check{
					"name":     knownvalue.NotNull(),
					"pageable": knownvalue.Bool(true),
				}),
			})),
			statecheck.ExpectKnownValue(ds, tfjsonpath.New("next_change_at"), knownvalue.Null()),
			statecheck.ExpectSensitiveValue(ds, tfjsonpath.New("ics_url")),
		)
	}

	// UUIDs are case-insensitive: the configured spelling of id is kept.
	checks = append(checks,
		statecheck.CompareValuePairs(addr, tfjsonpath.New("name"),
			"data.mihari_on_call_schedule.by_upper_id", tfjsonpath.New("name"), compare.ValuesSame()),
		statecheck.ExpectKnownValue("data.mihari_on_call_schedule.by_upper_id", tfjsonpath.New("id"),
			knownvalue.StringRegexp(regexp.MustCompile(`^[0-9A-F-]{36}$`))),
	)

	env.Test(resource.TestCase{
		CheckDestroy: checkDestroyed(env),
		Steps: []resource.TestStep{
			{Config: config, ConfigStateChecks: checks},
		},
	})
}

func TestOnCallScheduleDataSource_errors(t *testing.T) {
	env := acctest.New(t, domain())
	name := acctest.RandomName("oncall")
	twins := members(env) + `
resource "mihari_on_call_schedule" "a" {
  name = "` + name + `"
  rotations = [{
    name          = "Days"
    start         = "2026-01-05T08:00:00Z"
    rotation_type = "daily"
    participants  = [` + me + `]
  }]
}

resource "mihari_on_call_schedule" "b" {
  name = "` + name + `"
  rotations = [{
    name          = "Days"
    start         = "2026-01-05T08:00:00Z"
    rotation_type = "daily"
    participants  = [` + me + `]
  }]
}
`
	env.Test(resource.TestCase{
		CheckDestroy: checkDestroyed(env),
		Steps: []resource.TestStep{
			{
				Config:      `data "mihari_on_call_schedule" "x" {}`,
				ExpectError: expectError(`Missing Attribute Configuration`),
			},
			{
				Config: `
data "mihari_on_call_schedule" "x" {
  id   = "11111111-1111-4111-8111-111111111111"
  name = "both"
}`,
				ExpectError: expectError(`Invalid Attribute Combination`),
			},
			{
				Config:      `data "mihari_on_call_schedule" "x" { id = "not-a-uuid" }`,
				ExpectError: expectError(`must be a schedule ID`),
			},
			{
				Config:      `data "mihari_on_call_schedule" "x" { id = "11111111-1111-4111-8111-111111111111" }`,
				ExpectError: expectError(`On-call schedule not found`),
			},
			{
				Config:      `data "mihari_on_call_schedule" "x" { name = "` + name + `-missing" }`,
				ExpectError: expectError(`No on-call schedule of the organization is named`),
			},
			{
				// Schedule names are not unique: reading an ambiguous name fails.
				Config: twins + `
data "mihari_on_call_schedule" "x" {
  name       = mihari_on_call_schedule.a.name
  depends_on = [mihari_on_call_schedule.b]
}`,
				ExpectError: expectError(`Ambiguous on-call schedule name`),
			},
		},
	})
}

// The data source reads a calendar rotation's feed: its host and last sync,
// never its address.
func TestOnCallScheduleDataSource_calendarRotation(t *testing.T) {
	env := acctest.New(t, domain())
	const dataSource = "data.mihari_on_call_schedule.test"
	config := schedule(env, `
  name = "`+acctest.RandomName("oncall")+`"
  rotations = [{
    name     = "Primary"
    source   = "calendar"
    calendar = { url_wo = "`+firstAddress+`", url_wo_version = 1 }
  }]`) + `
data "mihari_on_call_schedule" "test" {
  id = mihari_on_call_schedule.test.id
}
`
	env.Test(resource.TestCase{
		TerraformVersionChecks: writeOnly,
		CheckDestroy:           checkDestroyed(env),
		Steps: []resource.TestStep{{
			Config: config,
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(dataSource, inRotation(0, "source"), knownvalue.StringExact(oncall.SourceCalendar)),
				statecheck.ExpectKnownValue(dataSource, inRotation(0, "start"), knownvalue.Null()),
				statecheck.ExpectKnownValue(dataSource, inRotation(0, "participants"), knownvalue.Null()),
				statecheck.ExpectKnownValue(dataSource, inRotation(0, "calendar"), knownvalue.ObjectPartial(map[string]knownvalue.Check{
					"url_host":   knownvalue.StringExact("calendar.google.com"),
					"match_mode": knownvalue.StringExact(oncall.MatchEmail),
				})),
			},
		}},
	})
}
