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
