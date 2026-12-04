package provider_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// The panel fields the server gained after v0.27.0 (#69): host_scope and the
// read-only selected_hosts_deleted, options.show_legend, options.series_limit
// and targets.proxmox_clusters. Each one is driven through real Terraform
// against fakeDashboardAPI (dashboard_plan_test.go), which applies the
// server's host_scope rules rather than echoing the request, because every
// failure here is a plan-versus-result comparison a unit test never makes.

const panelFieldsDashboard = providerConfig + `
resource "fivenines_dashboard" "test" {
  name = "Fleet health"
}
`

// A configuration that sets none of the new fields plans nothing on its
// second run, never sends host_scope (so the API keeps or derives it) and
// sends the two new options as the nulls that mean "legend on" and "the
// metric's own cap", like every other option of an undeclared block.
func TestDashboardVisualizationPlan_NewFieldsUnsetPlanNothing(t *testing.T) {
	api := newFakeDashboardAPI()
	planTest(t, api.handler())

	config := panelFieldsDashboard + `
resource "fivenines_dashboard_visualization" "cve" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "cve_count"
  chart_type   = "stat"
}`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: config,
			Check: resource.ComposeAggregateTestCheckFunc(
				// Derived by the API: a CVE panel naming no instance counts the
				// whole organization.
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cve", "host_scope", "organization"),
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cve", "selected_hosts_deleted", "false"),
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cve", "target_kind", "organization"),
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cve", "targets.proxmox_clusters.#", "0"),
				resource.TestCheckNoResourceAttr("fivenines_dashboard_visualization.cve", "options"),
				func(_ *terraform.State) error {
					api.mu.Lock()
					defer api.mu.Unlock()
					if v, sent := api.lastPanelWrite["host_scope"]; sent {
						return fmt.Errorf("an unset host_scope was sent: %v", v)
					}
					options, _ := api.lastPanelWrite["options"].(map[string]interface{})
					for _, key := range []string{"show_legend", "series_limit"} {
						if v, sent := options[key]; !sent || v != nil {
							return fmt.Errorf("expected options.%s sent as null, got sent=%v value=%v", key, sent, v)
						}
					}
					return nil
				},
			),
		}, {
			Config:   config,
			PlanOnly: true,
		}},
	})
}

// show_legend = false and series_limit round-trip with an empty second plan,
// and removing them sends the nulls that turn the legend back on and restore
// the metric's own cap.
func TestDashboardVisualizationPlan_LegendAndSeriesLimitRoundTrip(t *testing.T) {
	api := newFakeDashboardAPI()
	planTest(t, api.handler())

	withOptions := panelFieldsDashboard + `
resource "fivenines_dashboard_visualization" "cpu" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "cpu_usage"

  options = {
    show_legend  = false
    series_limit = 5
  }
}`
	without := panelFieldsDashboard + `
resource "fivenines_dashboard_visualization" "cpu" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "cpu_usage"
}`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: withOptions,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "options.show_legend", "false"),
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "options.series_limit", "5"),
				resource.TestCheckNoResourceAttr("fivenines_dashboard_visualization.cpu", "options.limit"),
			),
		}, {
			Config:   withOptions,
			PlanOnly: true,
		}, {
			Config: without,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckNoResourceAttr("fivenines_dashboard_visualization.cpu", "options"),
				func(_ *terraform.State) error {
					api.mu.Lock()
					defer api.mu.Unlock()
					options := api.panel["options"].(map[string]interface{})
					if options["show_legend"] != nil || options["series_limit"] != nil {
						return fmt.Errorf("removing the options left them on the panel: %v", options)
					}
					return nil
				},
			),
		}, {
			Config:   without,
			PlanOnly: true,
		}},
	})
}

// series_limit is 1 to 50 on the server; anything else is refused at plan
// time rather than by a 422 several steps into the apply.
func TestDashboardVisualizationPlan_SeriesLimitOutOfRangeIsRefusedAtPlanTime(t *testing.T) {
	planTest(t, newFakeDashboardAPI().handler())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: panelFieldsDashboard + `
resource "fivenines_dashboard_visualization" "cpu" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "cpu_usage"
  options      = { series_limit = 51 }
}`,
			ExpectError: regexp.MustCompile(`(?s)series_limit.*between 1 and 50`),
		}},
	})
}

// An instance metric's panel: host_scope = "organization" charts every
// instance that reports the metric, and round-trips. Moving it to named
// instances with host_scope = "selected" reads back null on the server, which
// the provider keeps as "selected": without that, the apply fails as an
// inconsistent result and every later plan re-sends "selected".
func TestDashboardVisualizationPlan_HostScopeOnAnInstanceMetric(t *testing.T) {
	api := newFakeDashboardAPI()
	planTest(t, api.handler())

	everyInstance := panelFieldsDashboard + `
resource "fivenines_dashboard_visualization" "cpu" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "cpu_usage"
  host_scope   = "organization"
  targets      = { hosts = [] }
}`
	named := panelFieldsDashboard + `
resource "fivenines_dashboard_visualization" "cpu" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "cpu_usage"
  host_scope   = "selected"
  targets      = { hosts = ["11111111-1111-1111-1111-111111111111"] }
}`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: everyInstance,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "host_scope", "organization"),
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "targets.hosts.#", "0"),
			),
		}, {
			Config:   everyInstance,
			PlanOnly: true,
		}, {
			Config: named,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "host_scope", "selected"),
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "targets.hosts.#", "1"),
				func(_ *terraform.State) error {
					api.mu.Lock()
					defer api.mu.Unlock()
					if api.panel["host_scope"] != nil {
						return fmt.Errorf("the fake should read null here, as the server does; got %v", api.panel["host_scope"])
					}
					return nil
				},
			),
		}, {
			Config:   named,
			PlanOnly: true,
		}},
	})
}

// A CVE panel whose configuration leaves host_scope unset takes the scope the
// API derives from targets.hosts, and a scope later chosen in the dashboard
// plans nothing: an Optional+Computed attribute the configuration does not set
// belongs to the dashboard.
func TestDashboardVisualizationPlan_HostScopeChosenInTheDashboardPlansNothing(t *testing.T) {
	api := newFakeDashboardAPI()
	planTest(t, api.handler())

	config := panelFieldsDashboard + `
resource "fivenines_dashboard_visualization" "cve" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "cve_count"
  chart_type   = "stat"
}`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: config,
			Check:  resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cve", "host_scope", "organization"),
		}, {
			// Someone scopes the panel to "selected" in the dashboard: with no
			// instance left it reads as sealed.
			PreConfig: func() {
				api.mu.Lock()
				defer api.mu.Unlock()
				api.cveScopeSelected = true
				api.renderHostScope()
			},
			Config:   config,
			PlanOnly: true,
		}, {
			Config: config,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cve", "host_scope", "selected"),
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cve", "selected_hosts_deleted", "true"),
			),
		}},
	})
}

// An unrelated edit of a CVE panel whose configuration leaves host_scope unset
// never writes host_scope, so a scope chosen in the dashboard survives the
// update instead of being overwritten by whatever state last held.
func TestDashboardVisualizationPlan_UnsetHostScopeIsNotWrittenOnUpdate(t *testing.T) {
	api := newFakeDashboardAPI()
	planTest(t, api.handler())

	config := func(title string) string {
		return panelFieldsDashboard + `
resource "fivenines_dashboard_visualization" "cve" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "cve_count"
  chart_type   = "stat"
  title        = "` + title + `"
}`
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: config("Open CVEs"),
			Check:  resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cve", "host_scope", "organization"),
		}, {
			PreConfig: func() {
				api.mu.Lock()
				defer api.mu.Unlock()
				api.cveScopeSelected = true
				api.renderHostScope()
			},
			Config: config("Open CVEs, scoped"),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cve", "host_scope", "selected"),
				func(_ *terraform.State) error {
					api.mu.Lock()
					defer api.mu.Unlock()
					if got := api.lastPanelWrite["title"]; got != "Open CVEs, scoped" {
						return fmt.Errorf("the update did not reach the API: title %v", got)
					}
					if v, sent := api.lastPanelWrite["host_scope"]; sent {
						return fmt.Errorf("an unset host_scope was written on update: %v", v)
					}
					if !api.cveScopeSelected {
						return fmt.Errorf("the scope chosen in the dashboard was overwritten")
					}
					return nil
				},
			),
		}},
	})
}

// A CVE panel's scope follows targets.hosts when host_scope is unset: naming
// an instance makes it "selected", and the apply must accept that the planned
// unknown resolved there rather than to the prior "organization".
func TestDashboardVisualizationPlan_HostScopeFollowsTargetsOnACVEPanel(t *testing.T) {
	planTest(t, newFakeDashboardAPI().handler())

	withHosts := func(hosts string) string {
		return panelFieldsDashboard + `
resource "fivenines_dashboard_visualization" "cve" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "cve_count"
  chart_type   = "stat"
  targets      = { hosts = [` + hosts + `] }
}`
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: withHosts(""),
			Check:  resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cve", "host_scope", "organization"),
		}, {
			Config: withHosts(`"11111111-1111-1111-1111-111111111111"`),
			Check:  resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cve", "host_scope", "selected"),
		}, {
			Config:   withHosts(`"11111111-1111-1111-1111-111111111111"`),
			PlanOnly: true,
		}},
	})
}

// host_scope = "organization" beside named instances is the pair the API
// always refuses, so it is refused at plan time instead.
func TestDashboardVisualizationPlan_HostScopeOrganizationBesideHostsIsRefusedAtPlanTime(t *testing.T) {
	planTest(t, newFakeDashboardAPI().handler())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: panelFieldsDashboard + `
resource "fivenines_dashboard_visualization" "cpu" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "cpu_usage"
  host_scope   = "organization"
  targets      = { hosts = ["11111111-1111-1111-1111-111111111111"] }
}`,
			ExpectError: regexp.MustCompile(`host_scope "organization" cannot name instances`),
		}, {
			Config: panelFieldsDashboard + `
resource "fivenines_dashboard_visualization" "cpu" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "cpu_usage"
  host_scope   = "everything"
}`,
			ExpectError: regexp.MustCompile(`(?s)host_scope.*value must be one of`),
		}},
	})
}

// targets.proxmox_clusters is the CI organisation's blind spot: it has no
// Proxmox cluster, so this plan test against the fake is the only round trip
// of the target kind. The other kinds stay empty lists, never omitted from
// the body when the configuration declares them, and never written when it
// does not.
func TestDashboardVisualizationPlan_ProxmoxClusterTargetsRoundTrip(t *testing.T) {
	api := newFakeDashboardAPI()
	planTest(t, api.handler())

	config := panelFieldsDashboard + `
resource "fivenines_dashboard_visualization" "quorum" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "proxmox_cluster_quorate"
  chart_type   = "stat"
  targets      = { proxmox_clusters = ["22222222-2222-2222-2222-222222222222"] }
  options      = { reducer = "min" }
}`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: config,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.quorum", "target_kind", "proxmox_clusters"),
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.quorum", "targets.proxmox_clusters.#", "1"),
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.quorum", "targets.proxmox_clusters.0", "22222222-2222-2222-2222-222222222222"),
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.quorum", "targets.hosts.#", "0"),
				resource.TestCheckNoResourceAttr("fivenines_dashboard_visualization.quorum", "host_scope"),
				func(_ *terraform.State) error {
					api.mu.Lock()
					defer api.mu.Unlock()
					targets, _ := api.lastPanelWrite["targets"].(map[string]interface{})
					if list, _ := targets["proxmox_clusters"].([]interface{}); len(list) != 1 {
						return fmt.Errorf("expected one proxmox cluster sent, got %v", targets["proxmox_clusters"])
					}
					if _, sent := targets["hosts"]; sent {
						return fmt.Errorf("an undeclared target kind was written: %v", targets)
					}
					return nil
				},
			),
		}, {
			Config:   config,
			PlanOnly: true,
		}},
	})
}
