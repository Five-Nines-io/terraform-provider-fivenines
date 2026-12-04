variable "slack_integration_id" {
  description = "The on-call Slack channel's integration (see the fivenines_integrations data source)."
  type        = number
}

variable "pagerduty_integration_id" {
  description = "The escalation: a PagerDuty service integration."
  type        = number
}

variable "email_integration_id" {
  description = "The team's email integration."
  type        = number
}

# A two-level alert: an instance goes down, the on-call Slack channel hears at
# once; 15 minutes later, if nobody acknowledged the incident, PagerDuty pages.
# On recovery, Slack is told every time, and the team's email only if nobody
# acknowledged the incident.
resource "fivenines_alert" "instance_down" {
  name             = "Instance down"
  interval_seconds = 60
  active           = true

  # The format a version's `alert` reads. Leave the ids out: the server gives
  # each step one (alert_read_json shows them).
  alert_json = jsonencode({
    kind    = "incident"
    trigger = { type = "host_status", data = {} }
    scope   = { data = { condition_type = "all_hosts" } }

    levels = [
      {
        start   = { kind = "with_alert" }
        routing = { kind = "always" }
        routes = [{
          alert = [{ type = "slack_notification", data = { integration_id = var.slack_integration_id } }]
        }]
      },
      {
        # A later level pages only while nobody has acknowledged the incident.
        start = { kind = "after", delay = { data = { duration_seconds = 900 } } }
        routes = [{
          alert = [{ type = "pagerduty_notification", data = { integration_id = var.pagerduty_integration_id } }]
        }]
      },
    ]

    recovery = {
      destinations = [
        { type = "slack_notification", data = { integration_id = var.slack_integration_id } },
        { type = "email_alert", data = { integration_id = var.email_integration_id }, only_if_unacknowledged = true },
      ]
    }
  })
}
