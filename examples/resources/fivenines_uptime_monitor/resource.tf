data "fivenines_probe_regions" "all" {}

resource "fivenines_uptime_monitor" "website" {
  name                  = "Production Website"
  protocol              = "https"
  url                   = "https://example.com"
  http_method           = "GET"
  interval_seconds      = 60
  timeout_seconds       = 10
  confirmation_count    = 2
  follow_redirects      = true
  expected_status_codes = [200]
  probe_region_ids      = data.fivenines_probe_regions.all.regions[*].id
}

resource "fivenines_uptime_monitor" "api" {
  name               = "API Health Check"
  protocol           = "https"
  url                = "https://api.example.com/health"
  http_method        = "GET"
  interval_seconds   = 30
  timeout_seconds    = 5
  confirmation_count = 3
  keyword            = "healthy"
}

# custom_body and content_type are stored only for a POST. The API clears them
# for any other method, so pairing them with the default GET is refused at plan
# time rather than silently dropped on apply.
resource "fivenines_uptime_monitor" "graphql" {
  name         = "GraphQL Health Probe"
  protocol     = "https"
  url          = "https://api.example.com/graphql"
  http_method  = "POST"
  content_type = "application/json"
  custom_body  = jsonencode({ query = "{ __typename }" })

  # Up to 20 headers, 4KB per value, and no control characters in either.
  custom_headers = {
    Authorization = "Bearer ${var.api_probe_token}"
  }
}

resource "fivenines_instance" "db" {
  display_name = "db-1"
}

resource "fivenines_uptime_monitor" "database" {
  name     = "Database TCP Check"
  protocol = "tcp"
  hostname = "db.example.com"
  port     = 5432

  # Links the monitor to the instances it watches, for context: probes never
  # read it. Set it to [] to unlink them all. Left out, links made in the
  # dashboard are kept and read back.
  host_ids = [fivenines_instance.db.id]
}

# Pins the IP versions checked. Leave ip_families out to keep the server's
# choice (and whatever the dashboard switched). Once the monitor checks IPv4
# and IPv6 separately, ["ipv4", "ipv6"] is strict: it fails on a host with no
# AAAA record. ip_version is its deprecated alias; never set both.
resource "fivenines_uptime_monitor" "ipv4_only" {
  name        = "Legacy API (IPv4 only)"
  protocol    = "https"
  url         = "https://legacy.example.com/health"
  ip_families = ["ipv4"]
}

output "legacy_api_versions" {
  # One entry per IP version on a monitor that checks them separately, [] on
  # one that runs a single check.
  value = {
    for f in fivenines_uptime_monitor.ipv4_only.families : f.family => coalesce(f.status, f.disabled_reason)
  }
}

output "website_certificate_issuer" {
  value = try(fivenines_uptime_monitor.website.ssl_certificate.issuer, null)
}

resource "fivenines_uptime_monitor" "dns" {
  name            = "DNS A Record"
  protocol        = "dns"
  hostname        = "example.com"
  dns_record_type = "A"

  # Up to 50 records, 2048 characters each. Left out, the monitor adopts the
  # records its first successful check resolves; set to [] to clear them.
  dns_expected_records = ["93.184.216.34"]
}

# The protocol can be changed in place; set whatever the new protocol requires
# in the same plan (https needs url, tcp needs hostname + port, icmp needs
# hostname, dns needs hostname + dns_record_type).
resource "fivenines_uptime_monitor" "staging" {
  name     = "Staging Website"
  protocol = "https"
  url      = "https://staging.example.com"

  # Suspends checks without deleting the monitor or its history.
  paused = true
}
