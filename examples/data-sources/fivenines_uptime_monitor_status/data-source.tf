resource "fivenines_uptime_monitor" "website" {
  name     = "Production Website"
  protocol = "https"
  url      = "https://example.com"
}

# Lightweight status read, cheap enough to refresh on every plan.
data "fivenines_uptime_monitor_status" "website" {
  id = fivenines_uptime_monitor.website.id
}

output "website_status" {
  # One of: unknown, up, down, paused, recovering, degraded.
  value = data.fivenines_uptime_monitor_status.website.status
}

output "website_latency_ms" {
  # The last SUCCESSFUL check's latency: a down monitor still reports the one
  # measured before the outage.
  value = data.fivenines_uptime_monitor_status.website.response_time_ms
}

output "website_ipv6_status" {
  # Empty families: the monitor runs a single check.
  value = one([
    for f in data.fivenines_uptime_monitor_status.website.families : f.status if f.family == "ipv6"
  ])
}

# The certificate expiry is on the monitor itself, not on the status read.
output "website_certificate_expiry" {
  value = fivenines_uptime_monitor.website.ssl_expires_at
}
