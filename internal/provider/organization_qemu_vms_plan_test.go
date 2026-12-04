package provider_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// fivenines_organization_qemu_vms reads GET /api/v1/qemu_vms. The CI
// organisation runs no KVM host, so these plan tests against a fake are the
// coverage: the filters reaching the API, the freshness-gated nulls and the
// tombstone surviving into state, and the fleet collector block.

func organizationQemuVMsHandler(mu *sync.Mutex, got *url.Values, withCollector bool) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		*got = r.URL.Query()
		mu.Unlock()
		if r.URL.Path != "/api/v1/qemu_vms" {
			w.WriteHeader(http.StatusNotFound)
			json.NewEncoder(w).Encode(map[string]string{"error": "unexpected path " + r.URL.Path})
			return
		}
		body := map[string]interface{}{
			"qemu_vms": []map[string]interface{}{
				{
					"id": "cd5a32a7-744c-4071-b0b1-e6ecad6137c0", "host_id": "3cac0e44-0000-4000-8000-000000000001",
					"vm_uuid": "4f8c1a2e-9b3d-4c7a-8e1f-2d6b0a9c3e75", "vm_name": "web-01",
					"status": "shutoff", "state_changed_at": "2026-11-30T03:12:00Z",
					"vcpu_count": 4, "memory_assigned_bytes": 8589934592,
					// Freshness-gated: null once the sample is stale, never zero.
					"cpu_percent": nil, "ram_percent": nil,
					"disk_read_bytes_per_sec": nil, "disk_write_bytes_per_sec": nil,
					"net_rx_bytes_per_sec": nil, "net_tx_bytes_per_sec": nil,
					"metrics_fresh": false, "metrics_sampled_at": "2026-11-30T03:00:00Z",
					"vanished_at": "2026-12-01T00:00:00Z", "vanished": true,
					"last_synced_at": "2026-12-01T00:00:00Z", "stale": false,
					"created_at": "2026-01-01T00:00:00Z", "updated_at": "2026-12-01T00:00:00Z",
				},
				{
					"id": "cd5a32a7-744c-4071-b0b1-e6ecad6137c1", "host_id": "3cac0e44-0000-4000-8000-000000000002",
					"vm_uuid": "4f8c1a2e-9b3d-4c7a-8e1f-2d6b0a9c3e76", "vm_name": "db-01",
					"status": "running", "state_changed_at": nil,
					"vcpu_count": 8, "memory_assigned_bytes": 17179869184,
					"cpu_percent": 42.5, "ram_percent": 88.0,
					"disk_read_bytes_per_sec": 1048576.0, "disk_write_bytes_per_sec": 524288.0,
					"net_rx_bytes_per_sec": 131072.0, "net_tx_bytes_per_sec": 65536.0,
					"metrics_fresh": true, "metrics_sampled_at": "2026-12-04T09:00:00Z",
					"vanished_at": nil, "vanished": false,
					"last_synced_at": "2026-12-04T09:00:00Z", "stale": false,
					"created_at": "2026-01-01T00:00:00Z", "updated_at": "2026-12-04T09:00:00Z",
				},
			},
			"meta": map[string]int{"current_page": 1, "total_pages": 1, "total_count": 2, "per_page": 100},
		}
		if withCollector {
			body["collector"] = map[string]interface{}{"name": "qemu", "enabled_instances": 2, "total_instances": 40}
		}
		json.NewEncoder(w).Encode(body)
	}
}

func TestOrganizationQemuVMsDataSourcePlan_ReadsTheFleet(t *testing.T) {
	var mu sync.Mutex
	var got url.Values
	planTest(t, organizationQemuVMsHandler(&mu, &got, true))

	const ds = "data.fivenines_organization_qemu_vms.test"
	cfg := providerConfig + `
data "fivenines_organization_qemu_vms" "test" {
  host_id       = "3cac0e44-0000-4000-8000-000000000001"
  status        = "shutoff"
  vanished      = true
  stale         = false
  q             = "web"
  updated_since = "2026-01-01T00:00:00Z"
}`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check: resource.ComposeAggregateTestCheckFunc(
					// The filters round-trip into state...
					resource.TestCheckResourceAttr(ds, "host_id", "3cac0e44-0000-4000-8000-000000000001"),
					resource.TestCheckResourceAttr(ds, "status", "shutoff"),
					resource.TestCheckResourceAttr(ds, "vanished", "true"),
					resource.TestCheckResourceAttr(ds, "stale", "false"),
					// ...and the rows map, nulls kept null.
					resource.TestCheckResourceAttr(ds, "organization_qemu_vms.#", "2"),
					resource.TestCheckResourceAttr(ds, "organization_qemu_vms.0.vm_name", "web-01"),
					resource.TestCheckResourceAttr(ds, "organization_qemu_vms.0.vanished", "true"),
					resource.TestCheckResourceAttr(ds, "organization_qemu_vms.0.vanished_at", "2026-12-01T00:00:00Z"),
					resource.TestCheckResourceAttr(ds, "organization_qemu_vms.0.memory_assigned_bytes", "8589934592"),
					resource.TestCheckNoResourceAttr(ds, "organization_qemu_vms.0.cpu_percent"),
					resource.TestCheckResourceAttr(ds, "organization_qemu_vms.0.metrics_fresh", "false"),
					resource.TestCheckResourceAttr(ds, "organization_qemu_vms.1.cpu_percent", "42.5"),
					resource.TestCheckNoResourceAttr(ds, "organization_qemu_vms.1.vanished_at"),
					resource.TestCheckResourceAttr(ds, "collector.name", "qemu"),
					resource.TestCheckResourceAttr(ds, "collector.enabled_instances", "2"),
					resource.TestCheckResourceAttr(ds, "collector.total_instances", "40"),
					func(*terraform.State) error {
						mu.Lock()
						defer mu.Unlock()
						want := map[string]string{
							"host_id": "3cac0e44-0000-4000-8000-000000000001", "status": "shutoff",
							"vanished": "true", "stale": "false", "q": "web",
							"updated_since": "2026-01-01T00:00:00Z",
						}
						for k, v := range want {
							if got.Get(k) != v {
								return fmt.Errorf("expected %s=%s on the request, got %v", k, v, got)
							}
						}
						// The data source reads every page and leaves the order to
						// the server's default, like every other inventory.
						for _, k := range []string{"order", "direction"} {
							if got.Has(k) {
								return fmt.Errorf("did not expect %s on the request, got %v", k, got)
							}
						}
						return nil
					},
				),
			},
			{Config: cfg, PlanOnly: true},
		},
	})
}

// Omitting `vanished` is the endpoint's default and the reason a sync can see a
// removal here at all, so an unset filter must not be sent as `false`.
func TestOrganizationQemuVMsDataSourcePlan_UnsetFiltersStayOffTheRequest(t *testing.T) {
	var mu sync.Mutex
	var got url.Values
	planTest(t, organizationQemuVMsHandler(&mu, &got, true))

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerConfig + `
data "fivenines_organization_qemu_vms" "all" {}`,
			Check: func(*terraform.State) error {
				mu.Lock()
				defer mu.Unlock()
				for k := range got {
					if k != "page" && k != "per_page" {
						return fmt.Errorf("unset filters must stay off the request, got %v", got)
					}
				}
				return nil
			},
		}},
	})
}

func TestOrganizationQemuVMsDataSourcePlan_RejectsUnknownStatus(t *testing.T) {
	var mu sync.Mutex
	var got url.Values
	planTest(t, organizationQemuVMsHandler(&mu, &got, true))

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerConfig + `
data "fivenines_organization_qemu_vms" "test" {
  status = "stopped"
}`,
			ExpectError: regexp.MustCompile(`(?s)status.*value must be one of`),
		}},
	})
}

// Without the collector block an empty list cannot be told from a fleet where
// nothing is looking, so the read fails instead of guessing.
func TestOrganizationQemuVMsDataSourcePlan_MissingCollectorIsAnError(t *testing.T) {
	var mu sync.Mutex
	var got url.Values
	planTest(t, organizationQemuVMsHandler(&mu, &got, false))

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerConfig + `
data "fivenines_organization_qemu_vms" "all" {}`,
			ExpectError: regexp.MustCompile(`Missing collector block`),
		}},
	})
}
