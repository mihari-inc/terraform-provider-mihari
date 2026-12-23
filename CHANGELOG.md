# Changelog

All notable changes to the Mihari Terraform provider. Versions follow [Semantic Versioning](https://semver.org);
tags are `terraform-provider/vX.Y.Z` in the Mihari monorepo and `vX.Y.Z` on the GitHub mirror.

## 2.0.0 (unreleased)

Rewrite against the current Mihari `/v1` API. Provider 1.x called an API that no longer exists (every request answers
`404`), so 1.x state cannot be reused: follow the [upgrade guide](templates/guides/upgrade-v2.md).

BREAKING CHANGES:

* provider: `organization_id` is deprecated and ignored — the API token determines the organization. `api_url` is now
  optional and defaults to `https://platform.mihari.io`.
* resource/mihari_monitor: new schema (`target`, `interval_seconds`, `timeout_ms`, `request_headers`, `paused`,
  `escalation_policy_id`, …); monitor types are now `http`, `tcp`, `ping`, `ssl`, `dns`, `browser`.
* resource/mihari_heartbeat: schedules are cron expressions (`cron`, `grace_seconds`); new sensitive `ping_url`.
* resource/mihari_status_page: `company_name` → `name`, `subdomain` → `slug`; sections and components are separate
  resources; the password is a write-only attribute (`password_wo`, Terraform ≥ 1.11).
* resource/mihari_policy: removed, replaced by `mihari_escalation_policy`.
* resource/mihari_on_call_calendar, resource/mihari_on_call_rotation: removed, replaced by `mihari_on_call_schedule`.
* data-source/mihari_policy: removed, replaced by `mihari_escalation_policy`.
* State written by 1.x is refused with an explicit error instead of being silently dropped.

FEATURES:

* **New resources:** `mihari_escalation_policy`, `mihari_on_call_schedule`, `mihari_notification_channel`,
  `mihari_status_page_section`, `mihari_status_page_component`, `mihari_telemetry_source`, `mihari_error_application`.
* **New data sources:** `mihari_escalation_policy`, `mihari_on_call_schedule`, `mihari_notification_channel`,
  `mihari_heartbeat`, `mihari_telemetry_source`, `mihari_member`, `mihari_members`, `mihari_regions`.
* Every resource supports `terraform import` (and `import` blocks).

ENHANCEMENTS:

* Optional attributes can now be cleared (explicit `null` on update) — 1.x could never unset a field.
* Secrets are `Sensitive` (heartbeat ping URL, ingest tokens, DSNs, webhook URLs) or write-only (status page password).
* Automatic retries on rate limiting (`429`, honouring `Retry-After`) and on transient gateway errors for idempotent
  calls; actionable error messages for plan limits (`403`) and conflicts (`409`).
* `User-Agent` carries the provider and Terraform versions.
* resource/mihari_escalation_policy, data-source/mihari_escalation_policy: `team` targets — a step pages the
  team's active owners, admins and responders; a deleted team is removed from every step server-side (drift).
* resource/mihari_on_call_schedule, data-source/mihari_on_call_schedule: a schedule holds its `rotations`, on call
  together, each keyed by its `name`: its cadence, its `participants` (users, pending invitations and teams) and its
  `active_windows` (time ranges in the schedule's time zone). The resource owns every rotation of the schedules it
  manages. The data source reads who the schedule pages over all its rotations (`responders_now`) and when that
  changes (`next_change_at`).
* resource/mihari_on_call_schedule, data-source/mihari_on_call_schedule: calendar rotations (`source = "calendar"`)
  — the people on call are the members the calendar events of an iCal feed name; such a rotation has no `start`,
  `rotation_type`, `weekdays`, `shift_minutes`, `participants` nor `active_windows`, which are now optional. Its
  `calendar` block takes the address as a write-only `url_wo` (Terraform ≥ 1.11, never in the state), sent when the
  rotation becomes a calendar rotation and whenever `url_wo_version` changes, with `match_mode` and `provider`. A
  calendar rotation made in the app can be imported and declared without its address, which is then kept; like any
  rotation, one the configuration does not declare is removed by the next apply. The data source reads a calendar
  rotation's feed: its host and its last sync, never its address.
* resource/mihari_escalation_policy, data-source/mihari_escalation_policy: `uses_incident_severity` on a step — the
  step pages with the methods of the incident's severity instead of its own `methods`, which must then be empty.
  An older provider updating a policy whose step uses the incident's severity (set in the app) gets a `400` naming
  `usesIncidentSeverity`: upgrade first.
* resource/mihari_escalation_policy, data-source/mihari_escalation_policy: rule steps (`kind = "rule"`, `rule`,
  `hand_off_policy_id`) — a step that pages nobody and, when its condition holds (a weekly time window, the
  incident's severity, what opened the incident), hands the incident to another policy or stops the escalation.
  `targets` is optional on a step: none on a rule step, 1 to 50 on a page step.
* resource/mihari_escalation_policy, data-source/mihari_escalation_policy: a rule's `action` may be `run` — when its
  condition holds, the policy of the step's `run_policy_id` runs (its steps, repeats and fallback; a `Runbook: …`
  policy hands the incident its runbook), then the ladder goes on with its next step: one ladder gives each kind of
  incident its own runbook. `run_policy_id` is required on such a rule and unset on any other rule.
* resource/mihari_escalation_policy, data-source/mihari_escalation_policy: `run_policy_id` on a page step — the step
  runs another policy (its steps, repeats and fallback) instead of paging, then the ladder goes on with its next
  step. Such a step has no `targets`, `methods` nor `channel_ids`.
* resource/mihari_escalation_policy, data-source/mihari_escalation_policy: `repeat_count`, `repeat_delay_minutes` and
  `fallback_policy_id` — while nobody acknowledges, the steps run again (0 to 9 more passes, each 1 to 10080 minutes
  after the last step), then the policy falls back to its fallback policy. The repeats are only managed when set
  (unset: the API's `0` and `10` on create, the value the app holds on update); an unset `fallback_policy_id` is no
  fallback, so one set in the app shows as drift. The provider used to neither read nor write them: a policy set in
  the app to repeat or fall back kept doing so, unseen by Terraform.
* resource/mihari_escalation_policy, data-source/mihari_escalation_policy: runbook steps (`kind = "runbook"`,
  `runbook`) — a step that holds the policy's runbook (Markdown, at most 5000 characters, every link an absolute
  `http(s)` URL without credentials or a `mailto:` address); it pages nobody, and the ladder goes on past it. A policy has one runbook step at most; one runbook for several ladders is a
  policy of its own that a step of each runs (`run_policy_id`). The API does not store the blank lines above a
  runbook nor the whitespace after it: the configured text is kept, so a heredoc's final newline is no diff. An older
  provider shows a runbook step added in the app as drift, and its next apply removes it: upgrade first.

BUG FIXES:

* Creating a monitor no longer fails with "Provider produced inconsistent result after apply" on unset optional
  attributes.
* Deleting an object that was already removed outside Terraform no longer fails.
* Provider address and module path use the published namespace `mihari-inc` (1.x mixed in `mihari-io`).

## 1.0.2 (2026-04-02)

Last release of the 1.x line, built for the retired API.
