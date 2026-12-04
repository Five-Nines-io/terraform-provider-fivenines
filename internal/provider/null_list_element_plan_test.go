package provider_test

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// #97: a null element in an id, number or name list is refused at plan time,
// naming the attribute and what to write instead. It used to get through:
// probe_region_ids = [1, null] sent region id 0 (the null decoded as the zero
// value), and a null in a visualization's targets list was dropped on the way
// out, so the API's read-back differed from the plan and the apply failed as
// an inconsistent result. An element known only at apply (another resource's
// output) never errors at plan time.

// nullRefused matches the refusal of a null at where (`probe_region_ids[1]`,
// say) in attribute, whose entries must be entry. Terraform wraps the detail
// at any space, so each space matches any run of whitespace.
func nullRefused(where, attribute, entry string) *regexp.Regexp {
	phrase := func(s string) string {
		return strings.ReplaceAll(regexp.QuoteMeta(s), " ", `\s+`)
	}
	return regexp.MustCompile(`(?s)Null Element.*` + phrase(where+" is null") + `.*` +
		phrase("Each entry of "+attribute+" must be "+entry+": write it there, or leave the entry out."))
}

// writeCounter is a fake API that answers 404 to everything and counts the
// requests that would write: a refused plan sends none.
type writeCounter struct {
	mu     sync.Mutex
	writes []string
}

func (c *writeCounter) handler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		c.mu.Lock()
		c.writes = append(c.writes, r.Method+" "+r.URL.Path)
		c.mu.Unlock()
	}
	http.NotFound(w, r)
}

func (c *writeCounter) expectNone(t *testing.T) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.writes) != 0 {
		t.Errorf("expected no write, the fake received %v", c.writes)
	}
}

const probeRegionEntry = "a probe region id, such as an id from the fivenines_probe_regions data source"

func TestUptimeMonitorPlan_NullProbeRegionIDIsRefused(t *testing.T) {
	t.Run("a literal null", func(t *testing.T) {
		fake := newUptimeFake(t)
		planTest(t, fake.handler)
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{{
				Config: monitorConfig(`  probe_region_ids   = [1, null]
  confirmation_count = 1`),
				ExpectError: nullRefused("probe_region_ids[1]", "probe_region_ids", probeRegionEntry),
			}},
		})
		if n := writesSoFar(fake); n != 0 {
			t.Errorf("expected no request, the fake received %d write(s)", n)
		}
	})

	// The usual source: a variable or a for expression that yields a null.
	t.Run("from a for expression", func(t *testing.T) {
		fake := newUptimeFake(t)
		planTest(t, fake.handler)
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{{
				Config: monitorConfig(`  probe_region_ids   = [for r in local.regions : lookup(local.ids, r, null)]
  confirmation_count = 1`) + `

locals {
  regions = ["eu", "mars", "us"]
  ids     = { eu = 1, us = 3 }
}`,
				ExpectError: nullRefused("probe_region_ids[1]", "probe_region_ids", probeRegionEntry),
			}},
		})
		if n := writesSoFar(fake); n != 0 {
			t.Errorf("expected no request, the fake received %d write(s)", n)
		}
	})

	// An element from another resource is unknown at plan time and never
	// refused then: one that resolves to an id applies.
	t.Run("an element known only at apply plans and applies", func(t *testing.T) {
		fake := newUptimeFake(t)
		planTest(t, fake.handler)
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{{
				Config: monitorConfig(`  probe_region_ids   = [1, terraform_data.region.output]
  confirmation_count = 1`) + `

resource "terraform_data" "region" {
  input = 3
}`,
				Check: checkListAttr(monitorAddr, "probe_region_ids", "1", "3"),
			}},
		})
	})

	// One that resolves to null is refused when Terraform validates the
	// configuration again during the apply, before the monitor's request.
	t.Run("an element that resolves to null at apply is refused before any request", func(t *testing.T) {
		fake := newUptimeFake(t)
		planTest(t, fake.handler)
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{{
				Config: monitorConfig(`  probe_region_ids   = [1, terraform_data.region.output]
  confirmation_count = 1`) + `

resource "terraform_data" "region" {
  input = null
}`,
				ExpectError: nullRefused("probe_region_ids[1]", "probe_region_ids", probeRegionEntry),
			}},
		})
		if n := writesSoFar(fake); n != 0 {
			t.Errorf("expected no request, the fake received %d write(s)", n)
		}
	})
}

// Every visualization target kind refuses a null at plan time. It used to be
// dropped on the way out, and the apply then failed as an inconsistent result.
func TestDashboardVisualizationPlan_NullTargetIsRefused(t *testing.T) {
	kinds := []struct{ kind, metric, entry string }{
		{"hosts", "cpu_usage", "an instance id, such as fivenines_instance.<name>.id"},
		{"uptime_monitors", "uptime_response_time_ms", "an uptime monitor id, such as fivenines_uptime_monitor.<name>.id"},
		{"tasks", "task_uptime", "a task id, such as fivenines_task.<name>.id"},
		{"network_devices", "network_if_bytes_in", "a network device id, such as fivenines_network_device.<name>.id"},
		{"ceph_clusters", "ceph_osd_up", "a Ceph cluster id, from the fivenines_ceph_clusters data source"},
		{"proxmox_clusters", "proxmox_cluster_quorate", "a Proxmox cluster id, from the fivenines_proxmox_clusters data source"},
	}
	for _, k := range kinds {
		t.Run(k.kind, func(t *testing.T) {
			api := newFakeDashboardAPI()
			planTest(t, api.handler())
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config: panelFieldsDashboard + fmt.Sprintf(`
resource "fivenines_dashboard_visualization" "panel" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = %q
  chart_type   = "line"
  targets      = { %s = [%q, null] }
}`, k.metric, k.kind, idA),
					ExpectError: nullRefused("targets."+k.kind+"[1]", "targets."+k.kind, k.entry),
				}},
			})
			api.mu.Lock()
			defer api.mu.Unlock()
			if api.lastPanelWrite != nil {
				t.Errorf("expected no panel write, the fake received %v", api.lastPanelWrite)
			}
		})
	}

	// A target from another resource is unknown at plan time and plans; it
	// applies once it resolves to an id.
	t.Run("an element known only at apply plans and applies", func(t *testing.T) {
		api := newFakeDashboardAPI()
		planTest(t, api.handler())
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{{
				Config: panelFieldsDashboard + fmt.Sprintf(`
resource "terraform_data" "host" {
  input = %q
}

resource "fivenines_dashboard_visualization" "panel" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "cpu_usage"
  chart_type   = "line"
  targets      = { hosts = [%q, terraform_data.host.output] }
}`, idB, idA),
				Check: checkListAttr("fivenines_dashboard_visualization.panel", "targets.hosts", idA, idB),
			}},
		})
	})
}

// The sweep: every other list or set a resource's configuration can set
// refuses a null too. Before, each one either sent the zero value
// (expected_status_codes: 0; sections: "", which the API refuses), dropped it
// (host_ids, ip_families, options.dimensions: an inconsistent result), or
// failed the apply with an error asking to report a provider bug (the
// membership sets and scopes).
func TestResourcePlan_NullElementIsRefused(t *testing.T) {
	cases := []struct {
		name, config, where, attribute, entry string
	}{
		{
			name:      "uptime_monitor expected_status_codes",
			config:    monitorConfig(`  expected_status_codes = [200, null]`),
			where:     "expected_status_codes[1]",
			attribute: "expected_status_codes",
			entry:     "an HTTP status code",
		},
		{
			name:      "uptime_monitor host_ids",
			config:    monitorConfig(`  host_ids = ["` + idA + `", null]`),
			where:     "An entry of host_ids",
			attribute: "host_ids",
			entry:     "an instance id, such as fivenines_instance.<name>.id",
		},
		{
			name:      "uptime_monitor ip_families",
			config:    monitorConfig(`  ip_families = ["ipv4", null]`),
			where:     "An entry of ip_families",
			attribute: "ip_families",
			entry:     `"ipv4" or "ipv6"`,
		},
		{
			name: "dashboard_visualization options.dimensions",
			config: panelFieldsDashboard + `
resource "fivenines_dashboard_visualization" "panel" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "network_bytes"
  chart_type   = "line"
  options      = { dimensions = ["recv", null] }
}`,
			where:     "options.dimensions[1]",
			attribute: "options.dimensions",
			entry:     "a dimension name",
		},
		{
			name: "status_page sections",
			config: providerConfig + `
resource "fivenines_status_page" "test" {
  name     = "ACME Status"
  sections = ["API", null]
}`,
			where:     "sections[1]",
			attribute: "sections",
			entry:     "a section name",
		},
		{
			name: "instance service_ids",
			config: providerConfig + `
resource "fivenines_instance" "test" {
  display_name = "web-01"
  service_ids  = ["` + idA + `", null]
}`,
			where:     "An entry of service_ids",
			attribute: "service_ids",
			entry:     "a service id, such as fivenines_service.<name>.id",
		},
		{
			name: "api_token scopes",
			config: providerConfig + `
resource "fivenines_api_token" "test" {
  name   = "CI deploy key"
  scopes = ["write", null]
}`,
			where:     "An entry of scopes",
			attribute: "scopes",
			entry:     `"read" or "write"`,
		},
	}
	for _, member := range []struct{ attribute, source string }{
		{"host_ids", "fivenines_instance.<name>.id"},
		{"uptime_monitor_ids", "fivenines_uptime_monitor.<name>.id"},
		{"task_ids", "fivenines_task.<name>.id"},
		{"network_device_ids", "fivenines_network_device.<name>.id"},
	} {
		cases = append(cases, struct{ name, config, where, attribute, entry string }{
			name: "service " + member.attribute,
			config: providerConfig + fmt.Sprintf(`
resource "fivenines_service" "test" {
  name = "Production"
  %s = [%q, null]
}`, member.attribute, idA),
			where:     "An entry of " + member.attribute,
			attribute: member.attribute,
			entry:     "an id, such as " + member.source,
		})
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &writeCounter{}
			planTest(t, fake.handler)
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config:      tc.config,
					ExpectError: nullRefused(tc.where, tc.attribute, tc.entry),
				}},
			})
			fake.expectNone(t)
		})
	}
}
