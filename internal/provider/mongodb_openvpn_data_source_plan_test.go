package provider_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

// The #68 data sources against real Terraform: filters that reach the wire and
// survive into state, OneOf validators that fail the plan instead of a 400 at
// apply, and the nulls each contract makes load-bearing (has_primary,
// members_down_seen, an OpenVPN client's "" versus null).

const mongodbDeploymentID = "3cac0e44-0000-4000-8000-00000000d001"

func mongodbDeploymentRowBody() map[string]interface{} {
	return map[string]interface{}{
		"id": mongodbDeploymentID, "name": "rs0", "kind": "replica_set", "set_name": "rs0",
		"configsvr": false, "config_server_set": nil, "version": "7.0.12", "status": "degraded",
		"has_primary": true, "primary_name": "db1:27017", "members_healthy": 2, "members_total": 3,
		"max_lag_s": 0, "max_lag_ms": 250, "stale": false, "reporter_count": 2,
		// Distinct from reporter_count, so a swapped mapping shows.
		"fresh_reporter_count": 1, "authoritative_host_id": "3cac0e44-0000-4000-8000-0000000000a1",
		"members_written_at": "2026-11-03T12:00:00Z",
		"created_at":         "2026-11-03T12:00:00Z", "updated_at": "2026-11-03T12:00:00Z",
	}
}

func TestMongodbDeploymentsPlan_FiltersRoundTripAndNullsSurvive(t *testing.T) {
	var mu sync.Mutex
	var listQuery url.Values
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/mongodb_deployments":
			mu.Lock()
			listQuery = r.URL.Query()
			mu.Unlock()
			standalone := map[string]interface{}{
				"id": "3cac0e44-0000-4000-8000-00000000d002", "name": "Standalone (web-1)",
				"kind": "standalone", "set_name": nil, "configsvr": false, "status": "unreachable",
				// A standalone has no primary concept: null, never false.
				"has_primary": nil, "members_healthy": nil, "members_total": nil, "stale": false,
				"reporter_count": 1, "fresh_reporter_count": 1, "authoritative_host_id": nil,
			}
			json.NewEncoder(w).Encode(map[string]interface{}{
				"mongodb_deployments": []map[string]interface{}{mongodbDeploymentRowBody(), standalone},
				"meta":                map[string]int{"current_page": 1, "total_pages": 1, "total_count": 2, "per_page": 100},
			})
		case "/api/v1/mongodb_deployments/" + mongodbDeploymentID:
			body := mongodbDeploymentRowBody()
			body["members"] = []map[string]interface{}{
				// The primary has no raw lag (null) but an effective lag of 0.
				{"name": "db1:27017", "state_str": "PRIMARY", "health": 1, "lag_s": nil, "lag_ms": nil,
					"effective_lag_s": 0, "effective_lag_ms": 0, "ping_ms": nil, "uptime_s": 86400,
					"priority": 1.5, "votes": 1, "hidden": false, "arbiter_only": false,
					"secondary_delay_s": 0, "host_id": "3cac0e44-0000-4000-8000-0000000000a1",
					"last_synced_at": "2026-11-03T12:00:00Z"},
				{"name": "db3:27017", "state_str": "DOWN", "health": 0, "host_id": nil},
			}
			body["reporters"] = []map[string]interface{}{
				{"host_id": "3cac0e44-0000-4000-8000-0000000000a1", "host_name": "db1", "fresh": true,
					"authoritative": true, "reachable": true, "server_status_ok": true, "repl_status_ok": true,
					"repl_config_ok": true, "oplog_ok": true, "in_majority": false, "sees_primary": true,
					"completeness_score": 63, "max_completeness_score": 63, "member_name": "db1:27017",
					"my_state_str": "PRIMARY", "primary_seen": "db1:27017", "term_seen": 4,
					"members_total_seen": 3, "members_healthy_seen": 2, "members_down_seen": []string{"db3:27017"}},
				// Out of the token's reach, and no verdict: every null stays one.
				{"host_id": nil, "host_name": nil, "fresh": false, "authoritative": false, "reachable": false,
					"completeness_score": 0, "max_completeness_score": 63, "members_down_seen": nil,
					"last_error": nil},
			}
			json.NewEncoder(w).Encode(map[string]interface{}{"mongodb_deployment": body})
		default:
			t.Errorf("unexpected request path: %s", r.URL.Path)
		}
	})

	config := providerConfig + `
data "fivenines_mongodb_deployments" "test" {
  query         = "rs"
  updated_since = "2026-11-01T00:00:00Z"
  kind          = "replica_set"
  stale         = false
  order         = "kind"
  direction     = "desc"
}

data "fivenines_mongodb_deployment" "test" {
  id = "` + mongodbDeploymentID + `"
}`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: config,
			Check: resource.ComposeAggregateTestCheckFunc(
				func(*terraform.State) error {
					mu.Lock()
					defer mu.Unlock()
					for key, want := range map[string]string{
						"q": "rs", "updated_since": "2026-11-01T00:00:00Z", "kind": "replica_set",
						"stale": "false", "order": "kind", "direction": "desc",
					} {
						if got := listQuery.Get(key); got != want {
							t.Errorf("expected %s=%q on the wire, got %q", key, want, got)
						}
					}
					return nil
				},
				resource.TestCheckResourceAttr("data.fivenines_mongodb_deployments.test", "kind", "replica_set"),
				resource.TestCheckResourceAttr("data.fivenines_mongodb_deployments.test", "mongodb_deployments.#", "2"),
				resource.TestCheckResourceAttr("data.fivenines_mongodb_deployments.test", "mongodb_deployments.0.has_primary", "true"),
				resource.TestCheckResourceAttr("data.fivenines_mongodb_deployments.test", "mongodb_deployments.0.max_lag_ms", "250"),
				resource.TestCheckNoResourceAttr("data.fivenines_mongodb_deployments.test", "mongodb_deployments.1.has_primary"),
				resource.TestCheckNoResourceAttr("data.fivenines_mongodb_deployments.test", "mongodb_deployments.1.members_total"),
				resource.TestCheckResourceAttr("data.fivenines_mongodb_deployments.test", "updated_since", "2026-11-01T00:00:00Z"),
				resource.TestCheckResourceAttr("data.fivenines_mongodb_deployments.test", "mongodb_deployments.0.primary_name", "db1:27017"),
				resource.TestCheckResourceAttr("data.fivenines_mongodb_deployments.test", "mongodb_deployments.0.reporter_count", "2"),
				resource.TestCheckResourceAttr("data.fivenines_mongodb_deployments.test", "mongodb_deployments.0.fresh_reporter_count", "1"),
				resource.TestCheckResourceAttr("data.fivenines_mongodb_deployments.test", "mongodb_deployments.0.authoritative_host_id", "3cac0e44-0000-4000-8000-0000000000a1"),
				resource.TestCheckResourceAttr("data.fivenines_mongodb_deployment.test", "status", "degraded"),
				resource.TestCheckResourceAttr("data.fivenines_mongodb_deployment.test", "members.#", "2"),
				resource.TestCheckResourceAttr("data.fivenines_mongodb_deployment.test", "members.0.priority", "1.5"),
				resource.TestCheckNoResourceAttr("data.fivenines_mongodb_deployment.test", "members.1.host_id"),
				resource.TestCheckNoResourceAttr("data.fivenines_mongodb_deployment.test", "members.0.lag_ms"),
				resource.TestCheckResourceAttr("data.fivenines_mongodb_deployment.test", "members.0.effective_lag_ms", "0"),
				resource.TestCheckResourceAttr("data.fivenines_mongodb_deployment.test", "reporters.0.in_majority", "false"),
				resource.TestCheckResourceAttr("data.fivenines_mongodb_deployment.test", "reporters.0.sees_primary", "true"),
				resource.TestCheckResourceAttr("data.fivenines_mongodb_deployment.test", "reporters.0.members_down_seen.0", "db3:27017"),
				resource.TestCheckNoResourceAttr("data.fivenines_mongodb_deployment.test", "reporters.1.host_id"),
			),
			// No verdict is null, not an empty list. TestCheckNoResourceAttr
			// cannot tell them apart (it accepts a ".#" of "0"), so this reads
			// the state value itself.
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue("data.fivenines_mongodb_deployment.test",
					tfjsonpath.New("reporters").AtSliceIndex(1).AtMapKey("members_down_seen"), knownvalue.Null()),
				statecheck.ExpectKnownValue("data.fivenines_mongodb_deployment.test",
					tfjsonpath.New("reporters").AtSliceIndex(0).AtMapKey("members_down_seen"),
					knownvalue.ListExact([]knownvalue.Check{knownvalue.StringExact("db3:27017")})),
			},
		}, {
			// A data source must read the same way twice: no perpetual diff.
			Config:   config,
			PlanOnly: true,
		}},
	})
}

func TestMongodbDeploymentsPlan_RejectsUnknownKindAndOrder(t *testing.T) {
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("the API must not be called for a config that fails validation")
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerConfig + `
data "fivenines_mongodb_deployments" "test" {
  kind = "sharded"
}`,
			ExpectError: regexp.MustCompile(`(?s)Attribute kind value must be one of.*"replica_set"`),
		}, {
			// The verdict is a fold with no SQL twin: neither sortable nor
			// filterable.
			Config: providerConfig + `
data "fivenines_mongodb_deployments" "test" {
  order = "status"
}`,
			ExpectError: regexp.MustCompile(`(?s)Attribute order value must be one of.*"set_name"`),
		}},
	})
}

func openvpnPlanHandler(t *testing.T, queries map[string]url.Values, mu *sync.Mutex) func(http.ResponseWriter, *http.Request) {
	collector := map[string]interface{}{"name": "openvpn", "enabled": true, "supported": true, "pending": false}
	meta := map[string]int{"current_page": 1, "total_pages": 1, "total_count": 1, "per_page": 100}
	return func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		queries[r.URL.Path] = r.URL.Query()
		mu.Unlock()
		switch r.URL.Path {
		case "/api/v1/instances/" + inventoryInstanceID + "/openvpn_instances":
			json.NewEncoder(w).Encode(map[string]interface{}{
				"openvpn_instances": []map[string]interface{}{{
					"id": 9134, "host_id": inventoryInstanceID, "name": "office",
					"socket": "/run/openvpn-server/office.sock", "mode": "server", "server": true,
					"client": false, "version": "OpenVPN 2.6.14", "reachable": false,
					"last_error_message": "closed by the daemon before the greeting",
					// Never read successfully: null, never 0.
					"clients_connected": nil, "status_updated_at": nil, "state_name": nil,
					"tunnel_connected": nil, "stale": false,
					"created_at": "2026-09-12T12:00:00Z", "updated_at": "2026-09-12T12:00:00Z",
				}},
				"collector": collector, "meta": meta,
			})
		case "/api/v1/instances/" + inventoryInstanceID + "/openvpn_clients":
			json.NewEncoder(w).Encode(map[string]interface{}{
				"openvpn_clients": []map[string]interface{}{{
					"id": 7721, "host_id": inventoryInstanceID, "socket": "/run/openvpn-server/office.sock",
					"instance_name": "office", "common_name": "site-lyon", "identity_source": "cn",
					"certificate_auth": true, "qualified_name": "office/site-lyon", "connected": true,
					"connected_since": "2026-09-11T12:00:00Z", "connected_seconds": 86400.5,
					"disconnected_at": nil, "disconnected_seconds": nil,
					"real_address": "203.0.113.5:51820", "virtual_address": "10.8.0.6",
					// "" is the daemon's UNDEF, null a missing column: kept apart.
					"username": "", "cipher": nil, "sessions": 2,
					"bytes_received": 2234, "bytes_sent": nil, "stale": false,
					"created_at": "2026-09-11T12:00:00Z", "updated_at": "2026-09-12T12:00:00Z",
				}},
				"collector": collector, "meta": meta,
			})
		default:
			t.Errorf("unexpected request path: %s", r.URL.Path)
		}
	}
}

const inventoryInstanceID = "3cac0e44-0000-4000-8000-000000000001"

func TestOpenvpnInventoryPlan_FiltersRoundTripAndEmptyIsNotNull(t *testing.T) {
	var mu sync.Mutex
	queries := map[string]url.Values{}
	planTest(t, openvpnPlanHandler(t, queries, &mu))

	config := providerConfig + `
data "fivenines_openvpn_instances" "test" {
  instance_id = "` + inventoryInstanceID + `"
  mode        = "server"
  reachable   = false
  q           = "office"
}

data "fivenines_openvpn_clients" "test" {
  instance_id     = "` + inventoryInstanceID + `"
  connected       = true
  socket          = "/run/openvpn-server/office.sock"
  identity_source = "cn"
  instance        = "office"
}`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: config,
			Check: resource.ComposeAggregateTestCheckFunc(
				func(*terraform.State) error {
					mu.Lock()
					defer mu.Unlock()
					for path, want := range map[string]map[string]string{
						"/api/v1/instances/" + inventoryInstanceID + "/openvpn_instances": {"mode": "server", "reachable": "false", "q": "office"},
						"/api/v1/instances/" + inventoryInstanceID + "/openvpn_clients": {
							"connected": "true", "socket": "/run/openvpn-server/office.sock",
							"identity_source": "cn", "instance": "office",
						},
					} {
						for key, value := range want {
							if got := queries[path].Get(key); got != value {
								t.Errorf("%s: expected %s=%q on the wire, got %q", path, key, value, got)
							}
						}
					}
					return nil
				},
				resource.TestCheckResourceAttr("data.fivenines_openvpn_instances.test", "openvpn_instances.0.socket", "/run/openvpn-server/office.sock"),
				resource.TestCheckResourceAttr("data.fivenines_openvpn_instances.test", "openvpn_instances.0.reachable", "false"),
				resource.TestCheckNoResourceAttr("data.fivenines_openvpn_instances.test", "openvpn_instances.0.clients_connected"),
				resource.TestCheckNoResourceAttr("data.fivenines_openvpn_instances.test", "openvpn_instances.0.tunnel_connected"),
				resource.TestCheckResourceAttr("data.fivenines_openvpn_instances.test", "collector.enabled", "true"),
				resource.TestCheckResourceAttr("data.fivenines_openvpn_clients.test", "connected", "true"),
				resource.TestCheckResourceAttr("data.fivenines_openvpn_clients.test", "openvpn_clients.0.username", ""),
				resource.TestCheckNoResourceAttr("data.fivenines_openvpn_clients.test", "openvpn_clients.0.cipher"),
				resource.TestCheckResourceAttr("data.fivenines_openvpn_clients.test", "openvpn_clients.0.connected_seconds", "86400.5"),
				resource.TestCheckResourceAttr("data.fivenines_openvpn_clients.test", "openvpn_clients.0.sessions", "2"),
				resource.TestCheckNoResourceAttr("data.fivenines_openvpn_clients.test", "openvpn_clients.0.bytes_sent"),
			),
		}, {
			Config:   config,
			PlanOnly: true,
		}},
	})
}

func TestOpenvpnInventoryPlan_RejectsUnknownEnumsAtPlanTime(t *testing.T) {
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("the API must not be called for a config that fails validation")
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerConfig + `
data "fivenines_openvpn_instances" "test" {
  instance_id = "` + inventoryInstanceID + `"
  mode        = "p2p"
}`,
			ExpectError: regexp.MustCompile(`(?s)Attribute mode value must be one of.*"client"`),
		}, {
			Config: providerConfig + `
data "fivenines_openvpn_clients" "test" {
  instance_id     = "` + inventoryInstanceID + `"
  identity_source = "certificate"
}`,
			ExpectError: regexp.MustCompile(`(?s)Attribute identity_source value must be one of.*"user"`),
		}},
	})
}

// The published examples are documentation, and one that errors on real data
// is worse than none: Terraform refuses to compare or interpolate a null, and
// a `for` expression building a map fails on a duplicate key. The four #68
// example files are replayed VERBATIM (read from disk) against data carrying
// exactly those hazards: a standalone's null has_primary and member counts,
// a member with no lag, an out-of-reach reporter, two OpenVPN clients sharing
// a qualified name, a daemon with a null error message.
func TestMongodbOpenvpnPlan_DocExamplesSurviveTheirNulls(t *testing.T) {
	instance := instanceHandler(t)
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		collector := map[string]interface{}{"name": "openvpn", "enabled": true, "supported": true, "pending": false}
		meta := map[string]int{"current_page": 1, "total_pages": 1, "total_count": 2, "per_page": 100}
		switch {
		case r.URL.Path == "/api/v1/mongodb_deployments":
			rows := []map[string]interface{}{mongodbDeploymentRowBody()}
			if r.URL.Query().Get("kind") != "replica_set" {
				rows = append(rows, map[string]interface{}{
					"id": "3cac0e44-0000-4000-8000-00000000d002", "name": "Standalone (web-1)",
					"kind": "standalone", "set_name": nil, "configsvr": false, "status": "unreachable",
					"has_primary": nil, "members_healthy": nil, "members_total": nil, "stale": false,
					"reporter_count": 1, "fresh_reporter_count": 1,
				})
			}
			json.NewEncoder(w).Encode(map[string]interface{}{"mongodb_deployments": rows, "meta": meta})
		case r.URL.Path == "/api/v1/mongodb_deployments/"+mongodbDeploymentID:
			body := mongodbDeploymentRowBody()
			body["members"] = []map[string]interface{}{
				{"name": "db1:27017", "state_str": "PRIMARY", "health": 1, "effective_lag_ms": 0},
				// An arbiter: MongoDB gives no lag, and no health verdict yet.
				{"name": "db3:27017", "state_str": "ARBITER", "health": nil, "effective_lag_ms": nil},
			}
			body["reporters"] = []map[string]interface{}{
				{"host_id": nil, "host_name": nil, "member_name": nil, "fresh": true, "in_majority": false,
					"completeness_score": 32, "max_completeness_score": 63},
			}
			json.NewEncoder(w).Encode(map[string]interface{}{"mongodb_deployment": body})
		case strings.HasSuffix(r.URL.Path, "/openvpn_instances"):
			json.NewEncoder(w).Encode(map[string]interface{}{
				"openvpn_instances": []map[string]interface{}{{
					"id": 1, "host_id": "instance-uuid", "name": "office", "socket": "/run/openvpn-server/office.sock",
					"mode": nil, "server": false, "client": false, "reachable": false,
					"last_error_message": nil, "stale": true,
				}},
				"collector": collector, "meta": meta,
			})
		case strings.HasSuffix(r.URL.Path, "/openvpn_clients"):
			client := func(id int, source string) map[string]interface{} {
				return map[string]interface{}{
					"id": id, "host_id": "instance-uuid", "socket": "/run/openvpn-server/office.sock",
					"instance_name": "office", "common_name": "site-lyon", "identity_source": source,
					"qualified_name": "office/site-lyon", "connected": false, "disconnected_at": nil,
				}
			}
			json.NewEncoder(w).Encode(map[string]interface{}{
				"openvpn_clients": []map[string]interface{}{client(1, "cn"), client(2, "user")},
				"collector":       collector, "meta": meta,
			})
		default:
			instance(w, r)
		}
	})

	config := providerConfig + `
resource "fivenines_instance" "vpn" {
  display_name = "vpn-01"
}
`
	for _, name := range []string{
		"fivenines_mongodb_deployments", "fivenines_mongodb_deployment",
		"fivenines_openvpn_instances", "fivenines_openvpn_clients",
	} {
		src, err := os.ReadFile(filepath.Join("..", "..", "examples", "data-sources", name, "data-source.tf"))
		if err != nil {
			t.Fatal(err)
		}
		config += "\n" + string(src)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: config,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.fivenines_mongodb_deployment.rs0", "id", mongodbDeploymentID),
				resource.TestCheckResourceAttr("data.fivenines_openvpn_clients.dropped", "openvpn_clients.#", "2"),
			),
		}},
	})
}
