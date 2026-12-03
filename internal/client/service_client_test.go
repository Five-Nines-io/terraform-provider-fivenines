package client

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func serviceBody() map[string]interface{} {
	return map[string]interface{}{
		"id": "0f2f1e9e-5b3a-4f6e-9a6a-2f0c2b7a1d44", "name": "Checkout", "description": nil,
		"position": 3, "host_group_id": 7,
		"host_ids": []string{"h1"}, "uptime_monitor_ids": []string{}, "task_ids": []string{},
		"network_device_ids": []string{},
		"created_at":         "2026-01-01T00:00:00Z", "updated_at": "2026-01-02T00:00:00Z",
	}
}

// A member list is a pointer: nil omits the key (leave the membership alone),
// a pointer to an empty slice sends the `[]` that empties it. Description has
// no omitempty, so nil sends the null that clears it.
func TestServiceInput_MemberListsAndDescriptionOnTheWire(t *testing.T) {
	empty := []string{}
	hosts := []string{"h1"}
	raw, err := json.Marshal(ServiceInput{Name: "Checkout", HostIDs: &hosts, TaskIDs: &empty})
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"name": `"Checkout"`, "description": "null", "host_ids": `["h1"]`, "task_ids": "[]",
	}
	for k, v := range want {
		if string(body[k]) != v {
			t.Errorf("%s: expected %s, got %s", k, v, body[k])
		}
	}
	for _, k := range []string{"uptime_monitor_ids", "network_device_ids"} {
		if _, present := body[k]; present {
			t.Errorf("%s is unset and must be omitted, got %s", k, body[k])
		}
	}
	if _, present := body["position"]; present {
		t.Error("position is deprecated and never sent")
	}
}

func TestClient_ServiceCRUD(t *testing.T) {
	var gotMethod, gotPath, gotIfMatch string
	var gotBody map[string]map[string]interface{}
	_, c := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath, gotIfMatch = r.Method, r.URL.Path, r.Header.Get("If-Match")
		gotBody = nil
		if r.Body != nil {
			json.NewDecoder(r.Body).Decode(&gotBody)
		}
		switch r.Method {
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
			return
		case http.MethodPost:
			w.WriteHeader(http.StatusCreated)
		}
		w.Header().Set("ETag", `"w1.s1"`)
		json.NewEncoder(w).Encode(map[string]interface{}{"service": serviceBody()})
	})
	ctx := context.Background()
	id := "0f2f1e9e-5b3a-4f6e-9a6a-2f0c2b7a1d44"

	svc, err := c.CreateService(ctx, ServiceInput{Name: "Checkout"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if gotMethod != http.MethodPost || gotPath != "/api/v1/services" || gotBody["service"]["name"] != "Checkout" {
		t.Errorf("create sent %s %s %v", gotMethod, gotPath, gotBody)
	}
	if svc.ID != id || svc.HostGroupID == nil || *svc.HostGroupID != 7 || len(svc.HostIDs) != 1 || svc.TaskIDs == nil {
		t.Errorf("create decoded %+v", svc)
	}

	_, etag, err := c.GetService(ctx, id)
	if err != nil || etag != `"w1.s1"` || gotPath != "/api/v1/services/"+id {
		t.Errorf("get: path %s etag %q err %v", gotPath, etag, err)
	}

	if _, err := c.UpdateService(ctx, id, etag, ServiceInput{Name: "Checkout"}); err != nil {
		t.Fatalf("update: %v", err)
	}
	if gotMethod != http.MethodPatch || gotIfMatch != `"w1.s1"` {
		t.Errorf("update sent %s with If-Match %q", gotMethod, gotIfMatch)
	}

	if err := c.DeleteService(ctx, id); err != nil || gotMethod != http.MethodDelete {
		t.Errorf("delete: %s err %v", gotMethod, err)
	}
}

func TestClient_ListServicesForwardsFiltersAndPages(t *testing.T) {
	var queries []string
	_, c := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		page := r.URL.Query().Get("page")
		rows := []interface{}{serviceBody()}
		json.NewEncoder(w).Encode(map[string]interface{}{"services": rows, "meta": map[string]int{
			"current_page": map[string]int{"1": 1, "2": 2}[page], "total_pages": 2, "total_count": 2, "per_page": 1,
		}})
	})

	services, err := c.ListServices(context.Background(), &ListServicesOptions{Query: "check", Order: "name"})
	if err != nil {
		t.Fatal(err)
	}
	if len(services) != 2 || len(queries) != 2 {
		t.Fatalf("expected two pages of one service, got %d services over %d requests", len(services), len(queries))
	}
	for _, want := range []string{"q=check", "order=name", "per_page=100"} {
		if !strings.Contains(queries[0], want) {
			t.Errorf("first request %q lacks %q", queries[0], want)
		}
	}
	for _, unwanted := range []string{"updated_since", "direction"} {
		if strings.Contains(queries[0], unwanted) {
			t.Errorf("an unset filter reached the query: %q", queries[0])
		}
	}
}
