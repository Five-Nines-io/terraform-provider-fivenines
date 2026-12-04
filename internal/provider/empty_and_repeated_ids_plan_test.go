package provider_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// #92: an id list the API would read back as a different list. Each used to
// fail the apply as "Provider produced inconsistent result after apply"; the
// plan now refuses it with the reason, before any request.
//   - probe_region_ids = [] on create: the API reads an empty list as none
//     (assign_create_defaults, every active region). On an update it stores
//     it, and a monitor with no region is never checked.
//   - A repeated id: the API holds each region and each panel target once.

var emptyRegionsRefused = regexp.MustCompile(`(?s)Empty List.*probe_region_ids = \[\] does not mean "no\s+region".*On\s+a\s+new\s+monitor,\s+leave\s+probe_region_ids\s+out\s+to\s+check\s+from\s+every\s+active\s+region.*On\s+an\s+existing\s+monitor,\s+name\s+its\s+regions`)

// writesSoFar counts the POST and PATCH bodies the fake has received.
func writesSoFar(f *uptimeFake) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.writes)
}

func TestUptimeMonitorPlan_EmptyProbeRegionIDsIsRefused(t *testing.T) {
	t.Run("on create", func(t *testing.T) {
		fake := newUptimeFake(t)
		planTest(t, fake.handler)
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{{
				Config:      monitorConfig(`  probe_region_ids = []`),
				ExpectError: emptyRegionsRefused,
			}},
		})
		if n := writesSoFar(fake); n != 0 {
			t.Errorf("expected no request, the fake received %d write(s)", n)
		}
	})

	t.Run("on update", func(t *testing.T) {
		fake := newUptimeFake(t)
		planTest(t, fake.handler)
		var before int
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					Config: monitorConfig(`  probe_region_ids   = [2]
  confirmation_count = 1`),
					Check: func(_ *terraform.State) error {
						before = writesSoFar(fake)
						return nil
					},
				},
				{
					Config: monitorConfig(`  probe_region_ids   = []
  confirmation_count = 1`),
					ExpectError: emptyRegionsRefused,
				},
				// Back to a valid configuration, which the post-test destroy reads.
				{
					Config: monitorConfig(`  probe_region_ids   = [2]
  confirmation_count = 1`),
					PlanOnly: true,
				},
			},
		})
		if n := writesSoFar(fake) - before; n != 0 {
			t.Errorf("expected no request after the refusal, the fake received %d write(s)", n)
		}
	})

	// Unknown at plan time, the list is not refused then; Terraform validates
	// the configuration again during the apply with it known, and refuses it
	// there, before any request.
	t.Run("a list known only at apply is refused before any request", func(t *testing.T) {
		fake := newUptimeFake(t)
		planTest(t, fake.handler)
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{{
				Config: monitorConfig(`  probe_region_ids = terraform_data.regions.output`) + `

resource "terraform_data" "regions" {
  input = []
}`,
				ExpectError: emptyRegionsRefused,
			}},
		})
		if n := writesSoFar(fake); n != 0 {
			t.Errorf("expected no request, the fake received %d write(s)", n)
		}
	})
}

// The supported way to check from every region: leave the attribute out. The
// create sends no list, the server's regions land in state, and the next plan
// is empty.
func TestUptimeMonitorPlan_OmittedProbeRegionIDsAreEveryRegion(t *testing.T) {
	fake := newUptimeFake(t)
	planTest(t, fake.handler)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: monitorConfig(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkListAttr(monitorAddr, "probe_region_ids", "1", "2", "3"),
					func(_ *terraform.State) error {
						fake.mu.Lock()
						defer fake.mu.Unlock()
						if v, sent := fake.writes[0]["probe_region_ids"]; sent {
							return fmt.Errorf("expected the create to send no probe_region_ids, it sent %v", v)
						}
						return nil
					},
				),
			},
			{
				Config: monitorConfig(""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestUptimeMonitorPlan_RepeatedProbeRegionIsRefused(t *testing.T) {
	t.Run("in the configuration", func(t *testing.T) {
		fake := newUptimeFake(t)
		planTest(t, fake.handler)
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{{
				Config: monitorConfig(`  probe_region_ids   = [1, 2, 1]
  confirmation_count = 1`),
				ExpectError: regexp.MustCompile(`(?s)Duplicate List Value.*probe_region_ids names 1 more than\s+once.*inconsistent\s+result.*Remove the repeated id`),
			}},
		})
		if n := writesSoFar(fake); n != 0 {
			t.Errorf("expected no request, the fake received %d write(s)", n)
		}
	})

	// An unknown list never errors at plan time: a list from another resource
	// with distinct ids plans and applies in its written order.
	t.Run("a list known only at apply plans and applies", func(t *testing.T) {
		fake := newUptimeFake(t)
		planTest(t, fake.handler)
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{{
				Config: monitorConfig(`  probe_region_ids   = terraform_data.regions.output
  confirmation_count = 1`) + `

resource "terraform_data" "regions" {
  input = [3, 1]
}`,
				Check: checkListAttr(monitorAddr, "probe_region_ids", "3", "1"),
			}},
		})
	})
}

// Every visualization target kind refuses a repeated id at plan time: the API
// resolves `ids.uniq` (Api::V1::PanelInput), so it would hold the id once and
// the apply would fail as an inconsistent result.
func TestDashboardVisualizationPlan_RepeatedTargetIsRefused(t *testing.T) {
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
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config:      targetsConfig(k.kind, k.metric, idB, idA, idB),
					ExpectError: regexp.MustCompile(fmt.Sprintf(`(?s)Duplicate List Value.*targets\.%s names\s+%q\s+more\s+than\s+once`, k.kind, idB)),
				}},
			})
			api.mu.Lock()
			defer api.mu.Unlock()
			if api.lastPanelWrite != nil {
				t.Errorf("expected no panel write, the fake received %v", api.lastPanelWrite)
			}
		})
	}
}
