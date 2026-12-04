package provider_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// The dashboard resources are the provider's first with three nested write
// shapes — `layout`, `targets` and `options` — and every one of them is
// Optional+Computed or carries a clear-on-null contract. That combination is
// exactly what unit tests cannot see: driving Create and Update directly skips
// the step where Terraform compares the applied result to the plan, and every
// mistake in this file's subject matter surfaces there rather than in a mapper.
//
//	Error: Provider produced inconsistent result after apply
//	.options: was null, but now cty.ObjectVal(...)
//
// So these drive REAL Terraform against a faithful fake API: one that applies
// the same write semantics the server documents (an option key sent as null is
// cleared, a target kind that is omitted is left alone, an omitted layout is
// placed by the grid) and answers in the same shape (all six target kinds
// always present, all ten option keys always present).

// fakeDashboardAPI is a small stateful stand-in for /api/v1/dashboards. It
// stores what it is told and renders the API's published shape back, which is
// what makes a round trip through it meaningful.
type fakeDashboardAPI struct {
	mu sync.Mutex

	// dedupeName reproduces the template endpoint's "PostgreSQL (2)" rename, the
	// one place the API answers with a name other than the one it was given.
	dedupeName bool

	name        string
	description interface{}

	sectionName      string
	sectionCollapsed bool
	sectionPosition  int64
	// sectionPositionOverride is what GET reports regardless of what was
	// written, standing in for a sibling's resequencing.
	sectionPositionOverride *int64
	sectionDeleted          bool

	panel map[string]interface{}
	// everyInstance is an instance metric's panel charting every instance
	// that reports the metric (host_scope "organization"), which the server
	// stores as a flag of its own, not as host_scope.
	everyInstance bool
	// cveScopeSelected is a CVE panel's recorded "selected" intent.
	cveScopeSelected bool

	// lastPanelWrite is the raw body of the most recent panel write, so a test
	// can assert on what was OMITTED rather than only on what came back.
	lastPanelWrite map[string]interface{}

	// The share link. shareURL is what a share mints; shares counts POSTs and
	// unshares DELETEs, so a test can tell an adoption from a fresh mint.
	shared   bool
	shareURL string
	shares   int
	unshares int
	mints    int

	// sectionDeletePanels is the `panels` query parameter of the last section
	// DELETE ("" when absent), and sectionDeletes counts them.
	sectionDeletePanels string
	sectionDeletes      int

	// refuseDelete, when set, is the error the next DELETE of the dashboard
	// itself answers with a 422 (once: the one after it succeeds, so the
	// test's own teardown can destroy).
	refuseDelete string
}

func newFakeDashboardAPI() *fakeDashboardAPI {
	return &fakeDashboardAPI{name: "Fleet health", sectionName: "Compute"}
}

func (f *fakeDashboardAPI) dashboardBody() map[string]interface{} {
	sections := []interface{}{}
	if !f.sectionDeleted {
		position := f.sectionPosition
		if f.sectionPositionOverride != nil {
			position = *f.sectionPositionOverride
		}
		sections = append(sections, map[string]interface{}{
			"id": 41, "name": f.sectionName, "position": position,
			"collapsed": f.sectionCollapsed,
		})
	}
	panels := []interface{}{}
	if f.panel != nil {
		panels = append(panels, f.panel)
	}
	var shareURL interface{}
	if f.shared {
		shareURL = f.shareURL
	}
	return map[string]interface{}{
		"id": 12, "name": f.name, "description": f.description,
		"shared": f.shared, "share_url": shareURL,
		"section_count": len(sections), "visualization_count": len(panels),
		"sections": sections, "visualizations": panels,
		"created_at": "2026-01-01T00:00:00Z", "updated_at": "2026-01-01T00:00:00Z",
	}
}

func (f *fakeDashboardAPI) sectionBody() map[string]interface{} {
	position := f.sectionPosition
	if f.sectionPositionOverride != nil {
		position = *f.sectionPositionOverride
	}
	return map[string]interface{}{
		"id": 41, "name": f.sectionName, "position": position,
		"collapsed": f.sectionCollapsed,
	}
}

// fakeTargetKind is Visualization.target_kind_for for the metrics these tests
// use.
func fakeTargetKind(metric interface{}) string {
	switch metric {
	case "cve_count", "cve_actionable_count":
		return "organization"
	case "proxmox_cluster_quorate":
		return "proxmox_clusters"
	case "uptime", "uptime_response_time_ms", "monitor_uptime":
		return "uptime_monitors"
	case "task_uptime":
		return "tasks"
	case "network_if_bytes_in":
		return "network_devices"
	case "ceph_osd_up":
		return "ceph_clusters"
	default:
		return "hosts"
	}
}

// renderHostScope is the serializer's host_scope: a CVE panel reads one of the
// two values, an instance metric's panel "organization" or null, any other
// panel null. selected_hosts_deleted is a CVE panel scoped to "selected" whose
// instances are all gone.
func (f *fakeDashboardAPI) renderHostScope() {
	hosts, _ := f.panel["targets"].(map[string]interface{})["hosts"].([]interface{})
	f.panel["selected_hosts_deleted"] = false
	switch fakeTargetKind(f.panel["metric"]) {
	case "organization":
		if f.cveScopeSelected || len(hosts) > 0 {
			f.panel["host_scope"] = "selected"
			f.panel["selected_hosts_deleted"] = len(hosts) == 0
		} else {
			f.panel["host_scope"] = "organization"
		}
	case "hosts":
		if f.everyInstance {
			f.panel["host_scope"] = "organization"
		} else {
			f.panel["host_scope"] = nil
		}
	default:
		f.panel["host_scope"] = nil
	}
}

// applyHostScope is Api::V1::PanelInput#assign_host_scope, the parts these
// tests reach. It answers the API's refusal, or "".
// wasSealed is read before the write moves anything, as the server does.
func (f *fakeDashboardAPI) applyHostScope(body map[string]interface{}, wasSealed bool) string {
	scope, given := body["host_scope"]
	hosts, _ := f.panel["targets"].(map[string]interface{})["hosts"].([]interface{})
	var hostsSent []interface{}
	sent := false
	if raw, ok := body["targets"].(map[string]interface{}); ok {
		if v, ok := raw["hosts"]; ok {
			sent = true
			hostsSent, _ = v.([]interface{})
		}
	}
	switch fakeTargetKind(f.panel["metric"]) {
	case "organization":
		switch {
		case given && scope == "organization":
			if len(hosts) > 0 {
				return "`host_scope: \"organization\"` counts the whole organization, so the panel cannot also name instances"
			}
			f.cveScopeSelected = false
		case given && scope == "selected":
			f.cveScopeSelected = true
		case sent && len(hostsSent) > 0:
			f.cveScopeSelected = true
		case sent && !(len(hostsSent) == 0 && wasSealed):
			f.cveScopeSelected = false
		}
		// record_host_scope: a panel saved with instances records the intent.
		if len(hosts) > 0 {
			f.cveScopeSelected = true
		}
	case "hosts":
		switch {
		case given && scope == "organization":
			if len(hosts) > 0 {
				return "`host_scope: \"organization\"` charts every instance that reports the metric, so the panel cannot also name instances"
			}
			f.everyInstance = true
		case given && scope == "selected":
			f.everyInstance = false
		}
		// Instances bind the panel to them, whatever it recorded.
		if len(hosts) > 0 {
			f.everyInstance = false
		}
	default:
		if given && scope != nil {
			return "`host_scope` applies only to cve_count and cve_actionable_count"
		}
	}
	return ""
}

// applyPanel is the faithful half: it applies the documented write semantics so
// a round trip actually tests them rather than echoing the request back whole.
// It answers the API's 422 message, or "".
func (f *fakeDashboardAPI) applyPanel(body map[string]interface{}, create bool) string {
	if create || f.panel == nil {
		f.everyInstance, f.cveScopeSelected = false, false
		f.panel = map[string]interface{}{
			"id": 88, "title": nil, "description": nil, "metric": "cpu_usage",
			"target_kind": "hosts", "chart_type": "line", "section": nil,
			"layout": map[string]interface{}{"x": int64(0), "y": int64(0), "w": int64(12), "h": int64(6)},
			"targets": map[string]interface{}{
				"hosts": []interface{}{}, "uptime_monitors": []interface{}{},
				"tasks": []interface{}{}, "network_devices": []interface{}{},
				"ceph_clusters": []interface{}{}, "proxmox_clusters": []interface{}{},
			},
			"host_scope": nil, "selected_hosts_deleted": false,
			"options": map[string]interface{}{
				"reducer": nil, "group_by": nil, "dimensions": nil, "limit": nil,
				"stacked": nil, "incident_overlay": nil, "sparkline": nil, "max": nil,
				"show_legend": nil, "series_limit": nil,
			},
			"query_resources": []interface{}{"cpu_usage"},
			"created_at":      "2026-01-01T00:00:00Z",
			"updated_at":      "2026-01-01T00:00:00Z",
		}
	}

	wasSealed := false
	if fakeTargetKind(f.panel["metric"]) == "organization" {
		hosts, _ := f.panel["targets"].(map[string]interface{})["hosts"].([]interface{})
		wasSealed = !create && f.cveScopeSelected && len(hosts) == 0
	}

	// Scalars: a key that is sent wins, including an explicit null.
	for _, key := range []string{"title", "description", "metric", "chart_type", "section"} {
		if v, ok := body[key]; ok {
			f.panel[key] = v
		}
	}
	f.panel["target_kind"] = fakeTargetKind(f.panel["metric"])

	// Layout: only the coordinates that were sent move. An omitted layout leaves
	// the grid's own placement in place, which is the whole point of omitting it.
	if raw, ok := body["layout"].(map[string]interface{}); ok {
		layout := f.panel["layout"].(map[string]interface{})
		for _, key := range []string{"x", "y", "w", "h"} {
			if v, ok := raw[key]; ok {
				layout[key] = v
			}
		}
	}

	// Targets: a kind that is listed is REPLACED, a kind that is omitted is left
	// alone. Getting this backwards is how an unrelated update detaches entities.
	// What is stored reads back the way the serializer publishes it: each id
	// once (PanelInput resolves `ids.uniq`), sorted (#2779), whatever order the
	// write named them in.
	if raw, ok := body["targets"].(map[string]interface{}); ok {
		targets := f.panel["targets"].(map[string]interface{})
		for _, kind := range []string{"hosts", "uptime_monitors", "tasks", "network_devices", "ceph_clusters", "proxmox_clusters"} {
			if v, ok := raw[kind]; ok {
				list, _ := v.([]interface{})
				targets[kind] = sortedUniqueIDs(list)
			}
		}
	}

	// Options: an explicit null CLEARS the setting back to the metric's default,
	// and the response always carries all ten keys. series_limit outside 1-50
	// is the API's 422.
	if raw, ok := body["options"].(map[string]interface{}); ok {
		if v, ok := raw["series_limit"].(float64); ok && (v < 1 || v > 50) {
			return "`options.series_limit` must be a whole number from 1 to 50"
		}
		options := f.panel["options"].(map[string]interface{})
		for key := range options {
			if v, ok := raw[key]; ok {
				options[key] = v
			}
		}
	}

	if msg := f.applyHostScope(body, wasSealed); msg != "" {
		return msg
	}
	f.renderHostScope()
	return ""
}

// sortedUniqueIDs is a target list as the API reads it back: each id once,
// sorted.
func sortedUniqueIDs(list []interface{}) []interface{} {
	ids := make([]string, 0, len(list))
	for _, v := range list {
		if id, ok := v.(string); ok {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	out := make([]interface{}, len(ids))
	for i, id := range ids {
		out[i] = id
	}
	return out
}

// deleteSection is the section DELETE: `release` (the default) moves the
// section's panels to the ungrouped grid, below what is already there;
// `delete` deletes them with it.
func (f *fakeDashboardAPI) deleteSection(mode string) {
	f.sectionDeletes++
	f.sectionDeletePanels = mode
	f.sectionDeleted = true
	if f.panel == nil || f.panel["section"] != f.sectionName {
		return
	}
	if mode == "delete" {
		f.panel = nil
		return
	}
	f.panel["section"] = nil
	f.panel["layout"].(map[string]interface{})["y"] = int64(100)
}

func (f *fakeDashboardAPI) handler() func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()

		var body map[string]interface{}
		if r.Body != nil {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &body)
		}
		path := r.URL.Path
		w.Header().Set("ETag", `"dash"`)

		switch {
		case strings.HasSuffix(path, "/share"):
			// Idempotent share: an existing link is returned, not re-minted.
			if r.Method == http.MethodPost {
				f.shares++
				if !f.shared {
					f.mints++
					f.shared = true
					f.shareURL = fmt.Sprintf("https://fivenines.test/share/dashboard/fake-slug-%d", f.mints)
				}
			} else {
				f.unshares++
				f.shared = false
			}
			body := f.dashboardBody()
			delete(body, "sections")
			delete(body, "visualizations")
			json.NewEncoder(w).Encode(map[string]interface{}{"dashboard": body})
			return

		case r.Method == http.MethodDelete:
			if f.refuseDelete != "" && !strings.Contains(path, "/sections/") && !strings.Contains(path, "/visualizations/") {
				msg := f.refuseDelete
				f.refuseDelete = ""
				w.WriteHeader(http.StatusUnprocessableEntity)
				json.NewEncoder(w).Encode(map[string]interface{}{"error": msg})
				return
			}
			if strings.Contains(path, "/sections/") {
				f.deleteSection(r.URL.Query().Get("panels"))
			}
			if strings.Contains(path, "/visualizations/") {
				f.panel = nil
			}
			w.WriteHeader(http.StatusNoContent)
			return

		case strings.HasSuffix(path, "/dashboards/templates") && r.Method == http.MethodPost:
			// The template endpoint names the dashboard itself, deduplicating
			// against what the organisation already has.
			f.name, _ = body["name"].(string)
			if f.dedupeName {
				f.name += " (2)"
			}
			w.WriteHeader(http.StatusCreated)
			json.NewEncoder(w).Encode(map[string]interface{}{
				"dashboard": f.dashboardBody(), "section": nil, "created_count": 4,
				"skipped": []interface{}{
					map[string]interface{}{"title": "Replication lag", "reason": "no instance runs PostgreSQL yet"},
				},
				"skip_summary": []interface{}{"1 panel skipped, no instance runs PostgreSQL yet"},
			})
			return

		case strings.Contains(path, "/visualizations"):
			if r.Method == http.MethodGet && f.panel == nil {
				w.WriteHeader(http.StatusNotFound)
				json.NewEncoder(w).Encode(map[string]interface{}{"error": "Not found"})
				return
			}
			if panel, ok := body["visualization"].(map[string]interface{}); ok {
				f.lastPanelWrite = panel
				if msg := f.applyPanel(panel, r.Method == http.MethodPost); msg != "" {
					w.WriteHeader(http.StatusUnprocessableEntity)
					json.NewEncoder(w).Encode(map[string]interface{}{"error": msg})
					return
				}
			}
			if r.Method == http.MethodPost {
				w.WriteHeader(http.StatusCreated)
			}
			json.NewEncoder(w).Encode(map[string]interface{}{"visualization": f.panel})
			return

		case strings.Contains(path, "/sections"):
			if section, ok := body["section"].(map[string]interface{}); ok {
				if v, ok := section["name"].(string); ok {
					f.sectionName = v
				}
				if v, ok := section["collapsed"].(bool); ok {
					f.sectionCollapsed = v
				}
				if v, ok := section["position"].(float64); ok {
					f.sectionPosition = int64(v)
				}
			}
			if r.Method == http.MethodPost {
				w.WriteHeader(http.StatusCreated)
			}
			json.NewEncoder(w).Encode(map[string]interface{}{"section": f.sectionBody()})
			return

		default:
			if dashboard, ok := body["dashboard"].(map[string]interface{}); ok {
				if v, ok := dashboard["name"].(string); ok {
					f.name = v
				}
				if v, ok := dashboard["description"]; ok {
					f.description = v
				}
			}
			if r.Method == http.MethodPost {
				w.WriteHeader(http.StatusCreated)
			}
			json.NewEncoder(w).Encode(map[string]interface{}{"dashboard": f.dashboardBody()})
		}
	}
}

// --- Dashboard ---

// A dashboard with no description must round-trip without the attribute
// flipping between null and "" — the drift that Optional-only attributes make
// an outright apply failure rather than a diff.
func TestDashboardPlan_NoDescriptionIsStable(t *testing.T) {
	planTest(t, newFakeDashboardAPI().handler())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerConfig + `
resource "fivenines_dashboard" "test" {
  name = "Fleet health"
}`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("fivenines_dashboard.test", "name", "Fleet health"),
				resource.TestCheckNoResourceAttr("fivenines_dashboard.test", "description"),
				resource.TestCheckResourceAttr("fivenines_dashboard.test", "shared", "false"),
			),
		}, {
			// Same configuration, second plan: nothing to do.
			Config:   providerConfig + "\nresource \"fivenines_dashboard\" \"test\" {\n  name = \"Fleet health\"\n}",
			PlanOnly: true,
		}},
	})
}

// A refused destroy shows the API's own message (#82). The provider used to add
// that the API refuses to delete an organization's last dashboard, which the
// server stopped doing: the last one is deletable, as on the web, and its
// DELETE documents no 422 at all. Whatever a 422 says now, it is the API's
// words that explain it.
func TestDashboardPlan_RefusedDestroyShowsTheAPIMessage(t *testing.T) {
	fake := newFakeDashboardAPI()
	planTest(t, fake.handler())

	config := providerConfig + `
resource "fivenines_dashboard" "test" {
  name = "Fleet health"
}`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					fake.mu.Lock()
					defer fake.mu.Unlock()
					fake.refuseDelete = "Dashboard is being imported, try again in a minute"
				},
				Config:      config,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`(?s)Error deleting dashboard.*API error 422: Dashboard is being imported`),
			},
			{
				// The stale explanation is gone from the message.
				PreConfig: func() {
					fake.mu.Lock()
					defer fake.mu.Unlock()
					fake.refuseDelete = "refused"
				},
				Config:      config,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`API error 422: refused\s*$`),
			},
		},
	})
}

// A padded name is refused at PLAN time, because the API stores it stripped and
// the apply would otherwise fail several steps later with a message about an
// inconsistent result rather than about the whitespace that caused it.
func TestDashboardPlan_PaddedNameIsRefusedAtPlanTime(t *testing.T) {
	planTest(t, newFakeDashboardAPI().handler())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerConfig + `
resource "fivenines_dashboard" "test" {
  name = "  Fleet health  "
}`,
			ExpectError: regexp.MustCompile(`must not (be empty and must not )?start or end with whitespace`),
		}},
	})
}

// The template endpoint deduplicates the name it is given, so the resource has
// to PATCH the configured name back afterwards. Without that follow-up the
// apply fails outright: `name` is Required, and Terraform refuses a result that
// differs from the configuration.
func TestDashboardPlan_TemplateDeduplicatedNameIsForcedBack(t *testing.T) {
	api := newFakeDashboardAPI()
	api.dedupeName = true
	planTest(t, api.handler())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerConfig + `
resource "fivenines_dashboard" "test" {
  name          = "PostgreSQL"
  template_slug = "postgresql"
}`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("fivenines_dashboard.test", "name", "PostgreSQL"),
				resource.TestCheckResourceAttr("fivenines_dashboard.test", "template_slug", "postgresql"),
			),
		}},
	})
}

// --- Sections ---

// A configured position must survive plan validation and produce a completed
// apply even when the API's resequencing answers a different number. The same
// shape as the host group, and for the same reason: the alternative designs
// abort at plan time or at apply time instead of reporting the difference.
func TestDashboardSectionPlan_ConfiguredPositionSurvivesResequencing(t *testing.T) {
	api := newFakeDashboardAPI()
	clamped := int64(0)
	api.sectionPositionOverride = &clamped // config asks 2, the API answers 0
	planTest(t, api.handler())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerConfig + `
resource "fivenines_dashboard" "test" {
  name = "Fleet health"
}

resource "fivenines_dashboard_section" "compute" {
  dashboard_id = fivenines_dashboard.test.id
  name         = "Compute"
  position     = 2
}`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("fivenines_dashboard_section.compute", "position", "2"),
				resource.TestCheckResourceAttr("fivenines_dashboard_section.compute", "collapsed", "false"),
			),
			ExpectNonEmptyPlan: true,
		}},
	})
}

// With no configured position the API's answer is the only one, and it has to
// land in state rather than leaving an unknown behind.
func TestDashboardSectionPlan_UnconfiguredPositionTakesTheAPIValue(t *testing.T) {
	api := newFakeDashboardAPI()
	appended := int64(3)
	api.sectionPositionOverride = &appended
	planTest(t, api.handler())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerConfig + `
resource "fivenines_dashboard" "test" {
  name = "Fleet health"
}

resource "fivenines_dashboard_section" "compute" {
  dashboard_id = fivenines_dashboard.test.id
  name         = "Compute"
}`,
			Check: resource.TestCheckResourceAttr("fivenines_dashboard_section.compute", "position", "3"),
		}},
	})
}

// --- Visualizations ---

// The shape that has no good default: `options` is Optional-only, so a
// configuration that declares no block must read back as no block. The API
// answers with all eight keys present and null, and mapping that to an empty
// object instead would fail the apply outright.
func TestDashboardVisualizationPlan_AbsentOptionsStaysAbsent(t *testing.T) {
	planTest(t, newFakeDashboardAPI().handler())

	config := providerConfig + `
resource "fivenines_dashboard" "test" {
  name = "Fleet health"
}

resource "fivenines_dashboard_visualization" "cpu" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "cpu_usage"

  targets = {
    hosts = ["11111111-1111-1111-1111-111111111111"]
  }
}`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: config,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckNoResourceAttr("fivenines_dashboard_visualization.cpu", "options"),
				// chart_type defaults, target_kind and query_resources are the API's.
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "chart_type", "line"),
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "target_kind", "hosts"),
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "query_resources.0", "cpu_usage"),
				// The four kinds the configuration never mentions come back empty,
				// not null, because the API always sends all five.
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "targets.hosts.0", "11111111-1111-1111-1111-111111111111"),
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "targets.tasks.#", "0"),
				// An omitted layout is placed by the grid.
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "layout.w", "12"),
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "layout.h", "6"),
			),
		}, {
			Config:   config,
			PlanOnly: true,
		}},
	})
}

// A declared options block round-trips, and the settings it does not name read
// back as null rather than as the metric's materialized default.
func TestDashboardVisualizationPlan_DeclaredOptionsRoundTrip(t *testing.T) {
	planTest(t, newFakeDashboardAPI().handler())

	config := providerConfig + `
resource "fivenines_dashboard" "test" {
  name = "Fleet health"
}

resource "fivenines_dashboard_visualization" "cpu" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "cpu_usage"
  chart_type   = "gauge"
  title        = "CPU usage"

  layout = {
    x = 0
    w = 24
  }

  targets = {
    hosts = ["11111111-1111-1111-1111-111111111111"]
  }

  options = {
    reducer          = "avg"
    incident_overlay = true
  }
}`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: config,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "options.reducer", "avg"),
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "options.incident_overlay", "true"),
				// Unset settings stay null: the panel renders the metric's default,
				// and publishing the derived value would freeze today's default
				// into the configuration.
				resource.TestCheckNoResourceAttr("fivenines_dashboard_visualization.cpu", "options.limit"),
				resource.TestCheckNoResourceAttr("fivenines_dashboard_visualization.cpu", "options.group_by"),
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "chart_type", "gauge"),
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "title", "CPU usage"),
				// Coordinates the configuration pins are honoured; the rest keep
				// the grid's placement.
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "layout.w", "24"),
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "layout.h", "6"),
			),
		}, {
			Config:   config,
			PlanOnly: true,
		}},
	})
}

// Removing a setting from the configuration has to clear it back to the
// metric's default, not leave the old value on the panel. This is the whole
// reason VisualizationOptions carries no omitempty, and it is invisible to a
// unit test that never performs a second apply.
func TestDashboardVisualizationPlan_RemovingAnOptionClearsIt(t *testing.T) {
	api := newFakeDashboardAPI()
	planTest(t, api.handler())

	withReducer := providerConfig + `
resource "fivenines_dashboard" "test" {
  name = "Fleet health"
}

resource "fivenines_dashboard_visualization" "cpu" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "cpu_usage"
  options      = { reducer = "avg" }
}`

	withoutReducer := providerConfig + `
resource "fivenines_dashboard" "test" {
  name = "Fleet health"
}

resource "fivenines_dashboard_visualization" "cpu" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "cpu_usage"
}`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: withReducer,
			Check:  resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "options.reducer", "avg"),
		}, {
			Config: withoutReducer,
			Check:  resource.TestCheckNoResourceAttr("fivenines_dashboard_visualization.cpu", "options"),
		}, {
			Config:   withoutReducer,
			PlanOnly: true,
		}},
	})
}

// A chart type the metric cannot render is the API's call, not the provider's,
// so the provider must surface the refusal rather than swallow it.
func TestDashboardVisualizationPlan_UnknownChartTypeIsRefusedAtPlanTime(t *testing.T) {
	planTest(t, newFakeDashboardAPI().handler())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerConfig + `
resource "fivenines_dashboard" "test" {
  name = "Fleet health"
}

resource "fivenines_dashboard_visualization" "cpu" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "cpu_usage"
  chart_type   = "sunburst"
}`,
			ExpectError: regexp.MustCompile(`(?s)chart_type.*value must be one of`),
		}},
	})
}

// A section deleted in the dashboard UI has to leave Terraform's state, so the
// next plan proposes re-creating it. Sections have no endpoint of their own, so
// Read reconstructs them from the dashboard definition — and "not in the
// definition" is the ONLY signal that the section is gone. A Read that failed
// to notice would report a section that no longer exists as healthy forever.
func TestDashboardSectionPlan_DeletedOutOfBandLeavesState(t *testing.T) {
	api := newFakeDashboardAPI()
	planTest(t, api.handler())

	config := providerConfig + `
resource "fivenines_dashboard" "test" {
  name = "Fleet health"
}

resource "fivenines_dashboard_section" "compute" {
  dashboard_id = fivenines_dashboard.test.id
  name         = "Compute"
}`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: config,
			Check:  resource.TestCheckResourceAttr("fivenines_dashboard_section.compute", "name", "Compute"),
		}, {
			// Someone removes the section from the dashboard by hand.
			PreConfig: func() {
				api.mu.Lock()
				defer api.mu.Unlock()
				api.sectionDeleted = true
			},
			Config:             config,
			PlanOnly:           true,
			ExpectNonEmptyPlan: true,
		}},
	})
}

// An option the panel type cannot render is STORED and ignored, not rejected and
// not dropped — the API says so outright, and panel_input.rb applies every key
// in OPTION_KEYS with no chart-type gate. A review flagged this as an apply
// inconsistency ("the API reads the unstored option back as null"); it is not,
// and this test is the standing disproof so the claim does not get re-litigated.
func TestDashboardVisualizationPlan_InapplicableOptionIsStoredNotDropped(t *testing.T) {
	planTest(t, newFakeDashboardAPI().handler())

	config := providerConfig + `
resource "fivenines_dashboard" "test" {
  name = "Fleet health"
}

resource "fivenines_dashboard_visualization" "cpu" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "cpu_usage"
  chart_type   = "stat"

  # stacked means nothing on a stat panel. The API stores it anyway.
  options = {
    stacked = true
  }
}`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: config,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "options.stacked", "true"),
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "chart_type", "stat"),
			),
		}, {
			Config:   config,
			PlanOnly: true,
		}},
	})
}

// An unrelated edit must not touch entities the configuration never claimed.
// `targets` is Optional+Computed, so an undeclared block plans to the prior
// state; sending that back would make every apply REPLACE the panel's entities
// with Terraform's last known set, detaching whatever was attached in the
// dashboard since.
func TestDashboardVisualizationPlan_UndeclaredTargetsAreNotWritten(t *testing.T) {
	api := newFakeDashboardAPI()
	planTest(t, api.handler())

	withTitle := func(title string) string {
		return providerConfig + `
resource "fivenines_dashboard" "test" {
  name = "Fleet health"
}

resource "fivenines_dashboard_visualization" "cpu" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "cpu_usage"
  title        = "` + title + `"
}`
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: withTitle("CPU usage"),
		}, {
			// A pure rename. The PATCH body must carry the title and neither of
			// the blocks the configuration never declared.
			Config: withTitle("Processor load"),
			Check: func(_ *terraform.State) error {
				api.mu.Lock()
				defer api.mu.Unlock()
				if got := api.lastPanelWrite["title"]; got != "Processor load" {
					return fmt.Errorf("expected the rename to be sent, got %v", got)
				}
				if _, sent := api.lastPanelWrite["targets"]; sent {
					return fmt.Errorf("a rename wrote targets: %v", api.lastPanelWrite["targets"])
				}
				if _, sent := api.lastPanelWrite["layout"]; sent {
					return fmt.Errorf("a rename wrote layout: %v", api.lastPanelWrite["layout"])
				}
				return nil
			},
		}},
	})
}
