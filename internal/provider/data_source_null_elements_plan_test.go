package provider_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// #102: a null element in a data source's list argument, or a null value in
// fivenines_metric_query's filters / exclude, is refused at plan time, naming
// the argument and what to write instead, as #97 did for the resources. It
// used to fail the read with the framework's "report this to the provider
// developer" conversion error, naming nothing (a list), or be sent to the API
// as JSON null (a filters value, which the API reads as [], an empty value
// list: the refusal says to write [] for that). A data source's attribute validators run
// only in a real plan, so a unit test that calls Read never sees them.

const (
	nullHostUUID  = "3cac0e44-0000-4000-8000-000000000001"
	instanceEntry = "an instance id, such as fivenines_instance.<name>.id"
	monitorEntry  = "an uptime monitor id, such as fivenines_uptime_monitor.<name>.id"
	taskEntry     = "a task id, such as fivenines_task.<name>.id"
	deviceEntry   = "a network device id, such as fivenines_network_device.<name>.id"
	labelEntry    = "a label value"
)

// noRequest is a fake API that fails the test on any request: a refused
// configuration reads nothing.
func noRequest(t *testing.T) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("a refused configuration reached the API: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}
}

func TestDataSourcePlan_NullListElementIsRefused(t *testing.T) {
	q := func(s string) string { return fmt.Sprintf("%q", s) }
	cases := []struct {
		name, config, where, attribute, entry string
	}{
		{"metric_query hosts", `data "fivenines_metric_query" "test" {
  resource = "cpu_usage"
  hosts    = [` + q(nullHostUUID) + `, null]
}`, "hosts[1]", "hosts", instanceEntry},
		{"metric_query monitors", `data "fivenines_metric_query" "test" {
  resource = "uptime_response_time_ms"
  monitors = [null]
}`, "monitors[0]", "monitors", monitorEntry},
		{"metric_query devices", `data "fivenines_metric_query" "test" {
  resource = "network_if_bytes_in"
  devices  = [null, ` + q(nullHostUUID) + `]
}`, "devices[0]", "devices", deviceEntry},
		{"uptime hosts", `data "fivenines_uptime" "test" {
  hosts = [null]
}`, "hosts[0]", "hosts", instanceEntry},
		{"uptime monitors", `data "fivenines_uptime" "test" {
  monitors = [` + q(nullHostUUID) + `, null]
}`, "monitors[1]", "monitors", monitorEntry},
		{"uptime tasks", `data "fivenines_uptime" "test" {
  tasks = [null]
}`, "tasks[0]", "tasks", taskEntry},
		{"ssl_status monitors", `data "fivenines_ssl_status" "test" {
  monitors = [null]
}`, "monitors[0]", "monitors", monitorEntry},
		{"cve_stats hosts", `data "fivenines_cve_stats" "test" {
  metric = "cve_count"
  hosts  = [null]
}`, "hosts[0]", "hosts", instanceEntry},
		{"vulnerabilities severity", `data "fivenines_vulnerabilities" "test" {
  instance_id = ` + q(nullHostUUID) + `
  severity    = ["Critical", null]
}`, "severity[1]", "severity", `"Critical", "High", "Medium", "Low" or "Unknown"`},
		{"metric_query filters list", `data "fivenines_metric_query" "test" {
  resource = "partition_percent"
  hosts    = [` + q(nullHostUUID) + `]
  filters  = { device = ["sda", null] }
}`, `filters["device"][1]`, `filters["device"]`, labelEntry},
		{"metric_query exclude list", `data "fivenines_metric_query" "test" {
  resource = "partition_percent"
  hosts    = [` + q(nullHostUUID) + `]
  exclude  = { device = [null] }
}`, `exclude["device"][0]`, `exclude["device"]`, labelEntry},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			planTest(t, noRequest(t))
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config:      providerConfig + c.config,
					ExpectError: nullRefused(c.where, c.attribute, c.entry),
				}},
			})
		})
	}

	// The usual source: a variable or a for expression that yields a null.
	t.Run("from a for expression", func(t *testing.T) {
		planTest(t, noRequest(t))
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{{
				Config: providerConfig + `
locals {
  names = ["web", "db"]
  ids   = { web = "` + nullHostUUID + `" }
}

data "fivenines_uptime" "test" {
  hosts = [for n in local.names : lookup(local.ids, n, null)]
}`,
				ExpectError: nullRefused("hosts[1]", "hosts", instanceEntry),
			}},
		})
	})
}

// nullValueRefused matches the refusal of a null value of a map of lists.
func nullValueRefused(where, attribute string) *regexp.Regexp {
	phrase := func(s string) string {
		return strings.ReplaceAll(regexp.QuoteMeta(s), " ", `\s+`)
	}
	return regexp.MustCompile(`(?s)Null Value.*` + phrase(where+" is null") + `.*` +
		phrase("Each value of "+attribute+" must be a list of label values: write one there ([] for an empty one), or leave the key out."))
}

// A null filters / exclude value used to be sent as "filters":{"device":null},
// which the API reads as `device = []`.
func TestMetricQueryDataSourcePlan_NullLabelFilterIsRefused(t *testing.T) {
	for _, attribute := range []string{"filters", "exclude"} {
		t.Run(attribute, func(t *testing.T) {
			planTest(t, noRequest(t))
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config: providerConfig + fmt.Sprintf(`
data "fivenines_metric_query" "test" {
  resource = "partition_percent"
  hosts    = [%q]
  %s = { mount = ["/"], device = null }
}`, nullHostUUID, attribute),
					ExpectError: nullValueRefused(attribute+`["device"]`, attribute),
				}},
			})
		})
	}
}

// An argument from a resource is unknown at plan time, so the data source is
// read during the apply: one that resolves to an id reads, and one that
// resolves to null is refused then, before the request.
func TestDataSourcePlan_NullListElementKnownOnlyAtApply(t *testing.T) {
	config := func(input string) string {
		return providerConfig + `
resource "terraform_data" "monitor" {
  input = ` + input + `
}

data "fivenines_ssl_status" "test" {
  monitors = [terraform_data.monitor.output]
}`
	}

	t.Run("resolving to an id reads", func(t *testing.T) {
		capture := &metricsCapture{}
		planTest(t, func(w http.ResponseWriter, r *http.Request) {
			capture.record(r)
			json.NewEncoder(w).Encode(map[string]interface{}{
				"result": map[string]interface{}{"type": "ssl", "items": []interface{}{}},
			})
		})
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{{
				Config: config(fmt.Sprintf("%q", nullHostUUID)),
				Check:  resource.TestCheckResourceAttr("data.fivenines_ssl_status.test", "monitors.0", nullHostUUID),
			}},
		})
		if !capture.sawPath("/api/v1/metrics/monitor_ssl") {
			t.Errorf("expected the read at apply, the fake saw %v", capture.paths)
		}
	})

	t.Run("resolving to null is refused before the request", func(t *testing.T) {
		planTest(t, noRequest(t))
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{{
				Config:      config("null"),
				ExpectError: nullRefused("monitors[0]", "monitors", monitorEntry),
			}},
		})
	})
}

// The walk over nested lists (#102) found two configurable lists of objects
// with no refusal. A null object there is refused now, naming the list. (A
// whole object taken from a variable, `[var.item]`, is unknown while
// Terraform validates the configuration, and the framework reads the
// attributes of an unknown object as null: it refuses it with "Missing
// Configuration for Required Attribute", null or not, before this validator
// sees a value. terraform-plugin-framework#186.)
func TestStatusPagePlan_NullItemIsRefused(t *testing.T) {
	planTest(t, noRequest(t))
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerConfig + `
locals {
  item = null
}

resource "fivenines_status_page" "test" {
  name  = "ACME Status"
  items = [local.item]
}`,
			PlanOnly:    true,
			ExpectError: nullRefused("items[0]", "items", "an object with item_type and item_id"),
		}},
	})
}

func TestStatusPageMaintenanceWindowPlan_NullAffectedItemIsRefused(t *testing.T) {
	planTest(t, noRequest(t))
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerConfig + `
resource "fivenines_status_page_maintenance_window" "test" {
  status_page_id = 1
  title          = "Database upgrade"
  starts_at      = "2026-09-01T22:00:00Z"
  ends_at        = "2026-09-01T23:00:00Z"
  affected_items = [null]
}`,
			PlanOnly:    true,
			ExpectError: nullRefused("affected_items[0]", "affected_items", "an object with item_type and item_id"),
		}},
	})
}

// dns_expected_records moved from its own validator onto the shared one
// (#102): the refusal now names the attribute and what to write, as every
// other list does.
func TestUptimeMonitorPlan_NullDNSRecordIsRefused(t *testing.T) {
	planTest(t, noRequest(t))
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerConfig + `
resource "fivenines_uptime_monitor" "dns" {
  name                 = "apex record"
  protocol             = "dns"
  hostname             = "example.com"
  dns_record_type      = "A"
  dns_expected_records = ["192.0.2.10", null]
}`,
			PlanOnly:    true,
			ExpectError: nullRefused("dns_expected_records[1]", "dns_expected_records", `an expected record, such as "192.0.2.10"`),
		}},
	})
}
