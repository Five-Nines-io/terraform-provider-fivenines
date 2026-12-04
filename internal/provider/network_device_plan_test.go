package provider_test

import (
	"encoding/json"
	"net/http"
	"regexp"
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

// echoingDeviceFake stores what each write sends for the address and the SNMP
// settings and returns it, the way the API stores them as sent, so a test can
// move a device and re-plan. Secrets are never returned. patches counts the
// PATCHes it served.
type echoingDeviceFake struct {
	mu      sync.Mutex
	created bool
	fields  map[string]interface{}
	patches int32
}

func newEchoingDeviceFake() *echoingDeviceFake {
	return &echoingDeviceFake{fields: map[string]interface{}{
		"name": nil, "ip_address": nil, "snmp_version": nil, "snmp_username": nil,
		"snmp_security_level": nil, "snmp_auth_protocol": nil, "snmp_priv_protocol": nil,
		"device_type": "other", "polling_interval": 60,
	}}
}

func (f *echoingDeviceFake) device() map[string]interface{} {
	d := map[string]interface{}{
		"id": "6f1c2b9a-0000-4000-8000-000000000002", "polling_host_id": nil, "maintenance_mode": false,
		"status": "unknown", "not_polled_reason": "unassigned",
		"vendor": nil, "model": nil, "sys_name": nil, "last_polled_at": nil,
		"consecutive_failures": 0, "last_error_type": nil, "last_error_message": nil,
		"created_at": "2026-01-01T00:00:00Z", "updated_at": "2026-01-01T00:00:00Z",
	}
	for k, v := range f.fields {
		d[k] = v
	}
	return d
}

func (f *echoingDeviceFake) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodPost || r.Method == http.MethodPatch {
		var body map[string]map[string]interface{}
		json.NewDecoder(r.Body).Decode(&body)
		for k, v := range body["network_device"] {
			if _, echoed := f.fields[k]; echoed {
				f.fields[k] = v
			}
		}
	}
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/network_devices":
		f.created = true
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]interface{}{"network_device": f.device()})
	case r.Method == http.MethodDelete:
		f.created = false
		w.WriteHeader(http.StatusNoContent)
	case strings.HasPrefix(r.URL.Path, "/api/v1/network_devices/") && f.created:
		if r.Method == http.MethodPatch {
			f.patches++
		}
		w.Header().Set("ETag", `"v1"`)
		json.NewEncoder(w).Encode(map[string]interface{}{"network_device": f.device()})
	default:
		w.WriteHeader(http.StatusNotFound)
		json.NewEncoder(w).Encode(map[string]string{"error": "not found"})
	}
}

func (f *echoingDeviceFake) patchCount() int32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.patches
}

func networkDeviceConfig(body string) string {
	return providerConfig + `
resource "fivenines_network_device" "test" {
  name = "core-switch"
` + body + `
}`
}

// The server's credential re-entry rule on a v2c device: a new address or
// version must carry the stored community, or the update is a 422. Dropping
// the community and moving the address in one apply is refused at plan time,
// with nothing PATCHed. A new spelling of the same address (the server's
// canonical form) and a security level change (v2c presents no level) are no
// move: they apply with the community dropped, which stays stored.
func TestNetworkDevicePlan_DroppedCommunityWithAMoveIsRefused(t *testing.T) {
	fake := newEchoingDeviceFake()
	planTest(t, fake.handle)

	const addr = "fivenines_network_device.test"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: networkDeviceConfig(`
  ip_address     = "sw1.lan"
  snmp_version   = "v2c"
  snmp_community = "public"`),
				Check: resource.TestCheckResourceAttr(addr, "ip_address", "sw1.lan"),
			},
			{
				Config: networkDeviceConfig(`
  ip_address   = "sw2.lan"
  snmp_version = "v2c"`),
				PlanOnly: true,
				ExpectError: regexp.MustCompile(`(?s)Stored credentials must be set again.*changes\s+.ip_address.,` +
					`.*no\s+longer\s+sets\s+.snmp_community.,.*.ip_address.\s+or\s+.snmp_version.\s+must`),
			},
			{
				PreConfig: func() {
					if got := fake.patchCount(); got != 0 {
						t.Errorf("a refused plan must not reach the API, got %d PATCH(es)", got)
					}
				},
				Config: networkDeviceConfig(`
  ip_address   = "SW1.LAN:161"
  snmp_version = "v2c"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "ip_address", "SW1.LAN:161"),
					resource.TestCheckNoResourceAttr(addr, "snmp_community"),
				),
			},
			{
				Config: networkDeviceConfig(`
  ip_address          = "SW1.LAN:161"
  snmp_version        = "v2c"
  snmp_security_level = "auth_priv"`),
				Check: resource.TestCheckResourceAttr(addr, "snmp_security_level", "auth_priv"),
			},
			{
				Config: networkDeviceConfig(`
  ip_address          = "SW1.LAN:161"
  snmp_version        = "v2c"
  snmp_security_level = "auth_priv"`),
				PlanOnly: true,
			},
		},
	})
}

// On a v3 device the rule is per secret: the auth password is in use from
// auth_no_priv up, the privacy password on auth_priv only, and the security
// level is a trigger. Lowering the level to auth_no_priv with both passwords
// dropped asks for the auth password alone; with it set, the privacy
// password (no longer in use) may stay dropped.
func TestNetworkDevicePlan_V3PasswordsFollowTheSecurityLevel(t *testing.T) {
	fake := newEchoingDeviceFake()
	planTest(t, fake.handle)

	const addr = "fivenines_network_device.test"
	v3 := func(level, secrets string) string {
		return networkDeviceConfig(`
  ip_address          = "10.0.0.2"
  snmp_version        = "v3"
  snmp_username       = "monitor"
  snmp_security_level = "` + level + `"` + secrets)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: v3("auth_priv", `
  snmp_auth_password = "auth-secret"
  snmp_priv_password = "priv-secret"`),
				Check: resource.TestCheckResourceAttr(addr, "snmp_security_level", "auth_priv"),
			},
			{
				Config:   v3("auth_no_priv", ""),
				PlanOnly: true,
				ExpectError: regexp.MustCompile(`(?s)changes\s+.snmp_security_level.,.*no\s+longer\s+sets\s+` +
					`.snmp_auth_password.,`),
			},
			{
				Config: v3("auth_no_priv", `
  snmp_auth_password = "auth-secret"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "snmp_security_level", "auth_no_priv"),
					resource.TestCheckNoResourceAttr(addr, "snmp_priv_password"),
				),
			},
			{
				Config: v3("auth_no_priv", `
  snmp_auth_password = "auth-secret"`),
				PlanOnly: true,
			},
		},
	})
}
