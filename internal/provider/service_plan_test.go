package provider_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// Service plan tests: real Terraform against a stateful fake of
// /api/v1/services. The hazards only a real plan sees:
//
//   - Four Optional+Computed member sets. Sent only when configured, so a
//     membership written elsewhere must read back with no diff, and a set the
//     API stores differently from the plan must not end the apply in
//     "Provider produced inconsistent result after apply".
//   - A `moved` block from fivenines_host_group, a type this provider no
//     longer has, which goes through MoveResourceState: a call the framework
//     makes on a resource it never configures, so only Terraform itself can
//     prove the mover reaches the API.

const (
	svcHost1 = "11111111-1111-4111-8111-111111111111"
	svcHost2 = "22222222-2222-4222-8222-222222222222"
	svcTask  = "33333333-3333-4333-8333-333333333333"
	// svcForeign is an id the fake drops on write, as the API drops one from
	// another organization or outside the key's reach.
	svcForeign = "99999999-9999-4999-8999-999999999999"
)

var memberKeys = []string{"host_ids", "uptime_monitor_ids", "task_ids", "network_device_ids"}

type fakeService struct {
	id          string
	name        string
	description interface{}
	hostGroupID int64
	members     map[string][]string
}

func (s *fakeService) json() map[string]interface{} {
	out := map[string]interface{}{
		"id": s.id, "name": s.name, "description": s.description, "position": 0,
		"host_group_id": s.hostGroupID,
		"created_at":    "2026-01-01T00:00:00Z", "updated_at": "2026-01-01T00:00:00Z",
	}
	for _, k := range memberKeys {
		out[k] = append([]string{}, s.members[k]...)
	}
	return out
}

// serviceFake is the services API. Each row keeps the host_group_id the API
// still publishes; the retired /api/v1/host_groups is not served, so any call
// to it fails the test.
type serviceFake struct {
	t      *testing.T
	mu     sync.Mutex
	rows   []*fakeService
	nextID int64
	// writes records each POST/PATCH body sent to /api/v1/services, and calls
	// every request line, for assertions about what the provider sent.
	writes []map[string]interface{}
	calls  []string
	// hideHostGroupIDs serves host_group_id as null on /services, as the API
	// will once it drops the legacy id.
	hideHostGroupIDs bool
}

func newServiceFake(t *testing.T) *serviceFake {
	return &serviceFake{t: t, nextID: 7}
}

func (f *serviceFake) add(name string, members map[string][]string) *fakeService {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.addLocked(name, members)
}

func (f *serviceFake) addLocked(name string, members map[string][]string) *fakeService {
	n := f.nextID
	f.nextID++
	s := &fakeService{
		id:          fmt.Sprintf("0f2f1e9e-5b3a-4f6e-9a6a-%012d", n),
		name:        name,
		hostGroupID: n,
		members:     map[string][]string{},
	}
	for _, k := range memberKeys {
		s.members[k] = append([]string{}, members[k]...)
	}
	f.rows = append(f.rows, s)
	return s
}

func (f *serviceFake) find(match func(*fakeService) bool) *fakeService {
	for _, s := range f.rows {
		if match(s) {
			return s
		}
	}
	return nil
}

func (f *serviceFake) remove(s *fakeService) {
	f.rows = slices.DeleteFunc(f.rows, func(r *fakeService) bool { return r == s })
}

// setMembers changes a service's membership out of band, as an instance's
// service_ids or the dashboard would.
func (f *serviceFake) setMembers(id, key string, ids []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.find(func(s *fakeService) bool { return s.id == id }).members[key] = ids
}

func (f *serviceFake) countCalls(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func (f *serviceFake) lastWrite() map[string]interface{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.writes) == 0 {
		return nil
	}
	return f.writes[len(f.writes)-1]
}

// apply writes a service body the way ServicesController does: name and
// description as given, and each member list present REPLACES that type,
// minus the ids the caller cannot reach (svcForeign here). An absent list is
// left alone.
func (f *serviceFake) apply(s *fakeService, body map[string]interface{}) {
	if name, ok := body["name"].(string); ok {
		s.name = name
	}
	if d, ok := body["description"]; ok {
		s.description = d
	}
	for _, k := range memberKeys {
		raw, present := body[k]
		if !present {
			continue
		}
		list, ok := raw.([]interface{})
		if !ok {
			f.t.Errorf("%s sent as %#v; the API takes a list", k, raw)
			continue
		}
		ids := []string{}
		for _, v := range list {
			if id := v.(string); id != svcForeign {
				ids = append(ids, id)
			}
		}
		s.members[k] = ids
	}
}

func (f *serviceFake) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)

	var body map[string]map[string]interface{}
	if r.Method == http.MethodPost || r.Method == http.MethodPatch {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			f.t.Errorf("undecodable %s %s body: %v", r.Method, r.URL.Path, err)
		}
	}
	notFound := func() {
		w.WriteHeader(http.StatusNotFound)
		json.NewEncoder(w).Encode(map[string]string{"error": "Not found"})
	}

	switch {
	case r.URL.Path == "/api/v1/services" && r.Method == http.MethodGet:
		rows := []map[string]interface{}{}
		q := strings.ToLower(r.URL.Query().Get("q"))
		for _, s := range f.rows {
			if strings.Contains(strings.ToLower(s.name), q) {
				row := s.json()
				if f.hideHostGroupIDs {
					row["host_group_id"] = nil
				}
				rows = append(rows, row)
			}
		}
		json.NewEncoder(w).Encode(map[string]interface{}{"services": rows, "meta": map[string]int{
			"current_page": 1, "total_pages": 1, "total_count": len(rows), "per_page": 100,
		}})

	case r.URL.Path == "/api/v1/services" && r.Method == http.MethodPost:
		f.writes = append(f.writes, body["service"])
		s := f.addLocked("", nil)
		f.apply(s, body["service"])
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]interface{}{"service": s.json()})

	case strings.HasPrefix(r.URL.Path, "/api/v1/services/"):
		id := strings.TrimPrefix(r.URL.Path, "/api/v1/services/")
		s := f.find(func(s *fakeService) bool { return s.id == id })
		if s == nil {
			notFound()
			return
		}
		switch r.Method {
		case http.MethodDelete:
			f.remove(s)
			w.WriteHeader(http.StatusNoContent)
			return
		case http.MethodPatch:
			f.writes = append(f.writes, body["service"])
			f.apply(s, body["service"])
		}
		w.Header().Set("ETag", `"svc"`)
		json.NewEncoder(w).Encode(map[string]interface{}{"service": s.json()})

	default:
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		notFound()
	}
}

func servicePlanTest(t *testing.T) *serviceFake {
	t.Helper()
	f := newServiceFake(t)
	planTest(t, f.handler)
	return f
}

// The way out of fivenines_host_group, gone since v0.29.0: a `moved` block
// from a host group a v0.27.x or v0.28.x state still holds must adopt the
// service the group already is, although this provider no longer registers
// the type. A plan that destroys the group and creates a service would delete
// the container the dashboard, status pages and incidents point at.
func TestServicePlan_MovedFromHostGroupAdoptsTheService(t *testing.T) {
	f := servicePlanTest(t)
	// The group the old state names, with hosts joined outside Terraform: the
	// move must leave them where they are, not plan them away.
	f.add("Production", map[string][]string{"host_ids": {svcHost1}})
	dir := t.TempDir()

	moved := providerConfig + `
moved {
  from = fivenines_host_group.prod
  to   = fivenines_service.prod
}

resource "fivenines_service" "prod" {
  name = "Production"
}`

	resource.Test(t, resource.TestCase{
		// A fresh provider per Terraform run, as the CLI starts one: the move
		// must find a configured client without one left over from a step.
		ProtoV6ProviderFactories: freshProviderFactories(),
		WorkingDir:               dir,
		Steps: []resource.TestStep{
			{
				PreConfig: func() { seedLegacyState(t, dir, v028HostGroup("prod", 7, "Production")) },
				Config:    moved,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("fivenines_service.prod", plancheck.ResourceActionNoop),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_service.prod", "id", "0f2f1e9e-5b3a-4f6e-9a6a-000000000007"),
					resource.TestCheckResourceAttr("fivenines_service.prod", "host_group_id", "7"),
					resource.TestCheckResourceAttr("fivenines_service.prod", "host_ids.#", "1"),
					resource.TestCheckTypeSetElemAttr("fivenines_service.prod", "host_ids.*", svcHost1),
				),
			},
			{
				PreConfig: func() {
					if got := legacyStateResources(t, dir); !slices.Equal(got, []string{"fivenines_service.prod"}) {
						t.Errorf("state after the move holds %v, want only the service", got)
					}
					// Checked here: the post-test destroy deletes the service.
					if n := f.countCalls("POST /api/v1/services"); n != 0 {
						t.Errorf("the move created a service (%d POST)", n)
					}
					if n := f.countCalls("DELETE "); n != 0 {
						t.Errorf("the move deleted something (%d DELETE)", n)
					}
				},
				Config:   moved,
				PlanOnly: true,
			},
		},
	})
}

// A moved block whose host group the API no longer reports fails the plan with
// the import recipe, rather than planning a create, and leaves the state as it
// was.
func TestServicePlan_MovedFromUnknownHostGroupFailsWithTheRecipe(t *testing.T) {
	f := servicePlanTest(t)
	f.add("Production", nil)
	f.hideHostGroupIDs = true
	dir := t.TempDir()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: freshProviderFactories(),
		WorkingDir:               dir,
		Steps: []resource.TestStep{
			{
				PreConfig: func() { seedLegacyState(t, dir, v028HostGroup("prod", 7, "Production")) },
				Config: providerConfig + `
moved {
  from = fivenines_host_group.prod
  to   = fivenines_service.prod
}

resource "fivenines_service" "prod" {
  name = "Production"
}`,
				ExpectError: regexp.MustCompile(`(?s)No service reports host_group_id 7.*terraform\s+state\s+rm`),
			},
			// The failed move changed nothing: the state still holds the host
			// group. Then forget it, so the post-test destroy has nothing to do.
			{
				PreConfig: func() {
					if got := legacyStateResources(t, dir); !slices.Equal(got, []string{"fivenines_host_group.prod"}) {
						t.Errorf("state after the failed move holds %v, want the host group alone", got)
					}
					seedLegacyState(t, dir)
				},
				Config: providerConfig,
			},
		},
	})

	if n := f.countCalls("POST /api/v1/services"); n != 0 {
		t.Errorf("the failed move created a service (%d POST)", n)
	}
}

// Why the recipe for Terraform older than 1.8 (which has no cross-type move)
// is `terraform state rm` and not a `removed` block: Terraform reads the state
// entry before it forgets it, and cannot without the provider's schema for the
// type, which this provider no longer has. Nothing is destroyed; the plan
// fails. If a Terraform release learns to forget such an entry, this test
// fails and the recipe can offer the block again.
func TestServicePlan_RemovedBlockCannotForgetAHostGroup(t *testing.T) {
	f := servicePlanTest(t)
	dir := t.TempDir()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: freshProviderFactories(),
		WorkingDir:               dir,
		Steps: []resource.TestStep{
			{
				PreConfig: func() { seedLegacyState(t, dir, v028HostGroup("prod", 7, "Production")) },
				Config: providerConfig + `
removed {
  from = fivenines_host_group.prod
  lifecycle {
    destroy = false
  }
}`,
				ExpectError: regexp.MustCompile(`no schema available for fivenines_host_group.prod`),
			},
			// What `terraform state rm` leaves, so the post-test destroy has
			// nothing to do.
			{
				PreConfig: func() { seedLegacyState(t, dir) },
				Config:    providerConfig,
			},
		},
	})

	if n := len(f.calls); n != 0 {
		t.Errorf("a refused plan reached the API: %v", f.calls)
	}
}

// Configured member sets: created as configured, stable on a re-plan, changed
// one list at a time, emptied by `[]`, and left alone on the server once the
// attribute is removed from the configuration.
func TestServicePlan_ConfiguredMembersLifecycle(t *testing.T) {
	f := servicePlanTest(t)

	cfg := func(members string) string {
		return providerConfig + `
resource "fivenines_service" "web" {
  name        = "Web"
  description = "Public web tier"
` + members + `
}`
	}
	both := cfg(`  host_ids = ["` + svcHost1 + `", "` + svcHost2 + `"]
  task_ids = ["` + svcTask + `"]`)
	one := cfg(`  host_ids = ["` + svcHost1 + `"]
  task_ids = ["` + svcTask + `"]`)
	emptied := cfg(`  host_ids = []
  task_ids = ["` + svcTask + `"]`)
	unset := cfg(`  task_ids = ["` + svcTask + `"]`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: both,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_service.web", "host_ids.#", "2"),
					resource.TestCheckResourceAttr("fivenines_service.web", "task_ids.#", "1"),
					resource.TestCheckResourceAttr("fivenines_service.web", "uptime_monitor_ids.#", "0"),
					resource.TestCheckResourceAttr("fivenines_service.web", "network_device_ids.#", "0"),
					resource.TestCheckResourceAttr("fivenines_service.web", "description", "Public web tier"),
					func(*terraform.State) error {
						// Unset lists are not sent, so the API keeps (here: has)
						// nothing there rather than being told [].
						w := f.lastWrite()
						for _, k := range []string{"uptime_monitor_ids", "network_device_ids"} {
							if _, sent := w[k]; sent {
								return fmt.Errorf("create sent unconfigured %s: %v", k, w)
							}
						}
						return nil
					},
				),
			},
			{Config: both, PlanOnly: true},
			{
				Config: one,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_service.web", "host_ids.#", "1"),
					resource.TestCheckTypeSetElemAttr("fivenines_service.web", "host_ids.*", svcHost1),
				),
			},
			{Config: one, PlanOnly: true},
			{
				Config: emptied,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_service.web", "host_ids.#", "0"),
					func(*terraform.State) error {
						if got, sent := f.lastWrite()["host_ids"]; !sent || len(got.([]interface{})) != 0 {
							return fmt.Errorf("an explicit [] must be sent to empty the list, got %#v (sent=%t)", got, sent)
						}
						return nil
					},
				),
			},
			{Config: emptied, PlanOnly: true},
			{
				// Members joined out of band, then host_ids leaves the
				// configuration: Terraform stops managing it, so the next apply
				// neither sends it nor plans it away.
				PreConfig: func() {
					f.setMembers(f.rows[0].id, "host_ids", []string{svcHost2})
				},
				Config: unset,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_service.web", "host_ids.#", "1"),
					resource.TestCheckTypeSetElemAttr("fivenines_service.web", "host_ids.*", svcHost2),
				),
			},
			{Config: unset, PlanOnly: true},
		},
	})
}

// A service whose lists are all unset follows the server: membership written
// from elsewhere (an instance's service_ids, the dashboard) reads back with no
// diff, and a rename does not send the lists.
func TestServicePlan_UnsetMembersFollowTheServer(t *testing.T) {
	f := servicePlanTest(t)

	cfg := func(name string) string {
		return providerConfig + `
resource "fivenines_service" "db" {
  name = "` + name + `"
}`
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg("Databases"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_service.db", "host_ids.#", "0"),
					resource.TestCheckNoResourceAttr("fivenines_service.db", "description"),
					resource.TestCheckResourceAttrSet("fivenines_service.db", "host_group_id"),
				),
			},
			{
				PreConfig: func() { f.setMembers(f.rows[0].id, "host_ids", []string{svcHost1, svcHost2}) },
				Config:    cfg("Databases"),
				PlanOnly:  true,
			},
			{
				Config: cfg("Primary databases"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_service.db", "name", "Primary databases"),
					resource.TestCheckResourceAttr("fivenines_service.db", "host_ids.#", "2"),
					func(*terraform.State) error {
						for _, k := range memberKeys {
							if _, sent := f.lastWrite()[k]; sent {
								return fmt.Errorf("a rename sent unconfigured %s", k)
							}
						}
						return nil
					},
				),
			},
			{Config: cfg("Primary databases"), PlanOnly: true},
			{
				ResourceName:      "fivenines_service.db",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// The API drops an id it will not store. The apply must still complete (the
// plan's set is recorded, not the API's, so Terraform does not reject the
// result) and the next plan shows the diff that says so.
func TestServicePlan_DroppedMemberCompletesTheApplyAndPlansADiff(t *testing.T) {
	servicePlanTest(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerConfig + `
resource "fivenines_service" "web" {
  name     = "Web"
  host_ids = ["` + svcHost1 + `", "` + svcForeign + `"]
}`,
			Check:              resource.TestCheckResourceAttr("fivenines_service.web", "host_ids.#", "2"),
			ExpectNonEmptyPlan: true,
		}},
	})
}

// A host group's integer id in a member list is the mistake a migration
// invites; it fails at plan time, before the API is called.
func TestServicePlan_NonUUIDMemberIsRefusedAtPlanTime(t *testing.T) {
	f := servicePlanTest(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerConfig + `
resource "fivenines_service" "web" {
  name     = "Web"
  host_ids = ["42"]
}`,
			ExpectError: regexp.MustCompile(`must be a lowercase UUID`),
		}},
	})
	if n := f.countCalls("POST "); n != 0 {
		t.Errorf("a refused plan reached the API (%d POST)", n)
	}
}

// fivenines_service reads one service by name, case-insensitively, and keeps
// the configured spelling; it refuses a config that sets both keys or neither.
func TestServicePlan_DataSourceLooksUpByNameOrID(t *testing.T) {
	f := servicePlanTest(t)
	svc := f.add("Checkout", map[string][]string{"host_ids": {svcHost1}})
	f.add("Checkout API", nil)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + `
data "fivenines_service" "by_name" {
  name = "checkout"
}

data "fivenines_service" "by_id" {
  id = "` + svc.id + `"
}

data "fivenines_services" "all" {
  query = "checkout"
}`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.fivenines_service.by_name", "id", svc.id),
					resource.TestCheckResourceAttr("data.fivenines_service.by_name", "name", "checkout"),
					resource.TestCheckResourceAttr("data.fivenines_service.by_name", "host_ids.#", "1"),
					resource.TestCheckResourceAttr("data.fivenines_service.by_id", "name", "Checkout"),
					resource.TestCheckResourceAttr("data.fivenines_service.by_id", "host_group_id", strconv.FormatInt(svc.hostGroupID, 10)),
					resource.TestCheckResourceAttr("data.fivenines_services.all", "services.#", "2"),
				),
			},
		},
	})
}

// The lookup keys are exclusive, which only a real plan checks (ValidateConfig
// never runs in a unit test that calls Read).
func TestServicePlan_DataSourceNeedsExactlyOneKey(t *testing.T) {
	f := servicePlanTest(t)
	svc := f.add("Checkout", nil)

	for name, cfg := range map[string]string{
		"neither": `data "fivenines_service" "x" {}`,
		"both": `data "fivenines_service" "x" {
  id   = "` + svc.id + `"
  name = "Checkout"
}`,
	} {
		t.Run(name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config:      providerConfig + cfg,
					ExpectError: regexp.MustCompile(`Exactly one of these attributes must be configured`),
				}},
			})
		})
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerConfig + `
data "fivenines_service" "missing" {
  name = "Nope"
}`,
			ExpectError: regexp.MustCompile(`No service named "Nope"`),
		}},
	})
}
