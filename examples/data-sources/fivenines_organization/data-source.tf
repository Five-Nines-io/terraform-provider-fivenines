data "fivenines_organization" "current" {}

output "plan" {
  value = data.fivenines_organization.current.plan
}

# Pre-flight for automated onboarding: an unaccepted invitation holds a seat, so
# check for room before inviting rather than parsing the resulting error.
#
# seats_total is null on an unmetered plan, so it is coalesced rather than
# interpolated directly — a null in a string template is an error on exactly the
# plans that have no cap.
output "seats" {
  value = format(
    "%d/%s used, %d free",
    data.fivenines_organization.current.seats_used,
    coalesce(tostring(data.fivenines_organization.current.seats_total), "unmetered"),
    data.fivenines_organization.current.seats_remaining,
  )
}

# The monitor limit is unified (a server, a cron task, an uptime monitor, a
# network device, an MQTT topic monitor and an Odoo database each count as one),
# and a null limit means none is enforced, never zero.
output "room_for_monitors" {
  value = (
    data.fivenines_organization.current.monitors_remaining == null
    ? "no monitor limit enforced"
    : "${data.fivenines_organization.current.monitors_remaining} more monitors (${data.fivenines_organization.current.monitors_by_type.servers} servers counted)"
  )
}

# Explain a plan-gated 403 before it happens.
output "has_pagerduty" {
  value = lookup(data.fivenines_organization.current.features, "pagerduty_alerts", false)
}

# Null unless the organization is locked; says why every write is refused.
output "restriction_reason" {
  value = data.fivenines_organization.current.restriction_reason
}
