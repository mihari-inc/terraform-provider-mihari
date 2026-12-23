package oncall_test

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/mihari-inc/terraform-provider-mihari/internal/acctest"
	"github.com/mihari-inc/terraform-provider-mihari/internal/client"
	"github.com/mihari-inc/terraform-provider-mihari/internal/services/oncall"
	"github.com/mihari-inc/terraform-provider-mihari/internal/services/oncall/oncallfake"
)

const addr = "mihari_on_call_schedule.test"

func domain() acctest.Domain {
	return acctest.Domain{
		Resources:   oncall.Resources(),
		DataSources: oncall.DataSources(),
		Fakes:       []func(*acctest.FakeAPI){oncallfake.Register},
	}
}

// members declares data.mihari_member.me (and .second when the environment
// has a second active member).
func members(env *acctest.Env) string {
	out := fmt.Sprintf("data \"mihari_member\" \"me\" {\n  email = %q\n}\n", env.UserEmail())
	if second := env.SecondUserEmail(); second != "" {
		out += fmt.Sprintf("data \"mihari_member\" \"second\" {\n  email = %q\n}\n", second)
	}
	return out
}

// schedule renders a mihari_on_call_schedule "test" with the given body.
func schedule(env *acctest.Env, body string) string {
	return members(env) + "resource \"mihari_on_call_schedule\" \"test\" {\n" + body + "\n}\n"
}

func checkDestroyed(env *acctest.Env) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		for _, rs := range s.RootModule().Resources {
			if rs.Type != "mihari_on_call_schedule" {
				continue
			}
			_, err := oncall.GetSchedule(context.Background(), env.Client, rs.Primary.ID)
			if err == nil {
				return fmt.Errorf("on-call schedule %s still exists", rs.Primary.ID)
			}
			if !client.IsNotFound(err) {
				return err
			}
		}
		return nil
	}
}

// me is the participant of the configured member.
const me = `{ type = "user", id = data.mihari_member.me.user_id }`

func str(path string, want string) statecheck.StateCheck {
	return statecheck.ExpectKnownValue(addr, tfjsonpath.New(path), knownvalue.StringExact(want))
}

// rot is the path of an attribute of rotations[i].
func inRotation(i int, attr string) tfjsonpath.Path {
	return tfjsonpath.New("rotations").AtSliceIndex(i).AtMapKey(attr)
}

func rotationString(i int, attr, want string) statecheck.StateCheck {
	return statecheck.ExpectKnownValue(addr, inRotation(i, attr), knownvalue.StringExact(want))
}

func TestOnCallScheduleResource_lifecycle(t *testing.T) {
	env := acctest.New(t, domain())
	name := acctest.RandomName("oncall")
	hasSecond := env.SecondUserEmail() != ""

	weighted := me
	if hasSecond {
		weighted = me + `, { type = "user", id = data.mihari_member.second.user_id }, ` + me
	}
	nights := `{
      name           = "Nights"
      start          = "2026-01-05T20:00:00+01:00"
      rotation_type  = "weekly"
      weekdays       = ["MO"]
      participants   = [` + me + `]
      active_windows = [{ days = ["MO", "FR"], from = "20:00", to = "08:00" }]
    }`

	customChecks := []plancheck.PlanCheck{
		plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
		plancheck.ExpectKnownValue(addr, inRotation(0, "shift_minutes"), knownvalue.Int64Exact(720)),
		// A new time zone re-derives every hand-off time.
		plancheck.ExpectUnknownValue(addr, inRotation(0, "handoff_time")),
		plancheck.ExpectUnknownValue(addr, inRotation(1, "handoff_time")),
		plancheck.ExpectKnownValue(addr, inRotation(0, "id"), knownvalue.NotNull()),
	}
	customState := []statecheck.StateCheck{
		statecheck.ExpectKnownValue(addr, inRotation(0, "shift_minutes"), knownvalue.Int64Exact(720)),
		str("timezone", "America/New_York"),
		rotationString(0, "handoff_time", "03:00"),
		rotationString(0, "start", "2026-01-05T08:00:00Z"),
	}
	if hasSecond {
		customChecks = append(customChecks,
			plancheck.ExpectUnknownValue(addr, inRotation(0, "participants").AtSliceIndex(1).AtMapKey("name")))
		customState = append(customState,
			statecheck.ExpectKnownValue(addr, inRotation(0, "participants"), knownvalue.ListSizeExact(3)),
			statecheck.CompareValuePairs(addr, inRotation(0, "participants").AtSliceIndex(1).AtMapKey("id"),
				"data.mihari_member.second", tfjsonpath.New("user_id"), compare.ValuesSame()),
		)
	}

	env.Test(resource.TestCase{
		CheckDestroy: checkDestroyed(env),
		Steps: []resource.TestStep{
			{
				// One weekly rotation, defaults for color; start spelled with an offset.
				Config: schedule(env, `
  name     = "`+name+`"
  timezone = "Europe/Paris"
  rotations = [{
    name          = "Days"
    start         = "2026-01-05T09:00:00+01:00"
    rotation_type = "weekly"
    weekdays      = ["TH", "MO"]
    participants  = [`+me+`]
  }]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionCreate),
					plancheck.ExpectKnownValue(addr, tfjsonpath.New("color"), knownvalue.StringExact("aqua")),
					plancheck.ExpectKnownValue(addr, inRotation(0, "shift_minutes"), knownvalue.Null()),
					plancheck.ExpectUnknownValue(addr, inRotation(0, "id")),
					plancheck.ExpectUnknownValue(addr, tfjsonpath.New("ics_url")),
					plancheck.ExpectSensitiveValue(addr, tfjsonpath.New("ics_url")),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("id"), knownvalue.NotNull()),
					str("name", name),
					str("color", "aqua"),
					str("timezone", "Europe/Paris"),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("rotations"), knownvalue.ListSizeExact(1)),
					statecheck.ExpectKnownValue(addr, inRotation(0, "id"), knownvalue.NotNull()),
					rotationString(0, "name", "Days"),
					// The API answers 2026-01-05T08:00:00.000Z: the configured spelling is kept.
					rotationString(0, "start", "2026-01-05T09:00:00+01:00"),
					rotationString(0, "rotation_type", "weekly"),
					statecheck.ExpectKnownValue(addr, inRotation(0, "weekdays"), acctest.StringSetExact("MO", "TH")),
					statecheck.ExpectKnownValue(addr, inRotation(0, "shift_minutes"), knownvalue.Null()),
					statecheck.ExpectKnownValue(addr, inRotation(0, "active_windows"), knownvalue.Null()),
					rotationString(0, "handoff_time", "09:00"),
					statecheck.CompareValuePairs(addr, inRotation(0, "participants").AtSliceIndex(0).AtMapKey("id"),
						"data.mihari_member.me", tfjsonpath.New("user_id"), compare.ValuesSame()),
					statecheck.ExpectKnownValue(addr, inRotation(0, "participants").AtSliceIndex(0).AtMapKey("name"), knownvalue.NotNull()),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("ics_url"), knownvalue.StringRegexp(regexp.MustCompile(`/on-call/ical/`))),
					statecheck.ExpectSensitiveValue(addr, tfjsonpath.New("ics_url")),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("created_at"), knownvalue.NotNull()),
				},
			},
			{
				// The import spells start in the schedule's time zone: identical state.
				ResourceName:      addr,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				// In place: rename, recolor, switch to daily and respell start
				// (same instant), and add a night rotation with time ranges.
				Config: schedule(env, `
  name     = "`+name+`-daily"
  color    = "violet"
  timezone = "Europe/Paris"
  rotations = [
    {
      name          = "Days"
      start         = "2026-01-05T08:00:00Z"
      rotation_type = "daily"
      participants  = [`+me+`]
    },
    `+nights+`,
  ]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					plancheck.ExpectKnownValue(addr, inRotation(0, "shift_minutes"), knownvalue.Int64Exact(1440)),
					plancheck.ExpectKnownValue(addr, inRotation(0, "weekdays"), knownvalue.Null()),
					// Same rotation name, same instant, same zone: the derived values stay known.
					plancheck.ExpectKnownValue(addr, inRotation(0, "id"), knownvalue.NotNull()),
					plancheck.ExpectKnownValue(addr, inRotation(0, "handoff_time"), knownvalue.StringExact("09:00")),
					// A name is read from the account at each write.
					plancheck.ExpectUnknownValue(addr, inRotation(0, "participants").AtSliceIndex(0).AtMapKey("name")),
					// A new rotation gets its id from the API.
					plancheck.ExpectUnknownValue(addr, inRotation(1, "id")),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					str("name", name+"-daily"),
					str("color", "violet"),
					rotationString(0, "rotation_type", "daily"),
					rotationString(0, "start", "2026-01-05T08:00:00Z"),
					statecheck.ExpectKnownValue(addr, inRotation(0, "shift_minutes"), knownvalue.Int64Exact(1440)),
					rotationString(1, "name", "Nights"),
					rotationString(1, "handoff_time", "20:00"),
					statecheck.ExpectKnownValue(addr, inRotation(1, "active_windows"), knownvalue.ListExact([]knownvalue.Check{
						knownvalue.ObjectExact(map[string]knownvalue.Check{
							"days": acctest.StringSetExact("MO", "FR"),
							"from": knownvalue.StringExact("20:00"),
							"to":   knownvalue.StringExact("08:00"),
						}),
					})),
				},
			},
			{
				// Reordered: every rotation keeps its id and hand-off time,
				// matched by name.
				Config: schedule(env, `
  name     = "`+name+`-daily"
  color    = "violet"
  timezone = "Europe/Paris"
  rotations = [
    `+nights+`,
    {
      name          = "Days"
      start         = "2026-01-05T08:00:00Z"
      rotation_type = "daily"
      participants  = [`+me+`]
    },
  ]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					plancheck.ExpectKnownValue(addr, inRotation(0, "id"), knownvalue.NotNull()),
					plancheck.ExpectKnownValue(addr, inRotation(1, "id"), knownvalue.NotNull()),
					plancheck.ExpectKnownValue(addr, inRotation(0, "handoff_time"), knownvalue.StringExact("20:00")),
					plancheck.ExpectKnownValue(addr, inRotation(1, "handoff_time"), knownvalue.StringExact("09:00")),
				}},
				ConfigStateChecks: []statecheck.StateCheck{rotationString(0, "name", "Nights"), rotationString(1, "name", "Days")},
			},
			{
				// Custom 12-hour shifts in another zone, weighted rotation.
				Config: schedule(env, `
  name     = "`+name+`-daily"
  color    = "violet"
  timezone = "America/New_York"
  rotations = [
    {
      name          = "Days"
      start         = "2026-01-05T08:00:00Z"
      rotation_type = "custom"
      shift_minutes = 720
      participants  = [`+weighted+`]
    },
    `+nights+`,
  ]`),
				ConfigPlanChecks:  resource.ConfigPlanChecks{PreApply: customChecks},
				ConfigStateChecks: customState,
			},
			{
				// Back to one weekly rotation: shift_minutes is cleared (sent as
				// an explicit null) and the night rotation is deleted.
				Config: schedule(env, `
  name     = "`+name+`-daily"
  color    = "violet"
  timezone = "America/New_York"
  rotations = [{
    name          = "Days"
    start         = "2026-01-05T08:00:00Z"
    rotation_type = "weekly"
    weekdays      = ["FR"]
    participants  = [`+me+`]
  }]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					plancheck.ExpectKnownValue(addr, inRotation(0, "shift_minutes"), knownvalue.Null()),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("rotations"), knownvalue.ListSizeExact(1)),
					statecheck.ExpectKnownValue(addr, inRotation(0, "shift_minutes"), knownvalue.Null()),
					statecheck.ExpectKnownValue(addr, inRotation(0, "weekdays"), acctest.StringSetExact("FR")),
					statecheck.ExpectKnownValue(addr, inRotation(0, "participants"), knownvalue.ListSizeExact(1)),
				},
			},
		},
	})
}

func TestOnCallScheduleResource_clearOptional(t *testing.T) {
	env := acctest.New(t, domain())
	name := acctest.RandomName("oncall")
	rotations := `
  rotations = [{
    name          = "Shifts"
    start         = "2026-03-01T09:30:00+09:00"
    rotation_type = "custom"
    shift_minutes = 480
    participants  = [` + me + `]
  }]`
	env.Test(resource.TestCase{
		CheckDestroy: checkDestroyed(env),
		Steps: []resource.TestStep{
			{
				Config: schedule(env, `
  name     = "`+name+`"
  color    = "coral"
  timezone = "Asia/Tokyo"`+rotations),
				ConfigStateChecks: []statecheck.StateCheck{
					str("color", "coral"),
					str("timezone", "Asia/Tokyo"),
					rotationString(0, "handoff_time", "09:30"),
				},
			},
			{
				// Removing color and timezone resets them to their defaults.
				Config: schedule(env, `
  name = "`+name+`"`+rotations),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					plancheck.ExpectKnownValue(addr, tfjsonpath.New("color"), knownvalue.StringExact("aqua")),
					plancheck.ExpectKnownValue(addr, tfjsonpath.New("timezone"), knownvalue.StringExact("UTC")),
					plancheck.ExpectUnknownValue(addr, inRotation(0, "handoff_time")),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					str("color", "aqua"),
					str("timezone", "UTC"),
					rotationString(0, "handoff_time", "00:30"),
					rotationString(0, "start", "2026-03-01T09:30:00+09:00"),
				},
			},
		},
	})
}

func TestOnCallScheduleResource_outOfBand(t *testing.T) {
	env := acctest.New(t, domain())
	name := acctest.RandomName("oncall")
	config := schedule(env, `
  name     = "`+name+`"
  timezone = "Europe/Paris"
  rotations = [{
    name          = "Days"
    start         = "2026-01-05T09:00:00+01:00"
    rotation_type = "weekly"
    weekdays      = ["MO"]
    participants  = [`+me+`]
  }]`)
	var id, userID string
	capture := resource.ComposeTestCheckFunc(
		acctest.CaptureID(addr, &id),
		resource.TestCheckResourceAttrWith(addr, "rotations.0.participants.0.id", func(v string) error {
			userID = v
			return nil
		}),
	)
	ctx := context.Background()

	env.Test(resource.TestCase{
		CheckDestroy: checkDestroyed(env),
		Steps: []resource.TestStep{
			{Config: config, Check: capture},
			{
				// Edited in the web app: renamed, re-anchored, and a rotation
				// added. The plan restores the configuration.
				PreConfig: func() {
					user := []oncall.ParticipantInput{{Type: oncall.ParticipantUser, ID: userID}}
					_, err := oncall.UpdateSchedule(ctx, env.Client, id, oncall.ScheduleRequest{
						Name: client.Value(name + "-ui"),
						Rotations: client.Value([]oncall.RotationInput{
							{Name: "Days", RotationType: oncall.RotationWeekly, AnchorDate: "2026-02-02T07:30:00.000Z",
								ByDays: []string{"MO"}, Participants: user, ActiveWindows: []oncall.ActiveWindow{}},
							{Name: "Added in the web app", RotationType: oncall.RotationDaily, AnchorDate: "2026-02-02T07:30:00.000Z",
								ByDays: []string{}, Participants: user, ActiveWindows: []oncall.ActiveWindow{}},
						}),
					})
					if err != nil {
						t.Fatalf("out-of-band update: %v", err)
					}
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					plancheck.ExpectKnownValue(addr, tfjsonpath.New("rotations"), knownvalue.ListSizeExact(1)),
					plancheck.ExpectKnownValue(addr, inRotation(0, "start"), knownvalue.StringExact("2026-01-05T09:00:00+01:00")),
					plancheck.ExpectKnownValue(addr, inRotation(0, "id"), knownvalue.NotNull()),
					plancheck.ExpectUnknownValue(addr, inRotation(0, "handoff_time")),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					str("name", name),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("rotations"), knownvalue.ListSizeExact(1)),
					rotationString(0, "start", "2026-01-05T09:00:00+01:00"),
					rotationString(0, "handoff_time", "09:00"),
				},
			},
			{
				// Deleted outside Terraform: the refresh drops it and the plan recreates it.
				PreConfig: func() {
					if err := oncall.DeleteSchedule(ctx, env.Client, id); err != nil {
						t.Fatalf("out-of-band delete: %v", err)
					}
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionCreate),
				}},
			},
		},
	})
}

// A member renamed since the last write: the refresh keeps the stored name,
// and the next write names them from their account without an inconsistent
// result.
func TestOnCallScheduleResource_memberRenamed(t *testing.T) {
	if acctest.RealMode() {
		t.Skip("renames a member of the fake organization")
	}
	env := acctest.New(t, domain())
	config := func(color string) string {
		return schedule(env, `
  name  = "`+acctest.RandomName("oncall")+`"
  color = "`+color+`"
  rotations = [{
    name          = "Days"
    start         = "2026-01-05T08:00:00Z"
    rotation_type = "daily"
    participants  = [`+me+`]
  }]`)
	}
	name := inRotation(0, "participants").AtSliceIndex(0).AtMapKey("name")
	env.Test(resource.TestCase{
		CheckDestroy: checkDestroyed(env),
		Steps: []resource.TestStep{
			{Config: config("aqua")},
			{
				PreConfig: func() {
					env.Fake.Do(func() {
						renamed := "Olivia Renamed"
						env.Fake.Members[0].Name = &renamed
					})
				},
				Config: config("coral"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectUnknownValue(addr, name),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, name, knownvalue.StringExact("Olivia Renamed")),
				},
			},
		},
	})
}

// A team stands for its members, and a pending invitation is named by its
// membership id.
func TestOnCallScheduleResource_teamsAndInvitations(t *testing.T) {
	if acctest.RealMode() {
		t.Skip("needs a team and a pending invitation of the fake organization")
	}
	const team = "7c3d4e5f-6a7b-4c8d-8e9f-1a2b3c4d5e6f"
	env := acctest.New(t, domain())
	env.Fake.Do(func() {
		env.Fake.RegisterLookup("team", func(id string) (string, bool) { return "Platform", id == team })
	})
	config := `
data "mihari_member" "invited" {
  email = "` + acctest.FakeInvitedEmail + `"
}

resource "mihari_on_call_schedule" "test" {
  name = "` + acctest.RandomName("oncall") + `"
  rotations = [{
    name          = "Platform"
    start         = "2026-01-05T08:00:00Z"
    rotation_type = "daily"
    participants = [
      { type = "team", id = "` + team + `" },
      { type = "user", id = data.mihari_member.invited.id },
    ]
  }]
}
`
	env.Test(resource.TestCase{
		CheckDestroy: checkDestroyed(env),
		Steps: []resource.TestStep{{
			Config: config,
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(addr, inRotation(0, "participants"), knownvalue.ListExact([]knownvalue.Check{
					knownvalue.ObjectExact(map[string]knownvalue.Check{
						"type": knownvalue.StringExact("team"),
						"id":   knownvalue.StringExact(team),
						"name": knownvalue.StringExact("Platform"),
					}),
					knownvalue.ObjectPartial(map[string]knownvalue.Check{
						"type": knownvalue.StringExact("user"),
						"name": knownvalue.StringExact(acctest.FakeInvitedEmail),
					}),
				})),
			},
		}},
	})
}

func TestOnCallScheduleResource_importErrors(t *testing.T) {
	env := acctest.New(t, domain())
	config := schedule(env, `
  name = "`+acctest.RandomName("oncall")+`"
  rotations = [{
    name          = "Days"
    start         = "2026-01-05T08:00:00Z"
    rotation_type = "daily"
    participants  = [`+me+`]
  }]`)
	env.Test(resource.TestCase{
		CheckDestroy: checkDestroyed(env),
		Steps: []resource.TestStep{
			{Config: config},
			{
				ResourceName:  addr,
				ImportState:   true,
				ImportStateId: "not-a-uuid",
				ExpectError:   expectError(`Invalid import ID`),
			},
			{
				ResourceName:  addr,
				ImportState:   true,
				ImportStateId: "11111111-1111-4111-8111-111111111111",
				ExpectError:   expectError(`Cannot import non-existent remote object`),
			},
		},
	})
}

func TestOnCallScheduleResource_validation(t *testing.T) {
	env := acctest.New(t, domain())
	const user = `{ type = "user", id = "00000000-0000-4000-9000-000000000001" }`
	cfg := func(attrs, rotations string) string {
		return "resource \"mihari_on_call_schedule\" \"test\" {\n  name = \"validation\"\n" + attrs +
			"\n  rotations = [" + rotations + "]\n}\n"
	}
	one := func(body string) string {
		return cfg("", `{
    name  = "Days"
    start = "2026-01-05T08:00:00Z"
    participants = [`+user+`]
    `+body+`
  }`)
	}
	cases := []struct {
		config string
		err    string
	}{
		{one(`rotation_type = "weekly"`), `Missing weekdays`},
		{one(`rotation_type = "weekly"
    weekdays = ["MO"]
    shift_minutes = 60`), `Unexpected shift_minutes`},
		{one(`rotation_type = "daily"
    weekdays = ["MO"]`), `Unexpected weekdays`},
		{one(`rotation_type = "daily"
    shift_minutes = 720`), `Invalid shift_minutes`},
		{one(`rotation_type = "custom"`), `Missing shift_minutes`},
		{one(`rotation_type = "custom"
    shift_minutes = 60
    weekdays = ["MO"]`), `Unexpected weekdays`},
		{one(`rotation_type = "custom"
    shift_minutes = 10`), `between 15 and 525600`},
		{one(`rotation_type = "hourly"`), `value must be one of`},
		{one(`rotation_type = "weekly"
    weekdays = ["XX"]`), `value must be one of`},
		{one(`rotation_type = "weekly"
    weekdays = []`), `set must contain at least 1 elements`},
		{one(`rotation_type = "daily"
    active_windows = []`), `list must contain at least 1 elements`},
		{one(`rotation_type = "daily"
    active_windows = [{ days = ["MO"], from = "9:00", to = "18:00" }]`), `must be HH:MM`},
		{one(`rotation_type = "daily"
    active_windows = [{ days = [], from = "09:00", to = "18:00" }]`), `set must contain at least 1 elements`},
		{cfg(`color = "pink"`, `{ name = "Days", start = "2026-01-05T08:00:00Z", rotation_type = "daily", participants = [] }`), `value must be one of`},
		{cfg(`timezone = "Mars/Olympus_Mons"`, `{ name = "Days", start = "2026-01-05T08:00:00Z", rotation_type = "daily", participants = [] }`), `Invalid timezone`},
		// A file of the zone database that is not a zone (the shared validator).
		{cfg(`timezone = "Factory"`, `{ name = "Days", start = "2026-01-05T08:00:00Z", rotation_type = "daily", participants = [] }`), `Invalid timezone`},
		{cfg("", ""), `list must contain at least 1 elements`},
		{cfg("", `{ name = "Days", start = "2026-01-05 09:00", rotation_type = "daily", participants = [] }`), `Invalid start`},
		{cfg("", `{ name = "Days", start = "2026-01-05T09:00:00.0001Z", rotation_type = "daily", participants = [] }`), `sub-millisecond`},
		{cfg("", `{ name = "Days", start = "2026-01-05T09:00:00Z", rotation_type = "daily", participants = [{ type = "user", id = "alice@example.com" }] }`), `must be a user, membership or team ID`},
		{cfg("", `{ name = "Days", start = "2026-01-05T09:00:00Z", rotation_type = "daily", participants = [{ type = "everyone", id = "00000000-0000-4000-9000-000000000001" }] }`), `value must be one of`},
		{cfg("", `{ name = " Days ", start = "2026-01-05T09:00:00Z", rotation_type = "daily", participants = [] }`), `must not start or end with whitespace`},
		{cfg("", `{ name = "Days", start = "2026-01-05T09:00:00Z", rotation_type = "daily", participants = [] },
    { name = "DAYS", start = "2026-01-05T09:00:00Z", rotation_type = "daily", participants = [] }`), `Duplicate rotation name`},
		{strings.Replace(one(`rotation_type = "daily"`), `"validation"`, `" padded "`, 1), `must not start or end with whitespace`},
	}
	steps := make([]resource.TestStep, 0, len(cases))
	for _, tc := range cases {
		steps = append(steps, resource.TestStep{Config: tc.config, PlanOnly: true, ExpectError: expectError(tc.err)})
	}
	env.Test(resource.TestCase{Steps: steps})
}

func TestOnCallScheduleResource_apiRejectsParticipant(t *testing.T) {
	env := acctest.New(t, domain())
	env.Test(resource.TestCase{
		CheckDestroy: checkDestroyed(env),
		Steps: []resource.TestStep{{
			// Well-formed, but not the user ID of an active member.
			Config: `
resource "mihari_on_call_schedule" "test" {
  name = "` + acctest.RandomName("oncall") + `"
  rotations = [{
    name          = "Days"
    start         = "2026-01-05T08:00:00Z"
    rotation_type = "daily"
    participants  = [{ type = "user", id = "11111111-1111-4111-8111-111111111111" }]
  }]
}`,
			ExpectError: expectError(`(?s)Unable to create on-call schedule.*HTTP 400.*rotations.0.participants.0 is not a member or a team`),
		}},
	})
}

func TestOnCallScheduleResource_deleteWhileReferenced(t *testing.T) {
	if acctest.RealMode() {
		t.Skip("simulates an escalation policy reference through the fake")
	}
	env := acctest.New(t, domain())
	referenced := false
	env.Fake.RegisterReferrer(func(kind, _ string) []string {
		if referenced && kind == "on_call_schedule" {
			return []string{"Payments escalation"}
		}
		return nil
	})
	config := schedule(env, `
  name = "`+acctest.RandomName("oncall")+`"
  rotations = [{
    name          = "Days"
    start         = "2026-01-05T08:00:00Z"
    rotation_type = "daily"
    participants  = [`+me+`]
  }]`)

	env.Test(resource.TestCase{
		CheckDestroy: checkDestroyed(env),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:   func() { env.Fake.Do(func() { referenced = true }) },
				Config:      members(env),
				ExpectError: expectError(`(?s)Unable to delete on-call schedule.*HTTP 409.*used by escalation policies: Payments escalation`),
			},
			{
				PreConfig: func() { env.Fake.Do(func() { referenced = false }) },
				Config:    members(env),
			},
		},
	})
}

// Cadence attributes computed from other resources are unknown when the
// configuration is validated: the rules are enforced again at apply, before
// any API call, instead of failing with an inconsistent result.
func TestOnCallScheduleResource_cadenceKnownOnlyAtApply(t *testing.T) {
	env := acctest.New(t, domain())
	name := acctest.RandomName("oncall")
	config := func(rotation, extra string) string {
		return members(env) + `
resource "terraform_data" "cadence" {
  input = { days = ["MO"], minutes = 60 }
}

resource "mihari_on_call_schedule" "test" {
  name = "` + name + `"
  rotations = [{
    name          = "Days"
    start         = "2026-01-05T08:00:00Z"
    rotation_type = "` + rotation + `"
    participants  = [` + me + `]
` + extra + `
  }]
}
`
	}
	env.Test(resource.TestCase{
		CheckDestroy: checkDestroyed(env),
		Steps: []resource.TestStep{
			{
				Config:      config("daily", `weekdays = terraform_data.cadence.output.days`),
				ExpectError: expectError(`Unexpected weekdays`),
			},
			{
				Config:      config("weekly", "weekdays = [\"MO\"]\nshift_minutes = terraform_data.cadence.output.minutes"),
				ExpectError: expectError(`Unexpected shift_minutes`),
			},
			{
				// Known-at-apply values that satisfy the rules apply cleanly.
				Config: config("weekly", `weekdays = terraform_data.cadence.output.days`),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, inRotation(0, "weekdays"), acctest.StringSetExact("MO")),
				},
			},
		},
	})
}
