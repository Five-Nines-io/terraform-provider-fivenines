package provider_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// recordingInstanceHandler is instanceHandlerFrom, plus a record of the
// instance object of every write and a hook to change the stored host out of
// band between steps.
type recordingInstanceHandler struct {
	mu     sync.Mutex
	inst   map[string]interface{}
	writes []map[string]interface{}
	serve  func(http.ResponseWriter, *http.Request)
}

func newRecordingInstanceHandler(t *testing.T) *recordingInstanceHandler {
	h := &recordingInstanceHandler{inst: freshInstanceBody()}
	h.serve = instanceHandlerFrom(t, h.inst)
	return h
}

func (h *recordingInstanceHandler) handle(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost || r.Method == http.MethodPatch {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]map[string]interface{}
		json.Unmarshal(raw, &body)
		h.mu.Lock()
		h.writes = append(h.writes, body["instance"])
		h.mu.Unlock()
		r.Body = io.NopCloser(bytes.NewReader(raw))
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.serve(w, r)
}

// lastServiceIDs reports what the last write sent for service_ids.
func (h *recordingInstanceHandler) lastServiceIDs() (interface{}, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.writes) == 0 {
		return nil, false
	}
	v, ok := h.writes[len(h.writes)-1]["service_ids"]
	return v, ok
}

func expectServiceIDsSent(h *recordingInstanceHandler, want int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got, sent := h.lastServiceIDs()
		if want < 0 {
			if sent {
				return fmt.Errorf("service_ids is not configured, but the write sent %#v", got)
			}
			return nil
		}
		list, ok := got.([]interface{})
		if !sent || !ok || len(list) != want {
			return fmt.Errorf("expected service_ids with %d ids on the wire, got %#v (sent=%t)", want, got, sent)
		}
		return nil
	}
}

// service_ids is the instance-side door to membership: sent only when
// configured, `[]` empties it, and an unset attribute follows whatever the
// service side (or the dashboard) wrote, without a diff.
func TestInstancePlan_ServiceIDs(t *testing.T) {
	h := newRecordingInstanceHandler(t)
	planTest(t, h.handle)

	cfg := func(extra string) string {
		return providerConfig + `
resource "fivenines_instance" "test" {
  display_name = "web-01"
` + extra + `
}`
	}
	member := cfg(`  service_ids = ["` + svcHost1 + `"]`)
	none := cfg(`  service_ids = []`)
	unset := cfg(`  description = "renamed"`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: member,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_instance.test", "service_ids.#", "1"),
					resource.TestCheckTypeSetElemAttr("fivenines_instance.test", "service_ids.*", svcHost1),
					expectServiceIDsSent(h, 1),
				),
			},
			{Config: member, PlanOnly: true},
			{
				Config: none,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_instance.test", "service_ids.#", "0"),
					expectServiceIDsSent(h, 0),
				),
			},
			{Config: none, PlanOnly: true},
			{
				// A service adds the host from its side, then service_ids
				// leaves the configuration: the next apply neither sends it
				// nor plans the membership away.
				PreConfig: func() {
					h.mu.Lock()
					h.inst["service_ids"] = []interface{}{svcHost2}
					h.mu.Unlock()
				},
				Config: unset,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_instance.test", "service_ids.#", "1"),
					resource.TestCheckTypeSetElemAttr("fivenines_instance.test", "service_ids.*", svcHost2),
					expectServiceIDsSent(h, -1),
				),
			},
			{Config: unset, PlanOnly: true},
		},
	})
}

// An instance created without service_ids must not send the key, and reads
// back the API's empty set without a diff.
func TestInstancePlan_UnsetServiceIDsAreNotSent(t *testing.T) {
	h := newRecordingInstanceHandler(t)
	planTest(t, h.handle)

	cfg := providerConfig + `
resource "fivenines_instance" "test" {
  display_name = "web-01"
}`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_instance.test", "service_ids.#", "0"),
					expectServiceIDsSent(h, -1),
				),
			},
			{Config: cfg, PlanOnly: true},
		},
	})
}

// Value: protects=an instance apply whose service_ids the API stores
// differently (it drops a service outside the key's reach); fails_when=Create
// or Update maps the API's set straight into state instead of settling it
// against the known plan, so Terraform aborts with "Provider produced
// inconsistent result after apply"; why_new=TestInstancePlan_ServiceIDs's fake
// echoes every id, and the dropped-member case was only proven on
// fivenines_service; the second step proves the same on Update; seam=none;
// no_claim=does not assert the warning text.
func TestInstancePlan_DroppedServiceIDCompletesTheApplyAndPlansADiff(t *testing.T) {
	h := newRecordingInstanceHandler(t)
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost || r.Method == http.MethodPatch {
			// Store service_ids the way the API does: minus the id the key
			// cannot reach.
			raw, _ := io.ReadAll(r.Body)
			var body map[string]map[string]interface{}
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Errorf("undecodable %s body: %v", r.Method, err)
			}
			if ids, ok := body["instance"]["service_ids"].([]interface{}); ok {
				kept := []interface{}{}
				for _, id := range ids {
					if id != svcForeign {
						kept = append(kept, id)
					}
				}
				body["instance"]["service_ids"] = kept
				raw, _ = json.Marshal(body)
			}
			r.Body = io.NopCloser(bytes.NewReader(raw))
		}
		h.handle(w, r)
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + `
resource "fivenines_instance" "test" {
  display_name = "web-01"
  service_ids  = ["` + svcHost1 + `", "` + svcForeign + `"]
}`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_instance.test", "service_ids.#", "2"),
					storedServiceIDs(h, svcHost1),
				),
				ExpectNonEmptyPlan: true,
			},
			{
				Config: providerConfig + `
resource "fivenines_instance" "test" {
  display_name = "web-01"
  service_ids  = ["` + svcHost1 + `", "` + svcHost2 + `", "` + svcForeign + `"]
}`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_instance.test", "service_ids.#", "3"),
					storedServiceIDs(h, svcHost1, svcHost2),
				),
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

// storedServiceIDs checks the service_ids the fake holds, in order.
func storedServiceIDs(h *recordingInstanceHandler, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		h.mu.Lock()
		defer h.mu.Unlock()
		got, _ := h.inst["service_ids"].([]interface{})
		if len(got) != len(want) {
			return fmt.Errorf("the fake must have stored %v, got %#v", want, h.inst["service_ids"])
		}
		for i := range want {
			if got[i] != want[i] {
				return fmt.Errorf("the fake must have stored %v, got %#v", want, h.inst["service_ids"])
			}
		}
		return nil
	}
}
