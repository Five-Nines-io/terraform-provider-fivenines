package sweep

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
)

var now = time.Date(2026, 12, 3, 4, 0, 0, 0, time.UTC)

func ago(d time.Duration) string { return now.Add(-d).Format(time.RFC3339) }

// fakeAPI serves one page of each index the sweeper lists and records every
// DELETE it receives. deleteStatus overrides the answer for a given path.
type fakeAPI struct {
	t            *testing.T
	indexes      map[string][]map[string]any
	deleteStatus map[string]int
	listStatus   map[string]int

	mu      sync.Mutex
	deletes []string
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		key := strings.TrimPrefix(r.URL.Path, "/api/v1/")
		if status, ok := f.listStatus[key]; ok {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":"boom"}`))
			return
		}
		rows, ok := f.indexes[key]
		if !ok {
			rows = []map[string]any{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			key:    rows,
			"meta": map[string]int{"current_page": 1, "total_pages": 1, "total_count": len(rows), "per_page": 100},
		})
	case http.MethodDelete:
		f.mu.Lock()
		f.deletes = append(f.deletes, r.URL.Path)
		f.mu.Unlock()
		if status, ok := f.deleteStatus[r.URL.Path]; ok {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":"nope"}`))
			return
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/v1/instances/"), strings.HasPrefix(r.URL.Path, "/api/v1/network_devices/"):
			w.WriteHeader(http.StatusAccepted)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	default:
		f.t.Errorf("unexpected %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func newFake(t *testing.T) (*fakeAPI, *client.Client) {
	t.Helper()
	f := &fakeAPI{t: t, indexes: map[string][]map[string]any{}, deleteStatus: map[string]int{}, listStatus: map[string]int{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, client.NewClient(srv.URL, "test-key")
}

func paths(items []Item) []string {
	out := make([]string, 0, len(items))
	for _, i := range items {
		out = append(out, i.Type+"/"+i.ID)
	}
	sort.Strings(out)
	return out
}

func TestSweep_deletesOnlyOldTfAccResources(t *testing.T) {
	f, c := newFake(t)
	f.indexes["uptime_monitors"] = []map[string]any{
		{"id": "m-old", "name": "tf-acc-monitor-123", "created_at": ago(2 * time.Hour)},
		{"id": "m-young", "name": "tf-acc-monitor-456", "created_at": ago(10 * time.Minute)},
		{"id": "m-prod", "name": "api.example.com", "created_at": ago(48 * time.Hour)},
		// The prefix is anchored: a name merely containing it is not ours.
		{"id": "m-infix", "name": "keep-tf-acc-monitor", "created_at": ago(48 * time.Hour)},
		// Nor is a name that only resembles it.
		{"id": "m-near", "name": "tf-acc", "created_at": ago(48 * time.Hour)},
		{"id": "m-case", "name": "TF-ACC-monitor", "created_at": ago(48 * time.Hour)},
	}
	f.indexes["instances"] = []map[string]any{
		{"id": "h-old", "display_name": "tf-acc-instance-1", "created_at": ago(3 * time.Hour)},
		{"id": "h-real", "display_name": "db-1", "hostname": "tf-acc-lookalike", "created_at": ago(3 * time.Hour)},
	}
	f.indexes["status_pages"] = []map[string]any{
		{"id": 7, "name": "tf-acc-page-1", "created_at": ago(time.Hour)},
	}
	f.indexes["host_groups"] = []map[string]any{
		{"id": 9, "name": "tf-acc-group-1", "created_at": "2026-12-01T00:00:00.000Z"},
	}

	res := Sweep(context.Background(), c, now, false)

	if len(res.Errors) != 0 {
		t.Fatalf("unexpected errors: %v", res.Errors)
	}
	want := []string{
		"fivenines_host_group/9",
		"fivenines_instance/h-old",
		"fivenines_status_page/7",
		"fivenines_uptime_monitor/m-old",
	}
	if got := paths(res.Deleted); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("deleted %v, want %v", got, want)
	}
	if got := paths(res.TooYoung); strings.Join(got, ",") != "fivenines_uptime_monitor/m-young" {
		t.Errorf("too young %v", got)
	}

	// The DELETEs on the wire are exactly the four above, referencing types
	// before referenced ones: the page before the monitor, the host before its group.
	wantWire := []string{
		"/api/v1/status_pages/7",
		"/api/v1/uptime_monitors/m-old",
		"/api/v1/instances/h-old",
		"/api/v1/host_groups/9",
	}
	if strings.Join(f.deletes, ",") != strings.Join(wantWire, ",") {
		t.Errorf("DELETEs %v, want %v", f.deletes, wantWire)
	}
}

func TestSweep_dryRunDeletesNothing(t *testing.T) {
	f, c := newFake(t)
	f.indexes["tasks"] = []map[string]any{
		{"id": "t-1", "name": "tf-acc-task-1", "created_at": ago(5 * time.Hour)},
	}

	res := Sweep(context.Background(), c, now, true)

	if len(f.deletes) != 0 {
		t.Fatalf("dry run sent DELETEs: %v", f.deletes)
	}
	if got := paths(res.Deleted); len(got) != 1 || got[0] != "fivenines_task/t-1" {
		t.Errorf("dry run reported %v", got)
	}
}

func TestSweep_unparseableCreatedAtIsKept(t *testing.T) {
	f, c := newFake(t)
	f.indexes["workflows"] = []map[string]any{
		{"id": 1, "name": "tf-acc-workflow-1", "created_at": ""},
		{"id": 2, "name": "tf-acc-workflow-2", "created_at": "yesterday"},
	}

	res := Sweep(context.Background(), c, now, false)

	if len(f.deletes) != 0 {
		t.Fatalf("deleted a resource of unknown age: %v", f.deletes)
	}
	if len(res.Unparseable) != 2 {
		t.Errorf("unparseable = %v, want both workflows", res.Unparseable)
	}
}

func TestSweep_errorsDoNotStopTheSweep(t *testing.T) {
	f, c := newFake(t)
	f.listStatus["integrations"] = http.StatusInternalServerError
	// A plan without the feature: not an error, nothing to sweep.
	f.listStatus["status_pages"] = http.StatusForbidden
	f.indexes["mqtt_brokers"] = []map[string]any{
		{"id": "b-1", "name": "tf-acc-mqtt-1", "created_at": ago(2 * time.Hour)},
		{"id": "b-2", "name": "tf-acc-mqtt-2", "created_at": ago(2 * time.Hour)},
		{"id": "b-3", "name": "tf-acc-mqtt-3", "created_at": ago(2 * time.Hour)},
	}
	f.indexes["network_devices"] = []map[string]any{
		{"id": "d-1", "name": "tf-acc-device-1", "created_at": ago(2 * time.Hour)},
	}
	f.deleteStatus["/api/v1/mqtt_brokers/b-1"] = http.StatusUnprocessableEntity
	// Already gone: the sweep raced the test's own destroy. Not an error.
	f.deleteStatus["/api/v1/mqtt_brokers/b-2"] = http.StatusNotFound

	res := Sweep(context.Background(), c, now, false)

	if len(res.Errors) != 2 {
		t.Fatalf("errors = %v, want the integrations list and broker b-1", res.Errors)
	}
	if !strings.Contains(res.Errors[0].Error(), "listing fivenines_integration") {
		t.Errorf("first error = %v", res.Errors[0])
	}
	if !strings.Contains(res.Errors[1].Error(), "b-1") {
		t.Errorf("second error = %v", res.Errors[1])
	}
	if strings.Join(res.Unavailable, ",") != "fivenines_status_page" {
		t.Errorf("unavailable = %v", res.Unavailable)
	}
	want := []string{"fivenines_mqtt_broker/b-2", "fivenines_mqtt_broker/b-3", "fivenines_network_device/d-1"}
	if got := paths(res.Deleted); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("deleted %v, want %v", got, want)
	}
}

// Every listed type is reached, with the envelope key the client decodes, so a
// kind added to the table without a working list shows up here.
func TestSweep_coversEveryKind(t *testing.T) {
	f, c := newFake(t)
	old := ago(2 * time.Hour)
	f.indexes["status_pages"] = []map[string]any{{"id": 1, "name": "tf-acc-a", "created_at": old}}
	f.indexes["tasks"] = []map[string]any{{"id": "2", "name": "tf-acc-b", "created_at": old}}
	f.indexes["workflows"] = []map[string]any{{"id": 3, "name": "tf-acc-c", "created_at": old}}
	f.indexes["uptime_monitors"] = []map[string]any{{"id": "4", "name": "tf-acc-d", "created_at": old}}
	f.indexes["integrations"] = []map[string]any{{"id": 5, "name": "tf-acc-e", "created_at": old}}
	f.indexes["mqtt_brokers"] = []map[string]any{{"id": "6", "name": "tf-acc-f", "created_at": old}}
	f.indexes["network_devices"] = []map[string]any{{"id": "7", "name": "tf-acc-g", "created_at": old}}
	f.indexes["instances"] = []map[string]any{{"id": "8", "display_name": "tf-acc-h", "created_at": old}}
	f.indexes["host_groups"] = []map[string]any{{"id": 9, "name": "tf-acc-i", "created_at": old}}
	f.indexes["services"] = []map[string]any{{"id": "0f2f1e9e-5b3a-4f6e-9a6a-00000000000a", "name": "tf-acc-j", "created_at": old}}
	f.indexes["dashboards"] = []map[string]any{{"id": 11, "name": "tf-acc-k", "created_at": old}}

	res := Sweep(context.Background(), c, now, false)

	if len(res.Errors) != 0 {
		t.Fatalf("unexpected errors: %v", res.Errors)
	}
	if len(res.Deleted) != len(kinds) {
		t.Errorf("deleted %d resources, want one per kind (%d): %v", len(res.Deleted), len(kinds), paths(res.Deleted))
	}
}

// The suite's unnamed webhook is named after its URL; the sweeper recognises it
// by that URL, and nothing looser.
func TestSweep_unnamedWebhookIsRecognisedByItsURL(t *testing.T) {
	f, c := newFake(t)
	old := ago(2 * time.Hour)
	f.indexes["integrations"] = []map[string]any{
		{"id": 1, "type": "WebhookIntegration", "name": "https://example.com/hooks/tf-acc-unnamed-42", "created_at": old},
		{"id": 2, "type": "WebhookIntegration", "name": "https://example.com/hooks/tf-acc-unnamed-43", "created_at": ago(time.Minute)},
		// What the server really stores: the URL cut to 40 characters.
		{"id": 9, "type": "WebhookIntegration", "name": "https://example.com/hooks/tf-acc-unna...", "created_at": old},
		// Same path, another host: a real customer endpoint.
		{"id": 3, "type": "WebhookIntegration", "name": "https://hooks.acme.io/hooks/tf-acc-unnamed-44", "created_at": old},
		// Not a webhook, even with a matching URL as its name.
		{"id": 4, "type": "SlackIntegration", "name": "https://example.com/hooks/tf-acc-unnamed-45", "created_at": old},
		// The prefix only inside a segment, not at its start.
		{"id": 5, "type": "WebhookIntegration", "name": "https://example.com/hooks/x-tf-acc-46", "created_at": old},
		// In the query, not the path.
		{"id": 6, "type": "WebhookIntegration", "name": "https://example.com/hooks?n=tf-acc-47", "created_at": old},
		{"id": 7, "type": "WebhookIntegration", "name": "http://example.com/hooks/tf-acc-48", "created_at": old},
		{"id": 8, "type": "WebhookIntegration", "name": "ops pager", "created_at": old},
	}

	res := Sweep(context.Background(), c, now, false)

	if len(res.Errors) != 0 {
		t.Fatalf("unexpected errors: %v", res.Errors)
	}
	if strings.Join(f.deletes, ",") != "/api/v1/integrations/1,/api/v1/integrations/9" {
		t.Errorf("DELETEs %v, want integrations 1 and 9", f.deletes)
	}
	if got := paths(res.TooYoung); strings.Join(got, ",") != "fivenines_integration/2" {
		t.Errorf("too young %v", got)
	}
}

// The dashboard suite shares a dashboard, so a crashed run can leave a public
// link behind: the sweep has to delete a shared tf-acc- dashboard exactly like
// an unshared one (the link goes with the dashboard), keep everything else,
// and survive the legacy dashboard whose name reads null. Dashboards go first,
// since their panels point at the hosts, monitors and tasks swept after them.
func TestSweep_dashboardsSharedOrNot(t *testing.T) {
	f, c := newFake(t)
	old := ago(2 * time.Hour)
	f.indexes["dashboards"] = []map[string]any{
		{"id": 1, "name": "tf-acc-dash-1", "shared": true, "share_url": nil, "created_at": old},
		{"id": 2, "name": "tf-acc-dash-2", "shared": false, "share_url": nil, "created_at": old},
		{"id": 3, "name": "Fleet health", "shared": true, "share_url": nil, "created_at": old},
		{"id": 4, "name": nil, "shared": false, "share_url": nil, "created_at": old},
		{"id": 5, "name": "tf-acc-dash-5", "shared": false, "share_url": nil, "created_at": ago(time.Minute)},
	}
	f.indexes["status_pages"] = []map[string]any{{"id": 7, "name": "tf-acc-page-1", "created_at": old}}

	res := Sweep(context.Background(), c, now, false)

	if len(res.Errors) != 0 {
		t.Fatalf("unexpected errors: %v", res.Errors)
	}
	want := "/api/v1/dashboards/1,/api/v1/dashboards/2,/api/v1/status_pages/7"
	if strings.Join(f.deletes, ",") != want {
		t.Errorf("DELETEs %v, want %s", f.deletes, want)
	}
	if got := paths(res.TooYoung); strings.Join(got, ",") != "fivenines_dashboard/5" {
		t.Errorf("too young %v", got)
	}
}
