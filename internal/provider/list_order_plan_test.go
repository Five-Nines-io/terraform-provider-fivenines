package provider_test

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// #87: a List attribute the API reads back in an order of its own. Every
// visualization target kind comes back sorted (VisualizationSerializer#targets),
// and probe_region_ids in the order of a join with no ORDER BY. Written in any
// other order, the same ids used to fail the apply as "Provider produced
// inconsistent result after apply". The fakes (fakeDashboardAPI, uptimeFake)
// reorder what they store the same way, so a round trip through them proves
// the written order survives.

const (
	idA = "aaaaaaaa-0000-4000-8000-000000000001"
	idB = "bbbbbbbb-0000-4000-8000-000000000002"
	idC = "cccccccc-0000-4000-8000-000000000003"
	idD = "dddddddd-0000-4000-8000-000000000004"
)

const visualizationAddr = "fivenines_dashboard_visualization.panel"

func targetsConfig(kind, metric string, ids ...string) string {
	return panelFieldsDashboard + fmt.Sprintf(`
resource "fivenines_dashboard_visualization" "panel" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = %q
  chart_type   = "line"
  targets      = { %s = [%s] }
}`, metric, kind, quoted(ids))
}

func quoted(ids []string) string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = fmt.Sprintf("%q", id)
	}
	return strings.Join(out, ", ")
}

// checkListAttr checks a list attribute's elements, in order.
func checkListAttr(addr, attr string, want ...string) resource.TestCheckFunc {
	checks := []resource.TestCheckFunc{resource.TestCheckResourceAttr(addr, attr+".#", fmt.Sprint(len(want)))}
	for i, v := range want {
		checks = append(checks, resource.TestCheckResourceAttr(addr, fmt.Sprintf("%s.%d", attr, i), v))
	}
	return resource.ComposeAggregateTestCheckFunc(checks...)
}

// storedTargets is what the fake API holds for a kind, in its order.
func storedTargets(api *fakeDashboardAPI, kind string) []string {
	api.mu.Lock()
	defer api.mu.Unlock()
	list, _ := api.panel["targets"].(map[string]interface{})[kind].([]interface{})
	out := make([]string, 0, len(list))
	for _, v := range list {
		out = append(out, v.(string))
	}
	return out
}

func checkStoredTargets(api *fakeDashboardAPI, kind string, want ...string) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		if got := storedTargets(api, kind); !slices.Equal(got, want) {
			return fmt.Errorf("expected the API to hold %s = %v, it holds %v", kind, want, got)
		}
		return nil
	}
}

// Every target kind: ids written out of the API's order apply, state keeps the
// written order, and the next plan (which refreshes first) is empty. The API
// holds them sorted, which is what makes the case a real one.
func TestDashboardVisualizationPlan_TargetsOutOfOrderApplyAndPlanNothing(t *testing.T) {
	kinds := []struct{ kind, metric string }{
		{"hosts", "cpu_usage"},
		{"uptime_monitors", "uptime_response_time_ms"},
		{"tasks", "task_uptime"},
		{"network_devices", "network_if_bytes_in"},
		{"ceph_clusters", "ceph_osd_up"},
		{"proxmox_clusters", "proxmox_cluster_quorate"},
	}
	for _, k := range kinds {
		t.Run(k.kind, func(t *testing.T) {
			api := newFakeDashboardAPI()
			planTest(t, api.handler())
			config := targetsConfig(k.kind, k.metric, idC, idA, idB)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config: config,
					Check: resource.ComposeAggregateTestCheckFunc(
						resource.TestCheckResourceAttr(visualizationAddr, "target_kind", k.kind),
						checkListAttr(visualizationAddr, "targets."+k.kind, idC, idA, idB),
						checkStoredTargets(api, k.kind, idA, idB, idC),
					),
				}, {
					Config:   config,
					PlanOnly: true,
				}},
			})
		})
	}
}

// A change of membership is still a change, in both directions: one made in
// the configuration applies and keeps its own order, one made in the
// dashboard plans an update back to the configuration. An order-only edit of
// the configuration applies and converges. An import has no written order to
// keep and reads the API's.
func TestDashboardVisualizationPlan_TargetMembershipChangesAndImport(t *testing.T) {
	api := newFakeDashboardAPI()
	planTest(t, api.handler())
	config := func(ids ...string) string { return targetsConfig("hosts", "cpu_usage", ids...) }

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config(idC, idA),
				Check:  checkListAttr(visualizationAddr, "targets.hosts", idC, idA),
			},
			{
				// Added in the configuration: an update, in the written order.
				Config: config(idD, idA, idB),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(visualizationAddr, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkListAttr(visualizationAddr, "targets.hosts", idD, idA, idB),
					checkStoredTargets(api, "hosts", idA, idB, idD),
				),
			},
			{Config: config(idD, idA, idB), PlanOnly: true},
			{
				// Changed in the dashboard: the refresh reads the API's list,
				// and the plan puts the configuration's back.
				PreConfig: func() {
					api.mu.Lock()
					defer api.mu.Unlock()
					api.panel["targets"].(map[string]interface{})["hosts"] = []interface{}{idA, idB, idC, idD}
				},
				Config: config(idD, idA, idB),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(visualizationAddr, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkListAttr(visualizationAddr, "targets.hosts", idD, idA, idB),
					checkStoredTargets(api, "hosts", idA, idB, idD),
				),
			},
			{
				// Order only: a List compares in order, so this is an update
				// sending the same ids, and it converges.
				Config: config(idB, idD, idA),
				Check:  checkListAttr(visualizationAddr, "targets.hosts", idB, idD, idA),
			},
			{Config: config(idB, idD, idA), PlanOnly: true},
			{
				ResourceName:      visualizationAddr,
				ImportState:       true,
				ImportStateIdFunc: visualizationImportID,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("expected one imported panel, got %d", len(states))
					}
					attrs := states[0].Attributes
					got := []string{attrs["targets.hosts.0"], attrs["targets.hosts.1"], attrs["targets.hosts.2"]}
					if want := []string{idA, idB, idD}; attrs["targets.hosts.#"] != "3" || !slices.Equal(got, want) {
						return fmt.Errorf("an import must read the API's order %v, got %s %v", want, attrs["targets.hosts.#"], got)
					}
					return nil
				},
			},
		},
	})
}

func visualizationImportID(s *terraform.State) (string, error) {
	rs, ok := s.RootModule().Resources[visualizationAddr]
	if !ok {
		return "", fmt.Errorf("%s not in state", visualizationAddr)
	}
	return rs.Primary.Attributes["dashboard_id"] + ":" + rs.Primary.ID, nil
}

// probe_region_ids, the same rules. Each write sends the regions in the
// configuration's order; the fake stores them by id, as the API's join reads
// them.
func TestUptimeMonitorPlan_ProbeRegionIDsOutOfOrder(t *testing.T) {
	fake := newUptimeFake(t)
	planTest(t, fake.handler)
	regions := func(list string, count int) string {
		return monitorConfig(fmt.Sprintf("  probe_region_ids   = %s\n  confirmation_count = %d", list, count))
	}
	stored := func(want ...int) resource.TestCheckFunc {
		return func(_ *terraform.State) error {
			fake.mu.Lock()
			defer fake.mu.Unlock()
			list, _ := fake.mon["probe_region_ids"].([]interface{})
			got := make([]int, 0, len(list))
			for _, v := range list {
				got = append(got, jsonInt(v))
			}
			if !slices.Equal(got, want) {
				return fmt.Errorf("expected the API to hold regions %v, it holds %v", want, got)
			}
			return nil
		}
	}
	sent := func(want ...int) resource.TestCheckFunc {
		return func(_ *terraform.State) error {
			list, _ := fake.lastWrite()["probe_region_ids"].([]interface{})
			got := make([]int, 0, len(list))
			for _, v := range list {
				got = append(got, jsonInt(v))
			}
			if !slices.Equal(got, want) {
				return fmt.Errorf("expected the last write to send regions %v, it sent %v", want, got)
			}
			return nil
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: regions("[3, 1, 2]", 3),
				Check: resource.ComposeAggregateTestCheckFunc(
					sent(3, 1, 2),
					stored(1, 2, 3),
					checkListAttr(monitorAddr, "probe_region_ids", "3", "1", "2"),
				),
			},
			{Config: regions("[3, 1, 2]", 3), PlanOnly: true},
			{
				// A region dropped in the configuration: an update, in the
				// written order.
				Config: regions("[3, 1]", 2),
				Check: resource.ComposeAggregateTestCheckFunc(
					sent(3, 1),
					stored(1, 3),
					checkListAttr(monitorAddr, "probe_region_ids", "3", "1"),
				),
			},
			{Config: regions("[3, 1]", 2), PlanOnly: true},
			{
				// A region added in the dashboard: the plan puts the
				// configuration's set back.
				PreConfig: func() { fake.set("probe_region_ids", []interface{}{1, 2, 3}) },
				Config:    regions("[3, 1]", 2),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(monitorAddr, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					sent(3, 1),
					stored(1, 3),
					checkListAttr(monitorAddr, "probe_region_ids", "3", "1"),
				),
			},
			{
				ResourceName:  monitorAddr,
				ImportState:   true,
				ImportStateId: "mon-uuid",
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					attrs := states[0].Attributes
					if attrs["probe_region_ids.#"] != "2" || attrs["probe_region_ids.0"] != "1" || attrs["probe_region_ids.1"] != "3" {
						return fmt.Errorf("an import must read the API's order [1 3], got %v", attrs)
					}
					return nil
				},
			},
		},
	})
}

// A repeated id is not the same list: the API keeps each target once, so the
// apply still fails as an inconsistent result rather than storing a list the
// server does not hold.
func TestDashboardVisualizationPlan_RepeatedTargetIsNotHidden(t *testing.T) {
	api := newFakeDashboardAPI()
	planTest(t, api.handler())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config:      targetsConfig("hosts", "cpu_usage", idB, idA, idB),
			ExpectError: regexp.MustCompile(`(?s)inconsistent result after apply`),
		}},
	})
}
