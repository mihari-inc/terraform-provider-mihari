# Escalation targets reference user accounts: use the member's user_id, not
# the membership id.
data "mihari_member" "ana" {
  email = "ana@example.com"
}

data "mihari_on_call_schedule" "primary" {
  name = "Primary"
}

data "mihari_notification_channel" "ops_slack" {
  name = "ops-slack"
}

# The policy Payments falls back to once nobody acknowledged its ladder.
resource "mihari_escalation_policy" "managers" {
  name = "Engineering managers"

  steps = [
    {
      methods = ["push", "email"]
      targets = [{ type = "user", id = data.mihari_member.ana.user_id }]
    },
  ]
}

resource "mihari_escalation_policy" "payments" {
  name        = "Payments"
  description = "Primary on-call first, then Ana, then everyone."

  # Steps run in this order. Each delay counts from the previous step.
  steps = [
    {
      # Right away: whoever is on call, by push and email, plus the Slack channel.
      methods     = ["push", "email"]
      channel_ids = [data.mihari_notification_channel.ops_slack.id]
      targets = [
        { type = "schedule", id = data.mihari_on_call_schedule.primary.id },
      ]
    },
    {
      # 15 minutes later: call and text Ana. call/sms need the Platform plan
      # and are billed per responder they can reach.
      delay_minutes = 15
      methods       = ["call", "sms"]
      targets = [
        { type = "user", id = data.mihari_member.ana.user_id },
      ]
    },
    {
      # 30 minutes after that: email every active owner, admin and responder.
      delay_minutes = 30
      methods       = ["email"]
      targets       = [{ type = "everyone" }]
    },
  ]

  # Still nobody: 20 minutes after the last step the steps run again from the
  # first, twice at most, then the managers' policy takes the incident over.
  # Unset, the steps run once and there is no fallback.
  repeat_count         = 2
  repeat_delay_minutes = 20
  fallback_policy_id   = mihari_escalation_policy.managers.id
}

# Attach the policy with escalation_policy_id on mihari_monitor and
# mihari_heartbeat resources:
#
#   escalation_policy_id = mihari_escalation_policy.payments.id

# Rule steps (kind = "rule") page nobody: when the ladder reaches one and its
# condition holds, the incident is handed to another policy, or paging stops.
resource "mihari_escalation_policy" "payments_night" {
  name = "Payments (night)"

  steps = [
    {
      methods = ["call"]
      targets = [
        { type = "schedule", id = data.mihari_on_call_schedule.primary.id },
      ]
    },
  ]
}

variable "low_severity_id" {
  description = "ID of the organization's \"Low\" severity (Copy severity ID in On-call › Severities)."
  type        = string
}

resource "mihari_escalation_policy" "payments_day" {
  name = "Payments (day)"

  steps = [
    {
      # On week nights (Paris time), the night policy takes the incident over
      # and this ladder ends here.
      kind = "rule"
      rule = {
        condition = {
          type     = "time"
          timezone = "Europe/Paris"
          days     = ["MO", "TU", "WE", "TH", "FR"]
          from     = "20:00"
          to       = "08:00"
        }
        action = "hand_off"
      }
      hand_off_policy_id = mihari_escalation_policy.payments_night.id
    },
    {
      # Otherwise: whoever is on call, by push and email.
      methods = ["push", "email"]
      targets = [
        { type = "schedule", id = data.mihari_on_call_schedule.primary.id },
      ]
    },
    {
      # 15 minutes later, a "Low" incident stops here: nobody else is paged.
      delay_minutes = 15
      kind          = "rule"
      rule = {
        condition = {
          type         = "severity"
          severity_ids = [var.low_severity_id]
        }
        action = "stop"
      }
    },
    {
      # 5 minutes after that, any other incident reaches everyone.
      delay_minutes = 5
      methods       = ["email"]
      targets       = [{ type = "everyone" }]
    },
  ]
}

# A runbook step (kind = "runbook") holds the policy's runbook, the Markdown
# steps to follow (a "- [ ]" line is a task). It pages nobody: the ladder goes
# on past it. A policy has one runbook step at most.
resource "mihari_escalation_policy" "payments_runbook" {
  name = "Runbook: Payments"

  steps = [
    {
      kind    = "runbook"
      runbook = <<-EOT
        - [ ] Check the [payments dashboard](https://grafana.example.com/d/payments)
        - [ ] Roll back the last deploy if it is less than an hour old
        - [ ] Post an update on the status page
      EOT
    },
  ]
}

# A rule can run another policy, then let the ladder go on (action = "run"):
# here, an incident a monitor opened receives the payments runbook first, and
# every incident is then paged as usual. One rule per case gives each kind of
# incident its own runbook.
resource "mihari_escalation_policy" "payments_with_runbook" {
  name = "Payments (with runbook)"

  steps = [
    {
      kind = "rule"
      rule = {
        condition = {
          type    = "source"
          sources = ["monitor"]
        }
        action = "run"
      }
      run_policy_id = mihari_escalation_policy.payments_runbook.id
    },
    {
      methods = ["push", "email"]
      targets = [
        { type = "schedule", id = data.mihari_on_call_schedule.primary.id },
      ]
    },
  ]
}

# A page step can run another policy instead of paging anyone itself: that
# policy's steps, repeats and fallback run, then this ladder goes on with its
# next step. One ladder, or one runbook, is then shared by several policies
# instead of being copied into each.
resource "mihari_escalation_policy" "checkout" {
  name = "Checkout"

  steps = [
    { run_policy_id = mihari_escalation_policy.payments_runbook.id },
    { run_policy_id = mihari_escalation_policy.payments.id },
    {
      # 10 minutes after the payments ladder is done: email everyone.
      delay_minutes = 10
      methods       = ["email"]
      targets       = [{ type = "everyone" }]
    },
  ]
}
