package provider_test

import (
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// workflowLifecycleFake models the server's workflow status machine where it
// touches `active`: a create is a draft, POST /publish makes a draft active
// (Workflow#publish_version!: "a draft becomes active, an active workflow keeps
// running, a paused one stays paused"), and /activate and /pause move between
// the two. It records the action calls so a test can say which ones ran.
type workflowLifecycleFake struct {
	mu        sync.Mutex
	status    string
	published *int64
	graph     map[string]any
	nextVer   int64
	actions   []string
	// failing names an action ("publish" or "pause") the server refuses.
	failing string
	// managedBy is the workflow's mark, written only by a POST or PATCH that
	// sends the key (an explicit null clears it), as WorkflowsController does.
	// updatedAt moves when a PATCH changes anything, as a Rails save does, so
	// a plan that promised an unchanged updated_at fails the apply.
	managedBy any
	updatedAt string
	// writes holds the `workflow` object of every POST and PATCH.
	writes []map[string]any
	// dropsManagedBy models an API older than the field: Rails `permit`
	// drops the key without a word, so the mark is never stored.
	dropsManagedBy bool
	creates        int
}

// write applies a POST or PATCH body the way the server's workflow_params
// does for `managed_by`: absent keeps the mark, present stores what was sent.
func (f *workflowLifecycleFake) write(r *http.Request) {
	var body struct {
		Workflow map[string]any `json:"workflow"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.writes = append(f.writes, body.Workflow)
	if v, sent := body.Workflow["managed_by"]; sent && !f.dropsManagedBy && v != f.managedBy {
		f.managedBy = v
		f.updatedAt = "2026-02-01T00:00:00Z"
	}
}

func (f *workflowLifecycleFake) workflow() map[string]any {
	return map[string]any{
		"id": 42, "name": "tf-acc-lifecycle", "status": f.status,
		"published_version_id": f.published, "managed_by": f.managedBy,
		"created_at": "2026-01-01T00:00:00Z", "updated_at": f.updated(),
	}
}

func (f *workflowLifecycleFake) updated() string {
	if f.updatedAt == "" {
		return "2026-01-01T00:00:00Z"
	}
	return f.updatedAt
}

func (f *workflowLifecycleFake) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	path := strings.TrimPrefix(r.URL.Path, "/api/v1/workflows")
	w.Header().Set("Content-Type", "application/json")
	if f.failing != "" && r.Method == http.MethodPost && path == "/42/"+f.failing {
		http.Error(w, `{"error":"boom"}`, http.StatusInternalServerError)
		return
	}
	switch {
	case r.Method == http.MethodPost && path == "":
		f.status = "draft"
		f.managedBy = nil
		f.creates++
		f.write(r)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"workflow": f.workflow()})
	case r.Method == http.MethodPost && path == "/42/versions":
		var body struct {
			ExecutionGraph map[string]any `json:"execution_graph"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.nextVer++
		f.graph = body.ExecutionGraph
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"version": map[string]any{"id": f.nextVer}})
	case r.Method == http.MethodPost && path == "/42/publish":
		f.actions = append(f.actions, "publish")
		v := f.nextVer
		f.published = &v
		if f.status == "draft" {
			f.status = "active"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"workflow": f.workflow()})
	case r.Method == http.MethodPost && path == "/42/activate":
		f.actions = append(f.actions, "activate")
		f.status = "active"
		_ = json.NewEncoder(w).Encode(map[string]any{"workflow": f.workflow()})
	case r.Method == http.MethodPost && path == "/42/pause":
		f.actions = append(f.actions, "pause")
		f.status = "paused"
		_ = json.NewEncoder(w).Encode(map[string]any{"workflow": f.workflow()})
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/42/versions/"):
		_ = json.NewEncoder(w).Encode(map[string]any{"version": map[string]any{
			"id": f.nextVer, "execution_graph": f.graph, "canvas_data": nil,
		}})
	case r.Method == http.MethodPatch && path == "/42":
		f.write(r)
		_ = json.NewEncoder(w).Encode(map[string]any{"workflow": f.workflow()})
	case r.Method == http.MethodGet && path == "/42":
		_ = json.NewEncoder(w).Encode(map[string]any{"workflow": f.workflow()})
	case r.Method == http.MethodDelete && path == "/42":
		f.actions = append(f.actions, "delete")
		f.status = "archived"
		_ = json.NewEncoder(w).Encode(map[string]any{"workflow": f.workflow()})
	default:
		http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
	}
}

func (f *workflowLifecycleFake) took(action string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.actions, action)
}

const lifecycleGraph = `{"nodes":[{"id":"t","type":"host_status","data":{}}],"edges":[]}`

func workflowLifecycleConfig(graph string, active string) string {
	cfg := providerConfig + `
resource "fivenines_workflow" "test" {
  name = "tf-acc-lifecycle"
`
	if graph != "" {
		cfg += "  execution_graph_json = " + jsonHCL(graph) + "\n"
	}
	if active != "" {
		cfg += "  active = " + active + "\n"
	}
	return cfg + "}\n"
}

func jsonHCL(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// Publishing a graph on create made the server activate the draft, and with
// `active` left at its default the apply failed: "Provider produced
// inconsistent result after apply: .active: was false, but now true". Found by
// the first acceptance run against production (#74). The provider now pauses
// what the publish activated, and the second plan is empty.
func TestWorkflowPlan_PublishOnCreateHonoursActiveFalse(t *testing.T) {
	fake := &workflowLifecycleFake{}
	planTest(t, fake.serve)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: workflowLifecycleConfig(lifecycleGraph, ""),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("fivenines_workflow.test", "active", "false"),
				resource.TestCheckResourceAttr("fivenines_workflow.test", "status", "paused"),
			),
		}, {
			Config:   workflowLifecycleConfig(lifecycleGraph, ""),
			PlanOnly: true,
		}},
	})
	if !fake.took("pause") {
		t.Error("the publish activated the draft and nothing paused it")
	}
}

// The update path had the same fault from another angle: it compared `active`
// against the status the PATCH answered, before the publish, so a draft that
// got its first graph in an update was left running.
func TestWorkflowPlan_FirstPublishOnUpdateHonoursActiveFalse(t *testing.T) {
	fake := &workflowLifecycleFake{}
	planTest(t, fake.serve)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			// No graph: a draft, and `active = false` leaves a draft alone.
			Config: workflowLifecycleConfig("", ""),
			Check:  resource.TestCheckResourceAttr("fivenines_workflow.test", "status", "draft"),
		}, {
			Config: workflowLifecycleConfig(lifecycleGraph, ""),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("fivenines_workflow.test", "active", "false"),
				resource.TestCheckResourceAttr("fivenines_workflow.test", "status", "paused"),
			),
		}, {
			Config:   workflowLifecycleConfig(lifecycleGraph, ""),
			PlanOnly: true,
		}},
	})
}

// `active = true` with a graph: the publish already activated the draft, so no
// separate activate call is needed, and the workflow reads active.
func TestWorkflowPlan_PublishOnCreateWithActiveTrue(t *testing.T) {
	fake := &workflowLifecycleFake{}
	planTest(t, fake.serve)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: workflowLifecycleConfig(lifecycleGraph, "true"),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("fivenines_workflow.test", "active", "true"),
				resource.TestCheckResourceAttr("fivenines_workflow.test", "status", "active"),
			),
		}, {
			Config:   workflowLifecycleConfig(lifecycleGraph, "true"),
			PlanOnly: true,
		}},
	})
	if fake.took("pause") || fake.took("activate") {
		t.Errorf("actions %v: the publish alone should have activated it", fake.actions)
	}
}

// A create that fails after the workflow exists still records it, tainted, so
// Terraform does not lose track of a workflow the publish may have left
// running. The proof is the test's closing destroy: it archives the workflow,
// which it could not do for a workflow missing from state.
func TestWorkflowPlan_FailedCreateKeepsTheWorkflowInState(t *testing.T) {
	for _, failing := range []string{"publish", "pause"} {
		t.Run(failing, func(t *testing.T) {
			fake := &workflowLifecycleFake{failing: failing}
			planTest(t, fake.serve)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config:      workflowLifecycleConfig(lifecycleGraph, ""),
					ExpectError: regexp.MustCompile(`(?i)error (publishing workflow version|pausing workflow)`),
				}},
			})
			if !fake.took("delete") {
				t.Errorf("actions %v: the failed create left the workflow out of state, so nothing archived it", fake.actions)
			}
		})
	}
}
