resource "fivenines_dashboard" "fleet" {
  name = "Fleet health"
}

resource "fivenines_dashboard_section" "compute" {
  dashboard_id = fivenines_dashboard.fleet.id
  name         = "Compute"
  position     = 0
}

# A time-series panel over instances. The metric decides which `targets` list
# the panel binds - read `target_kind` back to see which one that is.
resource "fivenines_dashboard_visualization" "cpu" {
  dashboard_id = fivenines_dashboard.fleet.id
  section      = fivenines_dashboard_section.compute.name
  title        = "CPU usage"
  description  = "Per core, 5 minute average"
  metric       = "cpu_usage"
  chart_type   = "line"

  layout = {
    x = 0
    y = 0
    w = 12
    h = 6
  }

  targets = {
    hosts = [fivenines_instance.web.id, fivenines_instance.db.id]
  }

  options = {
    incident_overlay = true
  }
}

# A single-value panel. A stat or gauge needs exactly one dimension, or the
# reducer collapses opposite dimensions into a meaningless number.
resource "fivenines_dashboard_visualization" "memory" {
  dashboard_id = fivenines_dashboard.fleet.id
  section      = fivenines_dashboard_section.compute.name
  title        = "Memory"
  metric       = "memory_usage"
  chart_type   = "gauge"

  layout = {
    x = 12
    y = 0
    w = 6
    h = 6
  }

  targets = {
    hosts = [fivenines_instance.web.id]
  }

  options = {
    reducer   = "avg"
    max       = 100
    sparkline = true
  }
}

# A multi-dimensional metric: network_bytes is recv + sent, and `dimensions`
# picks which of them to chart. Leaving it unset selects them all.
resource "fivenines_dashboard_visualization" "network" {
  dashboard_id = fivenines_dashboard.fleet.id
  section      = fivenines_dashboard_section.compute.name
  title        = "Network throughput"
  metric       = "network_bytes"
  chart_type   = "area"

  targets = {
    hosts = [fivenines_instance.web.id]
  }

  options = {
    dimensions = ["recv", "sent"]
    stacked    = true
    # No legend under the chart (unset is on).
    show_legend = false
  }
}

# Every instance that reports the metric, resolved each time the panel is read,
# so an instance enrolled later shows up without a change here. `organization`
# names no instance, so declare the empty list with it. series_limit keeps the
# 10 series with the highest average over the range (1 to 50; unset is the
# metric's own cap).
resource "fivenines_dashboard_visualization" "fleet_cpu" {
  dashboard_id = fivenines_dashboard.fleet.id
  title        = "CPU, every instance"
  metric       = "cpu_usage"
  chart_type   = "line"
  host_scope   = "organization"

  targets = {
    hosts = []
  }

  options = {
    series_limit = 10
  }
}

# A CVE count over chosen instances instead of the whole organization. If those
# instances are all deleted later, the panel answers nothing rather than
# widening to the organization, and selected_hosts_deleted reads true.
resource "fivenines_dashboard_visualization" "web_cves" {
  dashboard_id = fivenines_dashboard.fleet.id
  title        = "CVEs on the web tier"
  metric       = "cve_count"
  chart_type   = "stat"
  host_scope   = "selected"

  targets = {
    hosts = [fivenines_instance.web.id]
  }
}

# Proxmox clusters are a target kind of their own, by the cluster's id.
data "fivenines_proxmox_clusters" "all" {}

resource "fivenines_dashboard_visualization" "quorum" {
  dashboard_id = fivenines_dashboard.fleet.id
  title        = "Cluster quorum"
  metric       = "proxmox_cluster_quorate"
  chart_type   = "stat"

  targets = {
    # Sorted: the API returns target ids sorted, and the data source lists by name.
    proxmox_clusters = sort([for c in data.fivenines_proxmox_clusters.all.proxmox_clusters : c.id])
  }

  options = {
    reducer = "min"
  }
}

# Uptime monitors bind a different target kind. Attaching the wrong one is
# rejected at apply time with the model's own message.
resource "fivenines_dashboard_visualization" "api_latency" {
  dashboard_id = fivenines_dashboard.fleet.id
  title        = "API response time"
  metric       = "uptime_response_time_ms"
  chart_type   = "line"

  targets = {
    uptime_monitors = [fivenines_uptime_monitor.api.id]
  }
}

# An org-wide metric takes no entities at all, so it needs no targets block.
resource "fivenines_dashboard_visualization" "incidents" {
  dashboard_id = fivenines_dashboard.fleet.id
  title        = "Open incidents"
  metric       = "incident_count"
  chart_type   = "stat"

  options = {
    reducer = "last"
  }
}

# A panel in the ungrouped grid at the top: no `section` at all.
resource "fivenines_dashboard_visualization" "noisiest_hosts" {
  dashboard_id = fivenines_dashboard.fleet.id
  title        = "Busiest hosts"
  metric       = "load_average"
  chart_type   = "top_n"

  targets = {
    hosts = [fivenines_instance.web.id, fivenines_instance.db.id]
  }

  options = {
    reducer = "max"
    limit   = 5
  }
}
