# Terraform Provider for FiveNines

Manage your [FiveNines](https://fivenines.io) monitoring infrastructure as code.

## Resources

| Resource | Description |
|----------|-------------|
| `fivenines_instance` | Server/host instances, and every collector setting on them |
| `fivenines_task` | Cron & heartbeat monitors |
| `fivenines_uptime_monitor` | HTTP/HTTPS/TCP/ICMP/DNS uptime checks |
| `fivenines_alert` | Alerts in the alert page's format: who is paged, and when, as one JSON document |
| `fivenines_workflow` | Automation workflows with version management |
| `fivenines_network_device` | SNMP-monitored network devices |
| `fivenines_status_page` | Public status pages with items |
| `fivenines_status_page_maintenance_window` | Scheduled maintenance announcements on a status page |
| `fivenines_integration` | Notification channels (webhook, PagerDuty, Pushover, Mattermost) |
| `fivenines_service` | Services: named, many-to-many containers of instances, uptime monitors, tasks and network devices |
| `fivenines_mqtt_broker` | MQTT brokers watched by one of your agent hosts |
| `fivenines_mqtt_topic_monitor` | Per-topic freshness & payload checks on a broker |
| `fivenines_api_token` | API tokens for this provider, so key rotation is code |
| `fivenines_enrollment_token` | Bootstrap credentials so hosts self-enroll |
| `fivenines_dashboard` | Dashboards, empty or built from a gallery template |
| `fivenines_dashboard_section` | Collapsible sections (Grafana-style rows) on a dashboard |
| `fivenines_dashboard_visualization` | Panels: 10 chart types over instances, monitors, tasks, devices, Ceph and Proxmox clusters, and org-wide metrics |
| `fivenines_dashboard_share` | A dashboard's public share link; destroying it revokes the link |
| `fivenines_organization` | Organization settings (singleton — rename only) |
| `fivenines_organization_member` | Member roles, and offboarding on destroy |
| `fivenines_organization_invitation` | Invitations to join the organization |

## Data Sources

| Data Source | Description |
|-------------|-------------|
| `fivenines_probe_regions` | Available probe regions for uptime monitors |
| `fivenines_agent_releases` | Published agent releases with their notes, and what upgrading an instance from its `client_version` would deliver |
| `fivenines_integrations` | Notification integrations, filterable by type, enabled flag, name and update time |
| `fivenines_workflow_runs` | Workflow execution history (run headers), filterable by status and update time |
| `fivenines_workflow_run` | A single workflow run with its per-step detail |
| `fivenines_workflow_templates` | Prebuilt workflow templates, instantiable by slug |
| `fivenines_workflow_node_types` | Node types available to workflow execution graphs, with each one's data JSON Schema and availability |
| `fivenines_incidents` | Incidents, filterable by status, subject, active window and update time |
| `fivenines_uptime_monitors` | Uptime monitors, filterable by status, protocol, name, update time and linked instance |
| `fivenines_tasks` | Cron & heartbeat tasks, filterable by status, schedule type, name and update time, with a `limit` |
| `fivenines_uptime_monitor_status` | Lightweight current status of a single uptime monitor |
| `fivenines_instance_capability_status` | What one agent can actually collect, as opposed to what is switched on |
| `fivenines_dashboard_templates` | The dashboard gallery, with an availability verdict per template |
| `fivenines_services` | Services and their members, filterable by name and update time |
| `fivenines_service` | One service, by ID or by name |
| `fivenines_status_page_subscribers` | A status page's email subscribers (PII: needs the `status_pages: update` permission) |
| `fivenines_organization` | Organization identity, effective plan, seat, monitor and status page accounting, plan features, and why the organization is locked |
| `fivenines_organization_members` | Member roster with per-person two-factor state |
| `fivenines_organization_security` | Two-factor policy and enrollment counters (read-only by design) |
| `fivenines_organization_saml` | SAML SSO posture and IdP certificate expiry (read-only by design) |
| `fivenines_vulnerabilities` | CVE findings org-wide, or scoped to one instance or container image |
| `fivenines_organization_docker_images` | Org-wide container image inventory, scan posture and blast radius |
| `fivenines_organization_qemu_vms` | Every QEMU/KVM VM in the organization, across every instance with the QEMU collector on, vanished ones included |
| `fivenines_uptime` | Availability over a window — the SLA number |
| `fivenines_ssl_status` | Days until each monitored TLS certificate expires |
| `fivenines_metric_query` | Any metric in the catalogue, for instances, monitors and network devices |
| `fivenines_incident_stats` | Organization-wide incident count, MTTR and MTTA |
| `fivenines_cve_stats` | Organization-wide vulnerability counts |

The five metrics data sources are re-read on every `terraform plan`, so their
values change between runs by design. Keep windows relative
(`timeadd(timestamp(), "-720h")`) and treat the results as ephemeral: they are
meant for `output`, `locals` and `precondition` / `check` gates, not for
resource arguments, which would take a permanent diff.

### Per-instance collector inventories

The state rows behind each host's dashboard tabs — what a metrics query can
count but never name. Every one of these takes an `instance_id` and returns a
`collector` block alongside the rows, because an empty list on its own cannot
distinguish "this host genuinely runs none" from "the collector is switched
off" (which deletes the rows) from "this agent is too old to report them".

| Data Source | Description |
|-------------|-------------|
| `fivenines_systemd_units` | Failed units, systemd's verdict, and the journal tail |
| `fivenines_docker_containers` | Container state, exit codes, restart loops |
| `fivenines_docker_images` | Deployed images and their scan verdict (this instance's slice) |
| `fivenines_listening_ports` | What is listening, loopback sockets included |
| `fivenines_smart_devices` | smartctl PASSED / FAILED verdicts per drive |
| `fivenines_zfs_pools` | Pool health, resilver progress, scrub results |
| `fivenines_raid_arrays` | mdadm arrays, failed members, rebuild progress |
| `fivenines_temperature_sensors` | Sensor inventory and declared thresholds |
| `fivenines_nvidia_gpus` | Cards, utilization, and compute processes |
| `fivenines_fail2ban_jails` | Jails, ban counts, and banned addresses |
| `fivenines_php_fpm_pools` | Pool process state and worker exhaustion |
| `fivenines_rabbitmq_queues` | Queue depth, consumers, starvation |
| `fivenines_rabbitmq_nodes` | Broker node resource alarms |
| `fivenines_haproxy_backends` | Per-backend status and member tallies |
| `fivenines_haproxy_servers` | Per-member status and health-check verdicts |
| `fivenines_wireguard_peers` | Per-peer tunnel state and handshake age |
| `fivenines_openvpn_instances` | OpenVPN 2.x daemons, keyed by management socket, and whether the agent can read them |
| `fivenines_openvpn_clients` | OpenVPN clients, connected and dropped (rows persist after a disconnect) |
| `fivenines_qemu_vms` | libvirt domains, including vanished tombstones |
| `fivenines_proxmox_guests` | Cluster guests and their current node |
| `fivenines_proxmox_nodes` | Cluster nodes the cluster can no longer see |
| `fivenines_proxmox_storages` | Cluster storages, per node |

```hcl
data "fivenines_systemd_units" "failed" {
  instance_id  = fivenines_instance.web.id
  active_state = "failed"
}

# "No failed units" is only an all-clear if we were actually looking.
output "units_are_healthy" {
  value = (
    data.fivenines_systemd_units.failed.collector.enabled &&
    data.fivenines_systemd_units.failed.collector.supported &&
    length(data.fivenines_systemd_units.failed.systemd_units) == 0
  )
}
```

Null is never zero on these rows: a null `scrub_errors` means nobody has ever
checked, a null `vulnerability_count` means never scanned, a null
`oom_kill_count` means cgroup v1 cannot see it. Rows the dashboard hides —
QEMU tombstones, stale Proxmox rows, loopback sockets — are returned and
flagged rather than filtered out.

### Ceph, Proxmox and MongoDB cluster inventory

Clusters are organization-owned, not host-owned: one cluster has one set of
nodes, guests and storages however many hosts report it, because only the
elected authoritative reporter writes them. The per-instance data sources above
reach a cluster *through a host you already know*; these enumerate the fleet.

| Data Source | Description |
|-------------|-------------|
| `fivenines_ceph_clusters` | Ceph clusters with health derived from their reporter set |
| `fivenines_ceph_cluster` | One cluster by fsid, plus the per-host reporter breakdown |
| `fivenines_proxmox_clusters` | Proxmox VE clusters with the quorum verdict and rollups |
| `fivenines_proxmox_cluster` | One cluster by id, plus the per-host reporter breakdown |
| `fivenines_proxmox_cluster_nodes` | One cluster's nodes, and which the cluster cannot see |
| `fivenines_proxmox_cluster_guests` | One cluster's VMs and containers |
| `fivenines_proxmox_cluster_storages` | One cluster's storages, keyed per node |
| `fivenines_organization_proxmox_guests` | Every guest in the fleet, across every cluster |
| `fivenines_mongodb_deployments` | MongoDB replica sets and standalone mongods, with the derived status |
| `fivenines_mongodb_deployment` | One deployment by id, with its members and the per-instance reporters |

**The verdict always travels with its provenance, and you need all of it.**
Both `health` and `quorate` are recomputed at read from the *fresh* reporters —
never a stored winner, because a complete-but-old "healthy" scrape would
otherwise beat a fresh "it is down" one forever. So neither field alone can say
whether anyone is watching:

```hcl
data "fivenines_proxmox_clusters" "all" {}

# quorate is THREE-VALUED and the null is load-bearing: it means UNKNOWN, never
# "lost". A consumer that treats null as false pages on a monitoring outage.
output "lost_quorum" {
  value = [
    for c in data.fivenines_proxmox_clusters.all.proxmox_clusters :
    c.name if c.quorate == false
  ]
}
```

A Ceph cluster's `health` is `null` until it is promoted past the anti-phantom
gate — a single-reporter cluster is usually a stale `ceph.conf` on a cloned
image, so the product refuses to vouch for it and so does the provider. Neither
list offers a server-side `health` or `quorate` filter: the verdict is a fold
over the reporter set, and a second implementation of it in SQL is how such a
filter starts disagreeing with the field each row publishes.

## Quick Start

### 1. Get an API key

Go to **Settings > API** in your FiveNines dashboard and create an API key.

### 2. Configure the provider

```hcl
terraform {
  required_providers {
    fivenines = {
      source  = "Five-Nines-io/fivenines"
      version = "~> 0.6"
    }
  }
}

provider "fivenines" {
  api_key = var.fivenines_api_key  # or set FIVENINES_API_KEY env var
}
```

### 3. Define your monitoring

```hcl
# Monitor an API endpoint
resource "fivenines_uptime_monitor" "api" {
  name     = "Production API"
  url      = "https://api.example.com/health"
  protocol = "https"
  interval_seconds = 60
  probe_region_ids = [1, 2]
}

# Track a cron job
resource "fivenines_task" "backup" {
  name          = "Nightly DB Backup"
  schedule_type = "cron"
  schedule      = "0 2 * * *"
  grace_period_minutes = 5
}

# Notify a webhook — workflow notification nodes reference it by integration_id
resource "fivenines_integration" "ops_webhook" {
  type = "webhook"
  name = "Ops hook"
  url  = "https://example.com/hooks/fivenines"
}

# Create a workflow with execution graph
resource "fivenines_workflow" "alert" {
  name             = "API Down Alert"
  description      = "Notify team when API is unreachable"
  interval_seconds = 60
  active           = true

  execution_graph_json = file("workflow.json")
}

# Monitor a network switch via SNMP
resource "fivenines_network_device" "switch" {
  name           = "Core Switch"
  ip_address     = "192.168.1.1"
  snmp_version   = "v2c"
  snmp_community = var.snmp_community
}

# Group what serves one product into a service
resource "fivenines_service" "api" {
  name               = "Public API"
  uptime_monitor_ids = [fivenines_uptime_monitor.api.id]
}

# Watch an MQTT broker from an agent host inside the network
resource "fivenines_mqtt_broker" "factory" {
  name            = "Factory-floor Mosquitto"
  host            = "mqtt.internal"
  port            = 8883
  tls             = true
  username        = var.mqtt_username
  password        = var.mqtt_password
  watcher_host_id = fivenines_instance.edge_gateway.id
}

# Alert when a sensor topic goes quiet
resource "fivenines_mqtt_topic_monitor" "temperature" {
  mqtt_broker_id      = fivenines_mqtt_broker.factory.id
  topic_filter        = "sensors/+/temperature"
  stale_after_seconds = 300
}

# Create a public status page
resource "fivenines_status_page" "public" {
  name     = "Service Status"
  public   = true
  sections = ["Core services"]

  # items is a list attribute, not a block: assign it with `=`, and the list
  # order is the display order.
  items = [
    {
      item_type     = "UptimeMonitor"
      item_id       = fivenines_uptime_monitor.api.id
      display_label = "Public API"
      section       = "Core services"
    },
  ]
}

# Announce planned maintenance on that status page
resource "fivenines_status_page_maintenance_window" "db_upgrade" {
  status_page_id = fivenines_status_page.public.id
  title          = "Database upgrade"
  body           = "The API stays available in read-only mode."
  starts_at      = "2026-09-20T22:00:00Z"
  ends_at        = "2026-09-21T02:00:00Z"

  affected_items = [
    {
      item_type = "UptimeMonitor"
      item_id   = fivenines_uptime_monitor.api.id
    },
  ]
}

# Mint a bootstrap credential so hosts enroll themselves
resource "fivenines_enrollment_token" "web_fleet" {
  name = "web fleet"
}

# Build a dashboard. Sections and panels are their own resources: the API keeps
# them on separate endpoints so that renaming a dashboard can never silently
# delete a section it did not mention.
resource "fivenines_dashboard" "fleet" {
  name        = "Fleet health"
  description = "Everything on one screen"
}

resource "fivenines_dashboard_section" "compute" {
  dashboard_id = fivenines_dashboard.fleet.id
  name         = "Compute"
  position     = 0
}

resource "fivenines_dashboard_visualization" "cpu" {
  dashboard_id = fivenines_dashboard.fleet.id
  section      = fivenines_dashboard_section.compute.name
  title        = "CPU usage"
  metric       = "cpu_usage"
  chart_type   = "line"

  targets = {
    hosts = [fivenines_instance.web.id]
  }

  options = {
    incident_overlay = true
  }
}
```

See [`examples/golden-dashboard`](examples/golden-dashboard) for the same layout
packaged as a module and instantiated once per environment.

### 4. Manage the team

Onboarding is two resources. The invitation sends the email and holds a seat; the
member resource takes over once the person accepts, because the API has no endpoint
that creates a member.

```hcl
resource "fivenines_organization_invitation" "new_hire" {
  email = "newhire@acme.com"
  role  = "member"
}

# Adopts an existing membership and manages its role.
resource "fivenines_organization_member" "lead" {
  email = "lead@acme.com"
  role  = "admin"
}
```

**Destroying a `fivenines_organization_member` offboards the person.** The API
removes the membership and deletes the user account in one transaction, which also
destroys every API token that user owned — so the key this provider authenticates
with must not belong to the person being removed. Terraform pre-validates removals
and role changes with an `X-Dry-Run` request during `terraform plan`, so the API's
refusals (removing yourself, removing the owner, a read-only key) surface before an
apply starts. If you plan with a different key than you apply with, set
`skip_plan_validation = true` on the provider — or export
`FIVENINES_SKIP_PLAN_VALIDATION=true` — to turn that pre-flight off.

The two-factor policy and the SAML configuration are **read-only over the API by
design**: the server refuses those writes with a `403` on every plan and scope, so a
stolen token cannot disarm the control that makes a stolen password survivable, or
repoint the organization's identity provider. They are exposed as the
`fivenines_organization_security` and `fivenines_organization_saml` data sources —
`idp_certificate_expires_at` is worth an alert, since nothing else surfaces it and
every member is locked out at once when it passes. Change both in the dashboard.

### 5. Apply

```bash
terraform init    # download the provider
terraform plan    # preview changes
terraform apply   # create resources
```

## Authentication

The API key can be provided in three ways (in order of precedence):

1. Provider configuration: `api_key = "fn_..."`
2. Environment variable: `export FIVENINES_API_KEY="fn_..."`
3. Terraform variable: `var.fivenines_api_key`

**The token must be write-scoped.** Tokens carry `read` and/or `write` scopes,
and every create, update and delete this provider performs requires `write`. A
read-scoped token lets `terraform plan` and every data source succeed, then
fails the first `apply` with a 403.

`401` and `403` are not interchangeable:

- **401 — the credential is dead.** Membership is resolved from the *token's*
  organization, never the holder's latest one, and the API fails the token
  closed: once the user who minted it is no longer a member of that
  organization, every request answers 401. No permission change repairs it —
  mint a new token.
- **403 — the credential is valid, the action is refused.** A read-scoped token
  on a write, an authorization refusal, or a demo-restricted organization.
- **402 — the organization is suspended or unpaid.** Writes only; reads keep
  working, so `plan` and `refresh` still succeed.

### Rate limits

Limits are per organization, per minute, and plan-tiered (starter 300 →
enterprise 2400). The provider retries a `429` automatically, honouring
`Retry-After`. **The budget is shared with the FiveNines MCP server** — one
counter serves both — so a busy MCP client competes with a Terraform run on the
same organization. Lower `-parallelism` if you hit sustained 429s.

A `429` that names a per-action budget instead (an invitation's send budget, an
uptime monitor's manual checks) is not retried: its `Retry-After` can be most of
a day, so the apply fails at once with the API's refusal rather than waiting it
out.

A second, tighter ceiling sits underneath it: `/api/v1/*` is **also throttled per
IP, at 20 requests/minute**, on every plan. From a single CI runner that is the
binding limit, not the plan tier. It bites hardest on unfiltered list data
sources, which walk one request per 100 rows — 5,000 tasks is 50 requests, so one
refresh crosses the per-IP ceiling twice and the provider sleeps out each
`Retry-After`. Filter server-side rather than in HCL, and cap the read where the
data source offers a `limit` (today, `fivenines_tasks`).

### Reporting a failure

Every diagnostic carries the API's request ID, which correlates your failed
apply with the server-side logs:

```
API error 422: [Display name can't be blank] (request_id: 9f1c4e2a-...)
```

Quote that `request_id` in support tickets.
### Rotating the key

API keys are themselves a resource, so rotation can be a scheduled apply instead
of a browser errand:

```hcl
resource "fivenines_api_token" "deploy" {
  name       = "deploy-${time_rotating.key.id}"
  scopes     = ["write"]
  expires_at = timeadd(time_rotating.key.rotation_rfc3339, "168h")

  lifecycle {
    create_before_destroy = true
  }
}
```

Three things to know before you use it:

- **The value is returned once.** `token` is readable in state and outputs, but
  the server keeps only a digest — nothing can hand it back later. An imported
  token has no value at all.
- **`create_before_destroy` is the rotation order.** Create the replacement,
  deploy it, then revoke the old one. Without it Terraform revokes first and
  everything holding the old key fails in the gap.
- **Managing tokens needs a `write`-scoped key**, and no token can grant a scope
  it does not hold itself. Destroying the token the provider is authenticated
  with is refused unless you set `allow_self_revoke = true`.

## Secrets in state

Terraform stores every attribute it manages in the state file, including the
sensitive ones. `Sensitive: true` only redacts a value in CLI output; it does
not keep it out of state. Treat the state file as a secret and use a backend
that encrypts it and restricts who can read it.

What ends up there:

| Attribute | Why it is in state |
|-----------|--------------------|
| `fivenines_task.ping_key` / `ping_url` / `fail_url` | Server-generated; the API returns the key on every read, and both URLs embed it. This is what you feed to the job that pings the task, so it has to be readable as an output. `fail_url` can do more than the key could before it: a POST to it marks the task failed, which can open an incident and show an outage on a status page. |
| `fivenines_task.last_failure_reason`, `data.fivenines_tasks.<name>.tasks[*].last_failure_reason` | Sensitive, not a key: the body a job posted to `fail_url`, often a log tail that can carry hostnames, paths or credentials. Filter what the job sends. |
| `data.fivenines_tasks.<name>.tasks[*].ping_key` / `ping_url` / `fail_url` | The same secrets, for every task the filters matched, including tasks this configuration does not manage. Narrow the filters if you only need one. |
| `fivenines_network_device.snmp_community`, `snmp_auth_password`, `snmp_priv_password` | Write-only — never returned by the API, so state holds the value you configured. |
| `fivenines_instance.redis_password`, `postgresql_password`, `mysql_password`, `mongodb_password`, `rabbitmq_password`, `haproxy_password`, `proxmox_token_secret`, `tsdb_auth_header_value`, `tsdb_basic_auth_password`, `vllm_auth_header_value`, `sglang_auth_header_value` | Write-only: the API never returns a collector credential, so state holds the value you configured. The paired `_set` booleans report whether the server holds one. |
| `fivenines_integration.url`, `secret`, `routing_key`, `user_key`, `app_token` | Write-only — the API never serializes an integration's metadata, so state holds the value you configured. |
| `fivenines_integration.webhook_signing_secret`, `webhook_verification_token` | Returned once, by the create call, and never readable again. State is the **only** copy: lose it and the signing key has to be rotated by replacing the channel. |
| `fivenines_dashboard_share.share_url`, `fivenines_dashboard.share_url` | Returned on every read to a token that may share the dashboard (null to any other). The slug in it is the credential: anyone holding the URL reads the dashboard without signing in. Destroying the `fivenines_dashboard_share` resource revokes it, and `terraform apply -replace` rotates it, destroy-then-create only: under `create_before_destroy`, set on the share or inherited from a resource that depends on it and sets it, the replacement adopts the old link and the destroy then revokes it, so the apply ends with no live link and the next plan shares the dashboard again. |
| `fivenines_api_token.token` | Returned once, by the create call. The server keeps only a SHA-256 digest, so state is the **only** copy — and unlike the rows above, it is a key to the API itself. Anyone who can read the state file can act as that token, up to its scopes. An imported token has no value here at all. |

## Upgrading

### Upgrading: removing `dns_expected_records` keeps the records

`fivenines_uptime_monitor.dns_expected_records` is now computed as well as
optional. Left out of the configuration, it is not sent, and it reads back the
records the monitor holds without planning a change: on a new dns monitor, the
baseline the probe auto-seeds from its first successful check. Before, a dns
monitor without the attribute planned to remove that baseline on the refresh
after the check (`[...] -> null`), and applying the plan cleared it for good.

The trade: removing the attribute from a configuration no longer clears the
records. It keeps the server's value. To clear them, write
`dns_expected_records = []`. A list still pins the records, as before.

- On a monitor whose first successful check has not run yet, that check still
  seeds the records once, even over `[]` (the server stores `[]` as no records,
  the same as never set). The next plan clears them again, and from then on
  they stay cleared: the seed is written only before a monitor's first
  successful check, and only once.
- The seed is not written again when the monitor's `hostname` or
  `dns_record_type` changes: a monitor without the attribute keeps the old
  answer as its expectation. Set the new records, or `[]`, in the same change.
- A monitor moved out of dns keeps its records (only dns checks read them), and
  they apply again if it moves back. To drop them, set
  `dns_expected_records = []`: an empty list is accepted on every protocol (a
  non-empty one only on dns), in the apply that changes the protocol or later.

### Upgrading: host groups are removed (v0.29.0)

The API's host group is a **service**: the same container, under a name that
also holds uptime monitors, tasks and network devices, and a host can be in
several. The API is retiring its host group endpoints, so v0.29.0 removes
`fivenines_host_group` and `fivenines_host_groups`. Use `fivenines_service` and
`fivenines_services`. Upgrading with a host group still in the configuration or
the state fails the plan ("does not support resource type
\"fivenines_host_group\"", or "no schema available for
fivenines_host_group.<name>"): nothing is destroyed. Move each host group with
one of the two ways below. Do not stay on v0.27.x or v0.28.x instead: once the
API's host group endpoints are gone, a refresh with either reads every host
group as deleted outside Terraform and drops it from the state, which leaves the
`moved` block nothing to move. If that happened, replace each
`fivenines_host_group` block with a `fivenines_service` block and import the
service by its UUID, as the older-Terraform paragraph below shows (the host
group is already out of the state, so skip its `terraform state rm`).

On Terraform 1.8 and later, a `moved` block adopts the existing service with no
destroy and no create, straight from a v0.27.x or v0.28.x state:

```hcl
moved {
  from = fivenines_host_group.production
  to   = fivenines_service.production
}

resource "fivenines_service" "production" {
  name = "Production" # drop `position`: services are listed by name
}
```

A host group had no description: if the service has one now, add
`description`, or the plan clears it. The provider finds the service through
the `host_group_id` the API publishes on each service.

On older Terraform, forget the host group without deleting it, then import the
service: run `terraform state rm fivenines_host_group.production`, and import
`fivenines_service.production` by its UUID (an `import` block, or
`terraform import`). A `removed` block does not work after the upgrade:
Terraform cannot read a state entry whose type the provider no longer has. The
[`fivenines_service` page](docs/resources/service.md#migrating-from-fivenines_host_group)
has the full configuration.

`data "fivenines_host_groups"` becomes `data "fivenines_services"`: the same
`query`, `updated_since`, `order` and `direction` (but no `order =
"position"`), and the rows are in `services`, each with its members.

`fivenines_instance.host_group_id` now reads null: the API no longer returns
it. Read `service_ids`, the services the host belongs to. The attribute is
deprecated and goes in the next major version, so drop any reference to it
before then.

Membership is written from either side: `host_ids` (and `uptime_monitor_ids`,
`task_ids`, `network_device_ids`) on the service, or `service_ids` on the
instance. Both write a whole set, so do not mix them: a service that sets
`host_ids` must not be named in any instance's `service_ids`, and an instance
that sets `service_ids` must not be listed in any `host_ids`. A list left unset
is not managed, and removing one from the configuration leaves the membership
as it is.

### Upgrading: status page custom domains

`custom_domain_enabled` no longer defaults to `false`, so an apply no longer
turns a custom domain off. Left unset, it keeps the stored value, and turns on
when a domain is first configured. One case does not fix itself: a status page
created by v0.27.1 or earlier, whose stored `custom_domain_enabled` stayed off,
keeps it off and its domain is not served. Set `custom_domain_enabled = true` on
that page to serve the domain.

### Upgrading: unset attributes are now null, not `""`

Attributes the FiveNines agent populates used to read back as `""` before the
agent had ever reported. They are `null` now, which is what the API actually
says. That is the point — `""` made every plan drift — but it changes what a
config that interpolates them sees:

| Resource | Attributes |
|---|---|
| `fivenines_instance` | `hostname`, `operating_system_name`, `kernel_version`, `cpu_architecture`, `cpu_model`, `cpu_count`, `memory_size`, `ipv4`, `ipv6`, `source`, `client_version` |
| `fivenines_network_device` | `status`, `vendor`, `model`, `sys_name` |
| `fivenines_task` | `schedule` on an interval task, `host_id` when unset |

An expression like `"${fivenines_instance.web.hostname}.internal"` used to
produce `".internal"` for a host that had never synced; it now fails the plan
with "Invalid template interpolation value". That is the honest answer, but if
you want the old behaviour, wrap it:

```hcl
coalesce(fivenines_instance.web.hostname, "")
```

Hosts that have synced are unaffected — the API returns real values and nothing
about them changes.

### Upgrading: `ping_url` is now sensitive

`fivenines_task.ping_url` embeds `ping_key` verbatim, so it is marked
`Sensitive` from this release on. Terraform refuses to expose a sensitive value
through a root-module output unless the output says so, so if you export it,
add one line:

```hcl
output "backup_ping_url" {
  value     = fivenines_task.backup.ping_url
  sensitive = true   # required from this release on
}
```

Nothing else changes: the value is identical and still readable by anything that
consumes the output.

`ping_key` is deliberately kept in state rather than made write-only or
ephemeral. It is a Computed value, and Terraform's write-only arguments apply to
values the practitioner supplies, not to ones the server generates. An ephemeral
resource could surface it without persisting it — that needs
terraform-plugin-framework v1.13+ and Terraform 1.10+, and this provider pins
v1.12 — but an ephemeral value cannot be referenced from an output, which is how
you actually get `ping_url` to the job that pings the task. The exposure is
bounded to that one task: the key authenticates its pings and grants no read
access and no ability to change configuration. Since `fail_url` it covers both
verbs, so a leaked key can also mark the task failed, which can open an incident
and show an outage on a status page that lists it. If a key leaks, replace the
task to issue a new one.

### Upgrading: `fivenines_integration.url` is now sensitive

A webhook's or a Mattermost channel's `url` is a credential: whoever holds it
can post to the endpoint. So `url` is `Sensitive` for every integration type,
and an output that exports it needs one more line:

```hcl
output "ops_webhook_url" {
  value     = fivenines_integration.ops_webhook.url
  sensitive = true   # required from this release on
}
```

The value and the plan are otherwise unchanged. One related refusal moves from
the apply to the plan: a `name` that is blank or starts or ends with whitespace.
The API strips it, so the apply used to fail with "Provider produced
inconsistent result after apply" (or, for a blank name on `pagerduty` or
`pushover`, with the API's `422`).

### Upgrading: workflow node type `name` and `description` are deprecated

The API no longer returns a node type's name or description, so `name` and
`description` on each entry of `fivenines_workflow_node_types.node_types` now
read as an empty string. Identify a node type by `type`, read the fields its
`data` takes from `schema_json` (a JSON Schema string: use `jsondecode()`), and
whether this organization may use it from `available`. The
[data source page](docs/data-sources/workflow_node_types.md) has the details.
Both attributes are removed in the next major version, so drop any reference to
them before then.

### Upgrading: uptime monitor rules are checked at plan time

`fivenines_uptime_monitor` used to accept configurations the API then rejected
with a 422 or silently rewrote. From this release the provider mirrors the
server's own validations, so those configurations fail during `terraform plan`
with a message naming the attribute, instead of failing partway through an
apply. A valid monitor is unaffected; what changes is when an invalid one is
caught.

| Configuration | Why it is refused |
|---|---|
| `protocol = "dns"` without `hostname` | The hostname is the name being resolved, and the API requires it on every dns write. |
| `custom_body` or `content_type` beside a `GET` or `HEAD` | The API stores both only for a POST and clears them otherwise, so the value never survived the apply. Omitting `http_method` counts, because it defaults to `GET`. Set `http_method = "POST"`. |
| A blank or whitespace-padded entry in `dns_expected_records` | Stored verbatim and compared without trimming, so the entry can never match what DNS resolves. Wrap it in `trim()`; a trailing newline in a `split()` is the usual cause. |
| `timeout_seconds` outside 1-15, `recovery_count` outside 1-10, `interval_seconds` or `confirmation_count` below 1 | The API's own bounds, checked before the round trip. |
| More than 20 `custom_headers`, a header value over 4KB, or a header name outside `[A-Za-z0-9_-]` | The API's caps and its header-name rule. |

Two behaviour changes come with it.

**`dns_expected_records` and `custom_headers` now really clear.** Removing
either attribute used to send a JSON null that Rails strong params dropped, so
the stored value survived and the apply failed with "Provider produced
inconsistent result after apply". The provider sends an empty collection now,
which the API accepts, so the apply succeeds. For `dns_expected_records` that
also cleared the baseline the probe auto-seeds after a monitor's first
successful check, and the seed is written once and never again. That is no
longer so for `dns_expected_records`: see "Upgrading: removing
`dns_expected_records` keeps the records" above.

**A rejected `custom_headers` value is no longer printed.** That map is where an
`Authorization` header for the monitored endpoint goes, and Terraform redacts a
sensitive value in the plan diff but not inside a provider diagnostic. Its
validator reports the offending character and where it is, never the value, so a
bearer token with a trailing newline no longer echoes itself into `terraform
plan` output and CI logs.

### Upgrading: `fivenines_uptime_monitor.ip_version` is deprecated

`ip_version` is the API's deprecated alias of `ip_families`, the list of IP
versions a monitor checks. The provider no longer sends `ip_version = "auto"`
on every apply: that default turned back on, at each apply, an IP version
switched off in the dashboard. Left out, the attribute now reads back the
server's setting without planning a change.

Migrate each monitor that sets it, in one apply:

- To pin the versions, replace the line with `ip_families`: `"auto"` becomes
  `["ipv4", "ipv6"]`, `"ipv4"` becomes `["ipv4"]`. On a monitor that checks
  IPv4 and IPv6 separately the list is strict: `["ipv4", "ipv6"]` turns back on
  a version whose rollout trial failed, which `"auto"` leaves off. It is refused
  (`422`, at every apply) when it names a version the target cannot have: IPv6 on
  a host with no AAAA record, or the other version of an IP-address target, both
  of which `"auto"` leaves off. On such a monitor list only the versions it checks
  (its `families` attribute shows which are on), or delete the line.
- To keep the server's setting (and whatever the dashboard switches), delete the
  line. Nothing is sent, so the monitor keeps its versions.

Never set both: they conflict, and the plan says so. Configuration generated at
import (`terraform plan -generate-config-out`) writes both, so delete
`ip_version` from it.

### Upgrading: uptime monitor thresholds take the server's defaults

`confirmation_count` and `recovery_count` no longer default to 1 in the
provider. A new monitor that leaves them out gets the server's defaults: every
probe region it checks from must fail before it reads down
(`confirmation_count` is the region count), and 3 passing rounds bring it back
up. To keep the old behaviour on new monitors, set `confirmation_count = 1` and
`recovery_count = 1`.

Existing monitors keep theirs: an attribute the configuration leaves out keeps
the stored value, so a monitor created with the old defaults plans no change and
stays at 1 and 1 until you set another value.

Because an omitted `confirmation_count` keeps the stored value, narrowing
`probe_region_ids` below it would leave the monitor needing more failing
regions than it checks from. The plan now refuses that, naming both attributes
and the fix (lower `confirmation_count`, or keep more regions), where the apply
used to fail with the API's `422`. A `confirmation_count` set above the regions a
non-empty `probe_region_ids` lists is refused at plan time the same way, on a
new monitor too, where the API lowered it and the apply failed with an
inconsistent result. A region list known only at apply (another resource's
output) is checked when the apply plans the monitor again, and the update is
refused there, before its request. A plan that replaces
the monitor (`-replace`, `replace_triggered_by`) is checked against the stored
count too, so set `confirmation_count` in a replacement that also narrows a
region list known at plan time.

### Upgrading: workflows are marked "Managed by Terraform"

`fivenines_workflow` has a computed `managed_by` attribute, always
`"terraform"`, which the provider sends on create and on every update. The
dashboard then shows the workflow as "Managed by Terraform" and asks before an
edit there, since the next apply overwrites it.

The first plan after upgrading proposes one in-place update per existing or
imported `fivenines_workflow`, changing nothing but `managed_by`, to mark it.
That apply needs a token allowed to update the workflow: a read-only token gets
a `403`. A `fivenines_alert` imported from the dashboard plans the same one-time
update.

### Upgrading: a null value in `fivenines_metric_query` `filters` or `exclude` is refused

A null element in a data source's list argument, and a null value in
`fivenines_metric_query` `filters` or `exclude`, are now refused at plan time,
naming the argument. A null inside a list used to fail the read with an error
asking to report a provider bug, so no working configuration had one. A null
`filters` / `exclude` value did work: the API read `device = null` as
`device = []`. Write `device = []` to keep that query, or remove the key to drop
the filter.

## Importing existing resources

Import resources created outside of Terraform:

```bash
terraform import fivenines_instance.web <instance-uuid>
terraform import fivenines_task.backup <task-uuid>
terraform import fivenines_uptime_monitor.api <monitor-uuid>
terraform import fivenines_alert.down <workflow-id>
terraform import fivenines_workflow.alert <workflow-id>
terraform import fivenines_network_device.switch <device-uuid>
terraform import fivenines_status_page.public <status-page-id>
terraform import fivenines_status_page_maintenance_window.db_upgrade <status-page-id>:<window-id>
terraform import fivenines_service.api <service-uuid>
terraform import fivenines_mqtt_broker.factory <broker-uuid>

# Topic monitors live under their broker, so both UUIDs are part of the ID
terraform import fivenines_mqtt_topic_monitor.temperature <broker-uuid>:<monitor-uuid>

# API tokens are the one numeric id here, and import brings the metadata only:
# `token` stays null, because the value was readable exactly once
terraform import fivenines_api_token.ci <api-token-id>

# Enrollment tokens are numeric too, and import is metadata-only for the same
# reason: `token` and `install_command` stay null, because the value was
# readable exactly once
terraform import fivenines_enrollment_token.fleet <enrollment-token-id>
terraform import fivenines_dashboard.fleet <dashboard-id>

# Sections and panels are addressed through their dashboard, so their import
# ids carry it.
terraform import fivenines_dashboard_section.compute <dashboard-id>:<section-id>
terraform import fivenines_dashboard_visualization.cpu <dashboard-id>:<panel-id>

# A share link is imported by its dashboard's id; an unshared dashboard has
# nothing to import
terraform import fivenines_dashboard_share.status_wall <dashboard-id>
terraform import fivenines_organization.this organization          # the ID is ignored
terraform import fivenines_organization_member.lead <membership-id-or-email>
terraform import fivenines_organization_invitation.new_hire <invitation-id>
```

A `fivenines_uptime_monitor` that was a dns monitor and now uses another
protocol may still hold its `dns_expected_records` (only dns checks read them).
Configuration generated at import (`terraform plan -generate-config-out`)
writes them, and the plan refuses a non-empty list on any protocol but dns:
delete the generated `dns_expected_records` line to keep the records, or write
`dns_expected_records = []` to clear them.

`fivenines_integration` has no import: the API never returns an integration's
URL, routing key or tokens, so an imported channel would plan an immediate
destroy-and-recreate. Reference channels created elsewhere — including Slack,
Discord, Teams, Telegram and email, which cannot be created over the API at all —
with the `fivenines_integrations` data source.

An MQTT broker imports fine, but its `username` and `password` do not come with it:
the API never returns either, so they stay stored server-side and out of Terraform's
view. `username_set` and `password_set` report that a credential exists. Like the
SNMP secrets on `fivenines_network_device`, they are write-only and preserve on
omission — setting one rotates it, dropping it from the configuration leaves the
stored value alone, except on a change to `host`, `port` or `tls`, where the API
requires each stored one again. Neither Terraform nor the dashboard can clear a
stored MQTT credential: only an API request that sends it as null does.

An instance imports its whole monitoring configuration, but not its eleven collector
credentials: `redis_password`, `postgresql_password`, `mysql_password`,
`mongodb_password`, `rabbitmq_password`, `haproxy_password`, `proxmox_token_secret`,
`tsdb_auth_header_value`, `tsdb_basic_auth_password`, `vllm_auth_header_value` and
`sglang_auth_header_value` are write-only and preserve on omission too, each paired
with a `<name>_set` boolean reporting whether the server holds one. Unlike the MQTT
credentials, sending null does not clear one: the API reads an empty or null value as
"keep the stored one", as the dashboard does, so a stored collector credential can be
replaced but not cleared (the exceptions are the dashboard's "Enable MongoDB on the
other members", described under `mongodb_password`, and a `vllm_auth_header_value` or
`sglang_auth_header_value` that the server's strip leaves blank, such as `"\u0000"`,
which fails the apply and must never be set: see each attribute). Turning a collector
off stops sending its credential to the agent, but the server keeps it stored.
Collector settings you do not put in the configuration keep their server-side values,
so adopting an instance does not flatten choices made in the dashboard.

## Development

```bash
make build      # compile the provider
make test       # run unit tests
make testacc    # run acceptance tests (requires API key, see below)
make install    # install locally for testing
make docs       # regenerate registry documentation
```

`make docs` regenerates `docs/` from the Go schema descriptions and `examples/`.
Never hand-edit `docs/` — CI regenerates it and fails on any diff. Use the make
target rather than calling `tfplugindocs generate` yourself: the target pins
`--provider-name fivenines --rendered-provider-name terraform-provider-fivenines`,
and without those flags tfplugindocs infers the provider name from the directory
name, so from a checkout not named `terraform-provider-fivenines` (a git worktree,
for example) the bare command deletes `docs/` and then fails mid-render.

### Acceptance tests

Unit tests pin the shapes the provider *believes* the API has. Only the
acceptance tests notice when the API changes underneath it, so they drive real
Terraform plans and applies against a live organisation:

```bash
TF_ACC=1 FIVENINES_API_KEY=fn_... make testacc
```

They need the `terraform` CLI on `PATH`, and they skip entirely without
`TF_ACC`, so `make test` stays offline and fast. **Point them at a dedicated
organisation with nothing else in it**: every test creates and destroys real
instances, monitors, tasks, devices, status pages and workflows. Resource names
are randomised with a `tf-acc-` prefix so parallel runs do not collide, and
`make sweep` deletes any `tf-acc-` resource over an hour old that a crashed run
left behind. Both targets first check that the key belongs to the acceptance
organisation named by `FIVENINES_ACC_ORG_ID` (defaulted in `GNUmakefile` to the
project's CI organisation) and refuse any other.

CI runs them every day against production, and on pushes to `main` (never on
pull requests: a fork must not see the key), via
`.github/workflows/acceptance.yml`. A missing key fails the run, and a red run
on `main` opens an `acceptance-failure` issue.

## Publishing

Releases are automated via GitHub Actions. The git tag *is* the version — there is no `VERSION` file and no changelog to update. To create a release:

```bash
git tag v0.6.0
git push origin v0.6.0
```

This triggers GoReleaser to build cross-platform binaries, sign checksums with GPG, and create a GitHub release, with release notes generated from the commit subjects since the last tag. The Terraform Registry picks up new releases automatically.

### Required GitHub Secrets

| Secret | Description |
|--------|-------------|
| `GPG_PRIVATE_KEY` | ASCII-armored GPG private key for signing releases |
| `GPG_PASSPHRASE` | Passphrase for the GPG key |
| `FIVENINES_API_KEY` | Write-scoped API token of the dedicated organisation the acceptance tests run against. Without it the acceptance workflow fails. |

An optional `FIVENINES_BASE_URL` repository *variable* points the acceptance
tests at a non-production API. An optional `FIVENINES_ACC_MATTERMOST_URL`
repository *secret*, a real Mattermost incoming webhook URL, enables the
Mattermost lifecycle test, which skips without it.
