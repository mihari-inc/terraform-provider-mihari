# Participants are user accounts: use the member's user_id, not the
# membership id.
data "mihari_member" "ana" {
  email = "ana@example.com"
}

data "mihari_member" "bob" {
  email = "bob@example.com"
}

# Two rotations on call together. "Weekly": Ana takes the pager on Monday at
# 09:00 Paris time, Bob on Thursday at 09:00, then Ana again the next Monday;
# each shift lasts until the next listed day. Weekdays are UTC weekdays: they
# only differ from Paris days for hand-offs near midnight. "Office hours":
# Bob also answers on weekdays from 09:00 to 18:00, Paris time.
resource "mihari_on_call_schedule" "payments_primary" {
  name     = "Payments primary"
  color    = "violet"
  timezone = "Europe/Paris"

  rotations = [
    {
      name          = "Weekly"
      start         = "2026-01-05T09:00:00+01:00"
      rotation_type = "weekly"
      weekdays      = ["MO", "TH"]
      participants = [
        { type = "user", id = data.mihari_member.ana.user_id },
        { type = "user", id = data.mihari_member.bob.user_id },
      ]
    },
    {
      name          = "Office hours"
      start         = "2026-01-05T09:00:00+01:00"
      rotation_type = "daily"
      participants  = [{ type = "user", id = data.mihari_member.bob.user_id }]
      active_windows = [
        { days = ["MO", "TU", "WE", "TH", "FR"], from = "09:00", to = "18:00" },
      ]
    },
  ]
}

# Daily: a new participant every 24 hours at 08:00 New York time, around the
# clock.
resource "mihari_on_call_schedule" "support" {
  name     = "Support"
  timezone = "America/New_York"

  rotations = [{
    name          = "Support"
    start         = "2026-01-05T08:00:00-05:00"
    rotation_type = "daily"
    participants = [
      { type = "user", id = data.mihari_member.bob.user_id },
      { type = "user", id = data.mihari_member.ana.user_id },
    ]
  }]
}

# Custom: 12-hour shifts from 07:00 UTC. The list is the rotation order and
# may repeat people: Ana gets two shifts out of three. A team (its ID from
# "Copy team ID" in Settings › Organization › Teams) pages its members.
resource "mihari_on_call_schedule" "infrastructure" {
  name = "Infrastructure"

  rotations = [{
    name          = "12-hour shifts"
    start         = "2026-01-05T07:00:00Z"
    rotation_type = "custom"
    shift_minutes = 720
    participants = [
      { type = "user", id = data.mihari_member.ana.user_id },
      { type = "user", id = data.mihari_member.bob.user_id },
      { type = "user", id = data.mihari_member.ana.user_id },
    ]
  }]
}

# Page whoever is on call with an escalation policy step target:
#
#   targets = [{ type = "schedule", id = mihari_on_call_schedule.payments_primary.id }]

output "payments_primary_calendar" {
  description = "Private iCalendar feed of the schedule: anyone with the URL can read it."
  value       = mihari_on_call_schedule.payments_primary.ics_url
  sensitive   = true
}
