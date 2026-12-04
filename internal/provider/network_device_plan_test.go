package provider_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// not_polled_reason (and status beside it) change on their own: the polling
// host goes silent, comes back, gets put in maintenance. They sit on a
// RESOURCE, so the contract to hold is that a refresh records the new value
// and the plan stays empty. A Computed value moving under a resource is only
// safe when nothing marks it unknown or compares it to the configuration, and
// only a real plan can show that.

type networkDeviceFake struct {
	mu              sync.Mutex
	created         bool
	status          interface{}
	notPolledReason interface{}
}

func (f *networkDeviceFake) device() map[string]interface{} {
	return map[string]interface{}{
		"id": "6f1c2b9a-0000-4000-8000-000000000001", "name": "core-switch", "ip_address": "10.0.0.2",
		"polling_host_id": nil, "device_type": "other", "polling_interval": 60,
		"snmp_version": "v2c", "snmp_username": nil, "snmp_security_level": nil,
		"snmp_auth_protocol": nil, "snmp_priv_protocol": nil, "maintenance_mode": false,
		"status": f.status, "not_polled_reason": f.notPolledReason,
		"vendor": nil, "model": nil, "sys_name": nil, "last_polled_at": nil,
		"consecutive_failures": 0, "last_error_type": nil, "last_error_message": nil,
		"created_at": "2026-01-01T00:00:00Z", "updated_at": "2026-01-01T00:00:00Z",
	}
}

func (f *networkDeviceFake) set(status, reason interface{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status, f.notPolledReason = status, reason
}

func (f *networkDeviceFake) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/network_devices":
		f.created = true
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]interface{}{"network_device": f.device()})
	case r.Method == http.MethodDelete:
		f.created = false
		w.WriteHeader(http.StatusNoContent)
	case strings.HasPrefix(r.URL.Path, "/api/v1/network_devices/") && f.created:
		w.Header().Set("ETag", `"v1"`)
		json.NewEncoder(w).Encode(map[string]interface{}{"network_device": f.device()})
	default:
		w.WriteHeader(http.StatusNotFound)
		json.NewEncoder(w).Encode(map[string]string{"error": "not found"})
	}
}

func TestNetworkDevicePlan_NotPolledReasonMovesWithoutPlanning(t *testing.T) {
	fake := &networkDeviceFake{status: "unknown", notPolledReason: "unassigned"}
	planTest(t, fake.handle)

	const addr = "fivenines_network_device.test"
	cfg := providerConfig + `
resource "fivenines_network_device" "test" {
  name           = "core-switch"
  ip_address     = "10.0.0.2"
  snmp_version   = "v2c"
  snmp_community = "public"
}`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check:  resource.TestCheckResourceAttr(addr, "not_polled_reason", "unassigned"),
			},
			// The polling host went silent: a new reason, and still no plan.
			{
				PreConfig: func() { fake.set("unknown", "host_not_reporting") },
				Config:    cfg,
				PlanOnly:  true,
			},
			{
				RefreshState: true,
				Check:        resource.TestCheckResourceAttr(addr, "not_polled_reason", "host_not_reporting"),
			},
			// Polling resumed: the reason clears to null, status moves, no plan.
			{
				PreConfig: func() { fake.set("up", nil) },
				Config:    cfg,
				PlanOnly:  true,
			},
			{
				RefreshState: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(addr, "not_polled_reason"),
					resource.TestCheckResourceAttr(addr, "status", "up"),
				),
			},
			{Config: cfg, PlanOnly: true},
		},
	})
}
