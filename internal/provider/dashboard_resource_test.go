package provider_test

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// The dashboard resources against the live API (#69). The CI organisation
// has no instance and no Proxmox cluster, so the panels here chart every
// instance (host_scope "organization", nothing named) or the organization's
// CVE count; targets.proxmox_clusters is covered by
// TestDashboardVisualizationPlan_ProxmoxClusterTargetsRoundTrip against the
// fake only. Every dashboard is named tf-acc-..., and cmd/tf-acc-sweep deletes
// a leftover one with its sections, panels and share link.

func testAccCheckDashboardDestroyed() resource.TestCheckFunc {
	return checkDestroyed("fivenines_dashboard", func(ctx context.Context, id string) error {
		n, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			return err
		}
		_, _, err = testAccClient().GetDashboard(ctx, n)
		return err
	})
}

// testAccDashboardID reads the dashboard's id out of state, for a check that
// asks the API directly.
func testAccDashboardID(s *terraform.State) (int64, error) {
	rs, ok := s.RootModule().Resources["fivenines_dashboard.test"]
	if !ok {
		return 0, fmt.Errorf("fivenines_dashboard.test is not in state")
	}
	return strconv.ParseInt(rs.Primary.ID, 10, 64)
}

func testAccDashboardPanelsConfig(name, options string) string {
	return fmt.Sprintf(providerConfig+`
resource "fivenines_dashboard" "test" {
  name = %[1]q
}

# Every instance that reports cpu_usage, resolved when the panel is read.
resource "fivenines_dashboard_visualization" "cpu" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "cpu_usage"
  title        = "CPU"
  host_scope   = "organization"
  targets      = { hosts = [] }
%[2]s
}

# host_scope left to the API: a CVE panel naming no instance counts the
# whole organization.
resource "fivenines_dashboard_visualization" "cve" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "cve_count"
  chart_type   = "stat"
  title        = "CVEs"
}
`, name, options)
}

// host_scope, selected_hosts_deleted, options.show_legend and
// options.series_limit each round-trip with an empty second plan, and
// removing the two options clears them.
func TestAccDashboardVisualization_hostScopeLegendSeriesLimit(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-dash")
	withOptions := testAccDashboardPanelsConfig(name, `
  options = {
    show_legend  = false
    series_limit = 5
  }`)
	withoutOptions := testAccDashboardPanelsConfig(name, "")

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckDashboardDestroyed(),
		Steps: []resource.TestStep{
			{
				Config: withOptions,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "host_scope", "organization"),
					resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "selected_hosts_deleted", "false"),
					resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "options.show_legend", "false"),
					resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "options.series_limit", "5"),
					resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "targets.proxmox_clusters.#", "0"),
					resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cve", "host_scope", "organization"),
					resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cve", "selected_hosts_deleted", "false"),
					resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cve", "target_kind", "organization"),
					resource.TestCheckNoResourceAttr("fivenines_dashboard_visualization.cve", "options"),
				),
			},
			{
				Config:   withOptions,
				PlanOnly: true,
			},
			{
				Config: withoutOptions,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("fivenines_dashboard_visualization.cpu", "options"),
					resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "host_scope", "organization"),
				),
			},
			{
				Config:   withoutOptions,
				PlanOnly: true,
			},
		},
	})
}

func testAccDashboardSectionConfig(name, section string, withSection bool) string {
	sectionBlock := ""
	sectionRef := ""
	if withSection {
		sectionBlock = fmt.Sprintf(`
resource "fivenines_dashboard_section" "compute" {
  dashboard_id = fivenines_dashboard.test.id
  name         = %q
}
`, section)
		sectionRef = "section      = fivenines_dashboard_section.compute.name"
	}
	return fmt.Sprintf(providerConfig+`
resource "fivenines_dashboard" "test" {
  name = %[1]q
}
%[2]s
resource "fivenines_dashboard_visualization" "cpu" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "cpu_usage"
  host_scope   = "organization"
  targets      = { hosts = [] }
  %[3]s

  # Keeps the panel in the section until the section's own DELETE runs:
  # without it Terraform moves the panel out first, and the destroy would
  # have nothing to release.
  lifecycle {
    ignore_changes = [section]
  }
}
`, name, sectionBlock, sectionRef)
}

// Destroying a section keeps the panel a fivenines_dashboard_visualization
// manages: the provider sends panels=release, and the panel lands in the
// ungrouped grid, still in state, with an empty plan after.
func TestAccDashboardSection_destroyKeepsManagedPanel(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-dash")
	section := acctest.RandomWithPrefix("tf-acc-section")

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckDashboardDestroyed(),
		Steps: []resource.TestStep{
			{
				Config: testAccDashboardSectionConfig(name, section, true),
				// Not the dashboard's section_count: the dashboard is created
				// before the section, and its counts read back on the next refresh.
				Check: resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "section", section),
			},
			{
				Config: testAccDashboardSectionConfig(name, section, false),
				Check: func(s *terraform.State) error {
					dashboardID, err := testAccDashboardID(s)
					if err != nil {
						return err
					}
					d, _, err := testAccClient().GetDashboard(context.Background(), dashboardID)
					if err != nil {
						return err
					}
					if len(d.Sections) != 0 {
						return fmt.Errorf("the section is still there: %+v", d.Sections)
					}
					if len(d.Visualizations) != 1 {
						return fmt.Errorf("the section destroy took the managed panel with it: %d panels left", len(d.Visualizations))
					}
					if d.Visualizations[0].Section != nil {
						return fmt.Errorf("the released panel still names section %q", *d.Visualizations[0].Section)
					}
					return nil
				},
			},
			{
				Config: testAccDashboardSectionConfig(name, section, false),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("fivenines_dashboard_visualization.cpu", "section"),
					resource.TestCheckResourceAttr("fivenines_dashboard.test", "section_count", "0"),
					resource.TestCheckResourceAttr("fivenines_dashboard.test", "visualization_count", "1"),
				),
			},
			{
				Config:   testAccDashboardSectionConfig(name, section, false),
				PlanOnly: true,
			},
		},
	})
}

func testAccDashboardShareConfig(name string, shared bool) string {
	share := ""
	if shared {
		share = `
resource "fivenines_dashboard_share" "test" {
  dashboard_id = fivenines_dashboard.test.id
}
`
	}
	// No panel: the link this test mints publishes an empty dashboard, so a run
	// that dies before revoking it leaks nothing until the sweep deletes it.
	return fmt.Sprintf(providerConfig+`
resource "fivenines_dashboard" "test" {
  name = %[1]q
}
%[2]s`, name, share)
}

func testAccCheckDashboardShared(want bool) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		dashboardID, err := testAccDashboardID(s)
		if err != nil {
			return err
		}
		d, _, err := testAccClient().GetDashboard(context.Background(), dashboardID)
		if err != nil {
			return err
		}
		if d.Shared != want {
			return fmt.Errorf("dashboard %d: shared=%v, want %v", dashboardID, d.Shared, want)
		}
		return nil
	}
}

// testAccCheckSameShareURL compares the dashboard's share_url with the share
// resource's without ever printing either: TestCheckResourceAttrPair puts both
// values in its failure message, and this log is a CI artifact.
func testAccCheckSameShareURL() resource.TestCheckFunc {
	return func(s *terraform.State) error {
		dashboard, ok := s.RootModule().Resources["fivenines_dashboard.test"]
		if !ok {
			return fmt.Errorf("fivenines_dashboard.test is not in state")
		}
		share, ok := s.RootModule().Resources["fivenines_dashboard_share.test"]
		if !ok {
			return fmt.Errorf("fivenines_dashboard_share.test is not in state")
		}
		a, b := dashboard.Primary.Attributes["share_url"], share.Primary.Attributes["share_url"]
		if a == "" || a != b {
			return fmt.Errorf("the dashboard's share_url (set=%v) differs from the share resource's (set=%v)", a != "", b != "")
		}
		return nil
	}
}

// Share on, an empty second plan, import, share off. The share URL is
// checked for presence only, never printed: its slug is the credential and
// this log is a CI artifact.
func TestAccDashboardShare_onThenOff(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-dash-share")

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckDashboardDestroyed(),
		Steps: []resource.TestStep{
			{
				Config: testAccDashboardShareConfig(name, true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("fivenines_dashboard_share.test", "share_url"),
					resource.TestCheckResourceAttrPair("fivenines_dashboard_share.test", "dashboard_id", "fivenines_dashboard.test", "id"),
					testAccCheckDashboardShared(true),
				),
			},
			{
				// The dashboard's read-only `shared` follows on refresh and
				// plans nothing.
				Config: testAccDashboardShareConfig(name, true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_dashboard.test", "shared", "true"),
					testAccCheckSameShareURL(),
				),
			},
			{
				Config:   testAccDashboardShareConfig(name, true),
				PlanOnly: true,
			},
			{
				ResourceName:      "fivenines_dashboard_share.test",
				ImportState:       true,
				ImportStateVerify: true,
				// Compared, a mismatch would print both values into the log.
				ImportStateVerifyIgnore: []string{"share_url"},
			},
			{
				Config: testAccDashboardShareConfig(name, false),
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccCheckDashboardShared(false),
				),
			},
			{
				Config: testAccDashboardShareConfig(name, false),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_dashboard.test", "shared", "false"),
					resource.TestCheckNoResourceAttr("fivenines_dashboard.test", "share_url"),
				),
			},
			{
				Config:   testAccDashboardShareConfig(name, false),
				PlanOnly: true,
			},
		},
	})
}

// #87 against the live API: a panel's target ids written out of the order the
// API reads them back in (sorted) apply, the next plan is empty, and an import
// reads the API's order. Two uptime monitors the test creates are the targets,
// listed in descending order, which the API's ascending read never matches.
func TestAccDashboardVisualization_targetsOutOfOrder(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-dash")
	monitor := acctest.RandomWithPrefix("tf-acc-monitor")

	config := fmt.Sprintf(providerConfig+`
resource "fivenines_dashboard" "test" {
  name = %[1]q
}

resource "fivenines_uptime_monitor" "first" {
  name     = "%[2]s-1"
  protocol = "https"
  url      = "https://example.com/health"
}

resource "fivenines_uptime_monitor" "second" {
  name     = "%[2]s-2"
  protocol = "https"
  url      = "https://example.com/status"
}

resource "fivenines_dashboard_visualization" "latency" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "uptime_response_time_ms"
  chart_type   = "line"
  targets = {
    uptime_monitors = reverse(sort([fivenines_uptime_monitor.first.id, fivenines_uptime_monitor.second.id]))
  }
}
`, name, monitor)

	const addr = "fivenines_dashboard_visualization.latency"
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: resource.ComposeAggregateTestCheckFunc(
			testAccCheckDashboardDestroyed(),
			testAccCheckUptimeMonitorDestroyed(),
		),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "target_kind", "uptime_monitors"),
					resource.TestCheckResourceAttr(addr, "targets.uptime_monitors.#", "2"),
					func(s *terraform.State) error {
						attrs := s.RootModule().Resources[addr].Primary.Attributes
						if first, second := attrs["targets.uptime_monitors.0"], attrs["targets.uptime_monitors.1"]; first <= second {
							return fmt.Errorf("expected the written descending order in state, got %s, %s", first, second)
						}
						return nil
					},
				),
			},
			{
				Config:   config,
				PlanOnly: true,
			},
			{
				ResourceName: addr,
				ImportState:  true,
				ImportStateIdFunc: func(s *terraform.State) (string, error) {
					rs := s.RootModule().Resources[addr]
					return rs.Primary.Attributes["dashboard_id"] + ":" + rs.Primary.ID, nil
				},
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					attrs := states[0].Attributes
					if attrs["targets.uptime_monitors.#"] != "2" {
						return fmt.Errorf("expected two monitors imported, got %v", attrs["targets.uptime_monitors.#"])
					}
					if first, second := attrs["targets.uptime_monitors.0"], attrs["targets.uptime_monitors.1"]; first >= second {
						return fmt.Errorf("an import must read the API's sorted order, got %s, %s", first, second)
					}
					return nil
				},
			},
		},
	})
}

// #92 against the live provider: a target list naming an id twice is refused
// at plan time, with the attribute named. Plan-only, so nothing is created.
func TestAccDashboardVisualization_refusesRepeatedTarget(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-dash")

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(providerConfig+`
resource "fivenines_dashboard" "test" {
  name = %[1]q
}

resource "fivenines_dashboard_visualization" "panel" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "uptime_response_time_ms"
  chart_type   = "line"
  targets = {
    uptime_monitors = [
      "aaaaaaaa-0000-4000-8000-000000000001",
      "aaaaaaaa-0000-4000-8000-000000000001",
    ]
  }
}
`, name),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`(?s)Duplicate List Value.*targets\.uptime_monitors names\s+"aaaaaaaa-0000-4000-8000-000000000001"\s+more\s+than\s+once`),
		}},
	})
}

// #97 against the live provider: a null in a target list is refused at plan
// time, with the attribute named. Plan-only, so nothing is created.
func TestAccDashboardVisualization_refusesNullTarget(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-dash")

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(providerConfig+`
resource "fivenines_dashboard" "test" {
  name = %[1]q
}

resource "fivenines_dashboard_visualization" "panel" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "uptime_response_time_ms"
  chart_type   = "line"
  targets = {
    uptime_monitors = ["aaaaaaaa-0000-4000-8000-000000000001", null]
  }
}
`, name),
			PlanOnly: true,
			ExpectError: nullRefused("targets.uptime_monitors[1]", "targets.uptime_monitors",
				"an uptime monitor id, such as fivenines_uptime_monitor.<name>.id"),
		}},
	})
}
