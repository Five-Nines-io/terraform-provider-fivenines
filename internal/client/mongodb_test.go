package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The index walks every page with the cluster per_page, forwards only the
// filters that are set, and decodes the derived verdict with its nulls.
func TestListMongodbDeployments_PaginatesAndFilters(t *testing.T) {
	var queries []map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/mongodb_deployments" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		q := map[string]string{}
		for key := range r.URL.Query() {
			q[key] = r.URL.Query().Get(key)
		}
		queries = append(queries, q)
		page := r.URL.Query().Get("page")
		row := map[string]interface{}{
			"id": "dep-" + page, "name": "rs" + page, "kind": "replica_set", "set_name": "rs" + page,
			"configsvr": false, "config_server_set": nil, "version": "7.0.12", "status": "healthy",
			"has_primary": true, "primary_name": "db1:27017", "members_healthy": 3, "members_total": 3,
			"max_lag_s": 0, "max_lag_ms": 250, "stale": false, "reporter_count": 2,
			"fresh_reporter_count": 2, "authoritative_host_id": "host-1",
			"members_written_at": "2026-11-03T12:00:00Z",
			"created_at":         "2026-11-03T12:00:00Z", "updated_at": "2026-11-03T12:00:00Z",
		}
		if page == "2" {
			// A standalone: the three-valued has_primary and the member counts
			// are null, never false or 0.
			row = map[string]interface{}{
				"id": "dep-2", "name": "Standalone (web-1)", "kind": "standalone", "set_name": nil,
				"configsvr": false, "status": "unreachable", "has_primary": nil,
				"members_healthy": nil, "members_total": nil, "stale": false,
				"reporter_count": 1, "fresh_reporter_count": 1,
			}
		}
		json.NewEncoder(w).Encode(map[string]interface{}{
			"mongodb_deployments": []interface{}{row},
			"meta": map[string]interface{}{
				"current_page": mustAtoi(t, page), "total_pages": 2, "total_count": 2, "per_page": 100,
			},
		})
	}))
	defer srv.Close()

	stale := false
	c := NewClient(srv.URL, "key")
	deployments, err := c.ListMongodbDeployments(context.Background(), MongodbDeploymentListOptions{
		Query: "rs", Kind: "replica_set", Stale: &stale, Order: "kind",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(deployments) != 2 {
		t.Fatalf("expected 2 deployments across 2 pages, got %d", len(deployments))
	}
	for _, q := range queries {
		for key, want := range map[string]string{"q": "rs", "kind": "replica_set", "stale": "false", "order": "kind", "per_page": "100"} {
			if q[key] != want {
				t.Errorf("expected %s=%q, got %q", key, want, q[key])
			}
		}
		for _, key := range []string{"updated_since", "direction"} {
			if _, ok := q[key]; ok {
				t.Errorf("expected %s to be omitted", key)
			}
		}
	}

	rs, standalone := deployments[0], deployments[1]
	if rs.HasPrimary == nil || !*rs.HasPrimary || rs.MaxLagMS == nil || *rs.MaxLagMS != 250 {
		t.Errorf("replica set verdict decoded wrong: %+v", rs)
	}
	if standalone.HasPrimary != nil || standalone.MembersTotal != nil || standalone.SetName != nil {
		t.Errorf("a standalone's nulls must stay nil, got %+v", standalone)
	}
	if rs.Members != nil || rs.Reporters != nil {
		t.Errorf("the index omits members and reporters, got %+v", rs)
	}
}

// The show route adds the members and reporters, and keeps a reporter's null
// verdict (members_down_seen, host_id) apart from an empty one.
func TestGetMongodbDeployment_DecodesMembersAndReporters(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/mongodb_deployments/dep-1" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		json.NewEncoder(w).Encode(map[string]interface{}{
			"mongodb_deployment": map[string]interface{}{
				"id": "dep-1", "name": "rs0", "kind": "replica_set", "status": "degraded",
				"members": []interface{}{
					map[string]interface{}{
						"name": "db1:27017", "state_str": "PRIMARY", "health": 1, "lag_s": nil,
						"lag_ms": nil, "priority": 1.5, "votes": 1, "hidden": false, "host_id": "host-1",
					},
					map[string]interface{}{"name": "db2:27017", "state_str": "DOWN", "health": 0, "host_id": nil},
				},
				"reporters": []interface{}{
					map[string]interface{}{
						"host_id": "host-1", "host_name": "db1", "fresh": true, "authoritative": true,
						"reachable": true, "completeness_score": 63, "max_completeness_score": 63,
						"term_seen": 4, "members_down_seen": []string{"db2:27017"},
					},
					map[string]interface{}{
						"host_id": nil, "host_name": nil, "fresh": false, "reachable": false,
						"members_down_seen": nil,
					},
				},
			},
		})
	}))
	defer srv.Close()

	dep, err := NewClient(srv.URL, "key").GetMongodbDeployment(context.Background(), "dep-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(dep.Members) != 2 || dep.Members[0].Priority == nil || *dep.Members[0].Priority != 1.5 {
		t.Fatalf("members decoded wrong: %+v", dep.Members)
	}
	if dep.Members[1].HostID != nil || dep.Members[0].LagS != nil {
		t.Errorf("member nulls must stay nil: %+v", dep.Members)
	}
	if len(dep.Reporters) != 2 {
		t.Fatalf("expected 2 reporters, got %d", len(dep.Reporters))
	}
	if got := dep.Reporters[0].MembersDownSeen; len(got) != 1 || got[0] != "db2:27017" {
		t.Errorf("members_down_seen decoded wrong: %v", got)
	}
	if dep.Reporters[1].MembersDownSeen != nil || dep.Reporters[1].HostID != nil {
		t.Errorf("an out-of-reach reporter's nulls must stay nil: %+v", dep.Reporters[1])
	}
}
