package oncall_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/mihari-inc/terraform-provider-mihari/internal/acctest"
	"github.com/mihari-inc/terraform-provider-mihari/internal/client"
	"github.com/mihari-inc/terraform-provider-mihari/internal/services/oncall"
	"github.com/mihari-inc/terraform-provider-mihari/internal/services/oncall/oncallfake"
)

// Two addresses on Google Calendar's host, which a real platform resolves.
const (
	firstAddress  = "https://calendar.google.com/calendar/ical/mihari-acc/private-first/basic.ics"
	secondAddress = "https://calendar.google.com/calendar/ical/mihari-acc/private-second/basic.ics"
)

// writeOnly skips Terraform versions without write-only attributes.
var writeOnly = []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_11_0)}

// cadenceRotation is a cadence rotation next to the calendar one.
const cadenceRotation = `{
      name          = "Days"
      start         = "2026-01-05T09:00:00+01:00"
      rotation_type = "weekly"
      weekdays      = ["MO"]
      participants  = [` + me + `]
    }`

// expectAddress checks the address the fake holds for the rotation named
// "Primary" and how many writes sent one; nothing against a real platform,
// which never returns it.
func expectAddress(env *acctest.Env, scheduleID *string, want string, writes int) resource.TestCheckFunc {
	return acctest.FakeOnly(env, func(f *acctest.FakeAPI) error {
		got, n, ok := oncallfake.CalendarAddress(f, *scheduleID, "Primary")
		if !ok || got != want || n != writes {
			return fmt.Errorf("calendar address = %q (calendar rotation: %v), sent %d times; want %q, %d times",
				got, ok, n, want, writes)
		}
		return nil
	})
}

func calendarIs(want map[string]knownvalue.Check) statecheck.StateCheck {
	return statecheck.ExpectKnownValue(addr, inRotation(1, "calendar"), knownvalue.ObjectExact(want))
}

// A calendar rotation survives plan, apply and refresh without a change; its
// address is never stored, and sent on create, on a new url_wo_version and
// when the rotation becomes a calendar rotation again.
func TestOnCallScheduleResource_calendarRotation(t *testing.T) {
	env := acctest.New(t, domain())
	name := acctest.RandomName("oncall")
	var id string
	config := func(scheduleName, primary string) string {
		return schedule(env, `
  name     = "`+scheduleName+`"
  timezone = "Europe/Paris"
  rotations = [
    `+cadenceRotation+`,
    `+primary+`,
  ]`)
	}
	calendar := func(address string, version int) string {
		return fmt.Sprintf(`{
      name   = "Primary"
      source = "calendar"
      calendar = {
        url_wo         = %q
        url_wo_version = %d
        match_mode     = "name_in_title"
        provider       = "google_calendar"
      }
    }`, address, version)
	}
	cadence := `{
      name          = "Primary"
      start         = "2026-01-05T09:00:00+01:00"
      rotation_type = "daily"
      participants  = [` + me + `]
    }`
	stored := func(version int64) statecheck.StateCheck {
		return calendarIs(map[string]knownvalue.Check{
			"url_wo":         knownvalue.Null(),
			"url_wo_version": knownvalue.Int64Exact(version),
			"match_mode":     knownvalue.StringExact(oncall.MatchName),
			"provider":       knownvalue.StringExact("google_calendar"),
		})
	}
	noCadence := []statecheck.StateCheck{
		rotationString(1, "source", oncall.SourceCalendar),
		statecheck.ExpectKnownValue(addr, inRotation(1, "start"), knownvalue.Null()),
		statecheck.ExpectKnownValue(addr, inRotation(1, "rotation_type"), knownvalue.Null()),
		statecheck.ExpectKnownValue(addr, inRotation(1, "weekdays"), knownvalue.Null()),
		statecheck.ExpectKnownValue(addr, inRotation(1, "shift_minutes"), knownvalue.Null()),
		statecheck.ExpectKnownValue(addr, inRotation(1, "participants"), knownvalue.Null()),
		statecheck.ExpectKnownValue(addr, inRotation(1, "active_windows"), knownvalue.Null()),
		statecheck.ExpectKnownValue(addr, inRotation(1, "handoff_time"), knownvalue.Null()),
		statecheck.ExpectKnownValue(addr, inRotation(1, "id"), knownvalue.NotNull()),
		rotationString(0, "source", oncall.SourceCadence),
		statecheck.ExpectKnownValue(addr, inRotation(0, "calendar"), knownvalue.Null()),
	}

	env.Test(resource.TestCase{
		TerraformVersionChecks: writeOnly,
		CheckDestroy:           checkDestroyed(env),
		Steps: []resource.TestStep{
			{
				Config: config(name, calendar(firstAddress, 1)),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionCreate),
					plancheck.ExpectKnownValue(addr, inRotation(1, "shift_minutes"), knownvalue.Null()),
					plancheck.ExpectKnownValue(addr, inRotation(1, "handoff_time"), knownvalue.Null()),
					plancheck.ExpectKnownValue(addr, inRotation(1, "calendar").AtMapKey("url_wo"), knownvalue.Null()),
				}},
				Check:             resource.ComposeTestCheckFunc(acctest.CaptureID(addr, &id), expectAddress(env, &id, firstAddress, 1)),
				ConfigStateChecks: append(noCadence, stored(1)),
			},
			// Plan again after the apply and its refresh: nothing to change.
			{Config: config(name, calendar(firstAddress, 1)), PlanOnly: true},
			{
				// A new address without a new version is not a change.
				Config: config(name, calendar(secondAddress, 1)),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
				Check: expectAddress(env, &id, firstAddress, 1),
			},
			{
				// Other updates keep the stored address, and the rotation's derived values stay known.
				Config: config(name+"-renamed", calendar(secondAddress, 1)),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					plancheck.ExpectKnownValue(addr, inRotation(1, "id"), knownvalue.NotNull()),
					plancheck.ExpectKnownValue(addr, inRotation(1, "shift_minutes"), knownvalue.Null()),
					plancheck.ExpectKnownValue(addr, inRotation(1, "handoff_time"), knownvalue.Null()),
				}},
				Check:             expectAddress(env, &id, firstAddress, 1),
				ConfigStateChecks: []statecheck.StateCheck{str("name", name+"-renamed"), stored(1)},
			},
			{
				// A new version sends the address.
				Config: config(name+"-renamed", calendar(secondAddress, 2)),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
				Check:             expectAddress(env, &id, secondAddress, 2),
				ConfigStateChecks: []statecheck.StateCheck{stored(2)},
			},
			{
				// The API returns neither the version nor the guide followed.
				ResourceName:      addr,
				ImportState:       true,
				ImportStateVerify: true,
				ImportStateVerifyIgnore: []string{
					"rotations.1.calendar.url_wo_version",
					"rotations.1.calendar.provider",
				},
			},
			{
				// Back to a cadence: the same rotation, its feed deleted.
				Config: config(name+"-renamed", cadence),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					plancheck.ExpectKnownValue(addr, inRotation(1, "id"), knownvalue.NotNull()),
				}},
				Check: acctest.FakeOnly(env, func(f *acctest.FakeAPI) error {
					if _, _, ok := oncallfake.CalendarAddress(f, id, "Primary"); ok {
						return fmt.Errorf("the cadence rotation kept its feed")
					}
					return nil
				}),
				ConfigStateChecks: []statecheck.StateCheck{
					rotationString(1, "source", oncall.SourceCadence),
					statecheck.ExpectKnownValue(addr, inRotation(1, "calendar"), knownvalue.Null()),
					rotationString(1, "rotation_type", oncall.RotationDaily),
				},
			},
			{
				// A calendar rotation again needs its address: sent, at an unchanged version.
				Config:            config(name+"-renamed", calendar(secondAddress, 2)),
				Check:             expectAddress(env, &id, secondAddress, 1),
				ConfigStateChecks: append(noCadence, stored(2)),
			},
		},
	})
}

// A calendar rotation made in the web app or the API is imported and
// managed without its address, which stays as it is until the
// configuration gives one with a version.
func TestOnCallScheduleResource_calendarRotationImported(t *testing.T) {
	env := acctest.New(t, domain())
	name := acctest.RandomName("oncall")
	var id string
	config := func(calendar string) string {
		return schedule(env, `
  name = "`+name+`"
  rotations = [{
    name     = "Primary"
    source   = "calendar"
    calendar = { `+calendar+` }
  }]`)
	}

	env.Test(resource.TestCase{
		TerraformVersionChecks: writeOnly,
		CheckDestroy:           checkDestroyed(env),
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					created, err := oncall.CreateSchedule(context.Background(), env.Client, oncall.ScheduleRequest{
						Name: client.Value(name),
						Rotations: client.Value([]oncall.RotationInput{{
							Name: "Primary", Source: oncall.SourceCalendar,
							Participants: []oncall.ParticipantInput{}, ActiveWindows: []oncall.ActiveWindow{},
							Calendar: &oncall.CalendarInput{URL: firstAddress},
						}}),
					})
					if err != nil {
						t.Fatalf("creating the schedule: %v", err)
					}
					id = created.ID
				},
				Config:             config(`match_mode = "email_in_title_or_attendees"`),
				ResourceName:       addr,
				ImportState:        true,
				ImportStateIdFunc:  func(*terraform.State) (string, error) { return id, nil },
				ImportStatePersist: true,
			},
			{
				// Without url_wo_version, the address set outside Terraform is left alone.
				Config: config(`match_mode = "email_in_title_or_attendees"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
				Check: expectAddress(env, &id, firstAddress, 1),
			},
			{
				// Managed from now on: the first version sends the address.
				Config: config(`url_wo = "` + secondAddress + `", url_wo_version = 1`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
				Check: expectAddress(env, &id, secondAddress, 2),
			},
		},
	})
}

// A calendar rotation that needs its address and has none fails at plan
// time: a new one, and a cadence rotation turned into one.
func TestOnCallScheduleResource_calendarRotationNeedsAnAddress(t *testing.T) {
	env := acctest.New(t, domain())
	name := acctest.RandomName("oncall")
	primary := func(rotation string) string {
		return schedule(env, `
  name      = "`+name+`"
  rotations = [`+rotation+`]`)
	}
	withoutAddress := primary(`{ name = "Primary", source = "calendar", calendar = { match_mode = "name_in_title" } }`)
	env.Test(resource.TestCase{
		TerraformVersionChecks: writeOnly,
		CheckDestroy:           checkDestroyed(env),
		Steps: []resource.TestStep{
			{Config: withoutAddress, PlanOnly: true, ExpectError: expectError(`Missing calendar address`)},
			{Config: primary(`{ name = "Primary", start = "2026-01-05T09:00:00Z", rotation_type = "daily", participants = [` + me + `] }`)},
			{Config: withoutAddress, PlanOnly: true, ExpectError: expectError(`Missing calendar address`)},
		},
	})
}

func TestOnCallScheduleResource_calendarValidation(t *testing.T) {
	env := acctest.New(t, domain())
	const feed = `calendar = { url_wo = "` + firstAddress + `", url_wo_version = 1 }`
	cfg := func(rotation string) string {
		return "resource \"mihari_on_call_schedule\" \"test\" {\n  name = \"validation\"\n  rotations = [" +
			rotation + "]\n}\n"
	}
	cases := []struct {
		rotation, err string
	}{
		{`{ name = "P", source = "calendar", participants = [], ` + feed + ` }`, `Unexpected participants`},
		{`{ name = "P", source = "calendar", start = "2026-01-05T08:00:00Z", ` + feed + ` }`, `Unexpected start`},
		{`{ name = "P", source = "calendar", rotation_type = "daily", ` + feed + ` }`, `Unexpected rotation_type`},
		{`{ name = "P", source = "calendar", active_windows = [{ days = ["MO"], from = "09:00", to = "18:00" }], ` + feed + ` }`, `Unexpected active_windows`},
		{`{ name = "P", source = "calendar" }`, `Missing calendar`},
		{`{ name = "P", start = "2026-01-05T08:00:00Z", rotation_type = "daily", participants = [], ` + feed + ` }`, `Unexpected calendar`},
		{`{ name = "P", rotation_type = "daily", participants = [] }`, `Missing start`},
		{`{ name = "P", start = "2026-01-05T08:00:00Z", participants = [] }`, `Missing rotation_type`},
		{`{ name = "P", start = "2026-01-05T08:00:00Z", rotation_type = "daily" }`, `Missing participants`},
		{`{ name = "P", source = "ical", start = "2026-01-05T08:00:00Z", rotation_type = "daily", participants = [] }`, `value must be one of`},
		{`{ name = "P", source = "calendar", calendar = { url_wo = "` + firstAddress + `" } }`, `must be specified when`},
		{`{ name = "P", source = "calendar", calendar = { url_wo_version = 1 } }`, `must be specified when`},
		{`{ name = "P", source = "calendar", calendar = { url_wo = "http://calendar.example.com/a.ics", url_wo_version = 1 } }`, `Invalid calendar address`},
		{`{ name = "P", source = "calendar", calendar = { match_mode = "guess" } }`, `value must be one of`},
		{`{ name = "P", source = "calendar", calendar = { provider = "caldav" } }`, `value must be one of`},
	}
	steps := make([]resource.TestStep, 0, len(cases))
	for _, tc := range cases {
		steps = append(steps, resource.TestStep{Config: cfg(tc.rotation), PlanOnly: true, ExpectError: expectError(tc.err)})
	}
	env.Test(resource.TestCase{TerraformVersionChecks: writeOnly, Steps: steps})
}

// Terraform validates with every variable unknown: an optional field passed
// through a module variable that is null is not refused before it is known.
func TestOnCallScheduleResource_calendarValidationOfUnknownValues(t *testing.T) {
	env := acctest.New(t, domain())
	config := members(env) + `
variable "windows" {
  type = list(object({ days = set(string), from = string, to = string }))
  default = null
}

variable "calendar" {
  type    = object({ url_wo = string, url_wo_version = number })
  default = null
}

variable "rotation_source" {
  type    = string
  default = "calendar"
}

resource "mihari_on_call_schedule" "test" {
  name = "` + acctest.RandomName("oncall") + `"
  rotations = [
    {
      name           = "Primary"
      source         = "calendar"
      active_windows = var.windows
      calendar       = { url_wo = "` + firstAddress + `", url_wo_version = 1 }
    },
    {
      name          = "Days"
      start         = "2026-01-05T09:00:00Z"
      rotation_type = "daily"
      participants  = [` + me + `]
      calendar      = var.calendar
    },
    {
      name     = "Secondary"
      source   = var.rotation_source
      calendar = { url_wo = "` + secondAddress + `", url_wo_version = 1 }
    },
  ]
}
`
	env.Test(resource.TestCase{
		TerraformVersionChecks: writeOnly,
		Steps:                  []resource.TestStep{{Config: config, PlanOnly: true, ExpectNonEmptyPlan: true}},
	})
}
