package provider_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

// alertFake models the server's alert write (PUT /api/v1/workflows/{id}/alert)
// where it shapes what fivenines_alert reads back: the alert is "compiled" into
// a read back that fills in what was left out (ids, schema_version, a default
// reminder loop), drops `only_if_unacknowledged: false` (#59), and sorts the
// destinations by id, with fresh ids drawn in DESCENDING order so a list
// written without ids always reads back reversed. Every write moves the ETag,
// a stale If-Match is a 412, and a draft becomes active on its first publish.
type alertFake struct {
	mu        sync.Mutex
	exists    bool
	name      string
	status    string
	interval  int64
	managedBy any
	stamp     int
	versions  map[int64]map[string]any
	published int64
	nextID    int
	// refusal, when set, makes the published version read `alert: null`.
	refusal map[string]any
	// raceOnWrite simulates a publish made by someone else between the
	// refresh and the write: the next PUT finds the ETag moved.
	raceOnWrite bool
	// publishOnActivate, when set, is a publish made by someone else while
	// the apply activates the alert (between its refresh and its end).
	publishOnActivate func(read map[string]any)

	puts, patches, deletes int
	ifMatches              []string
}

func newAlertFake() *alertFake {
	return &alertFake{versions: map[int64]map[string]any{}, nextID: 999}
}

func (f *alertFake) etag() string { return fmt.Sprintf(`"w%d.s0"`, f.stamp) }

func (f *alertFake) workflow() map[string]any {
	var published any
	if f.published != 0 {
		published = f.published
	}
	return map[string]any{
		"id": 42, "name": f.name, "status": f.status, "interval_seconds": f.interval,
		"published_version_id": published, "managed_by": f.managedBy,
		"created_at": "2026-01-01T00:00:00Z", "updated_at": fmt.Sprintf("2026-01-01T00:00:%02dZ", f.stamp%60),
	}
}

// publish stores a read back as a new version, as the Publisher does.
func (f *alertFake) publish(read map[string]any) {
	id := int64(len(f.versions) + 10)
	f.versions[id] = read
	f.published = id
	f.stamp++
	if f.status == "draft" {
		f.status = "active"
	}
}

// compile is the fake's grammar: what the server fills in and reorders.
func (f *alertFake) compile(alert map[string]any) map[string]any {
	read := deepCopyJSON(alert).(map[string]any)
	if _, ok := read["schema_version"]; !ok {
		read["schema_version"] = 1
	}
	if read["kind"] == "incident" && read["reminders"] == nil {
		read["reminders"] = map[string]any{"mode": "loop", "data": map[string]any{"schedule_type": "backoff"}}
	}
	f.fill(read)
	if levels, ok := read["levels"].([]any); ok {
		for _, level := range levels {
			for _, route := range asList(asMap(level)["routes"]) {
				sortByID(asMap(route), "alert")
			}
		}
	}
	if recovery := asMap(read["recovery"]); recovery != nil {
		sortByID(recovery, "destinations")
	}
	return read
}

// fill gives every step (an object with a type) an id, and drops the
// only_if_unacknowledged default.
func (f *alertFake) fill(v any) {
	switch t := v.(type) {
	case map[string]any:
		if _, isStep := t["type"]; isStep {
			if _, ok := t["id"]; !ok {
				t["id"] = fmt.Sprintf("n%03d", f.nextID)
				f.nextID--
			}
		}
		if b, ok := t["only_if_unacknowledged"].(bool); ok && !b {
			delete(t, "only_if_unacknowledged")
		}
		for _, item := range t {
			f.fill(item)
		}
	case []any:
		for _, item := range t {
			f.fill(item)
		}
	}
}

// refused is the fake's "Not kept as sent": a key the grammar does not know
// (`levle`), and #59's flag on an alert with no incident.
func refused(alert map[string]any) string {
	if _, ok := alert["levle"]; ok {
		return "Not kept as sent: levle. The alert reads that part back otherwise: a key or a value it does not use, or more entries than it uses, is left out. Write the alert as a version's `alert` reads."
	}
	if alert["kind"] == "no_incident" {
		for i, d := range asList(asMap(alert["recovery"])["destinations"]) {
			if asMap(d)["only_if_unacknowledged"] == true {
				return fmt.Sprintf("Not kept as sent: recovery.destinations[%d].only_if_unacknowledged. The alert reads that part back otherwise.", i)
			}
		}
	}
	return ""
}

func (f *alertFake) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/workflows")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Request-Id", "req-fake")

	preconditionFailed := func() bool {
		ifMatch := r.Header.Get("If-Match")
		f.ifMatches = append(f.ifMatches, r.Method+" "+ifMatch)
		if ifMatch != "" && ifMatch != f.etag() {
			w.WriteHeader(http.StatusPreconditionFailed)
			_, _ = io.WriteString(w, `{"error":"Precondition failed. The resource has been modified.","request_id":"req-412"}`)
			return true
		}
		return false
	}

	switch {
	case r.Method == http.MethodPost && path == "":
		var body struct {
			Workflow map[string]any `json:"workflow"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.exists, f.status, f.interval, f.published = true, "draft", 60, 0
		f.name, _ = body.Workflow["name"].(string)
		f.managedBy = body.Workflow["managed_by"]
		f.versions = map[int64]map[string]any{}
		f.stamp++
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"workflow": f.workflow()})
	case !f.exists:
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":"not found"}`)
	case r.Method == http.MethodPut && path == "/42/alert":
		f.puts++
		if f.raceOnWrite {
			f.raceOnWrite = false
			f.publish(f.versions[f.published])
		}
		if preconditionFailed() {
			return
		}
		dec := json.NewDecoder(r.Body)
		dec.UseNumber()
		var body map[string]any
		_ = dec.Decode(&body)
		alert := asMap(body["alert"])
		if why := refused(alert); why != "" {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]any{"errors": []string{why}})
			return
		}
		if n, ok := body["interval_seconds"].(json.Number); ok {
			f.interval, _ = n.Int64()
		}
		if v, sent := body["managed_by"]; sent {
			f.managedBy = v
		}
		f.publish(f.compile(alert))
		w.Header().Set("ETag", f.etag())
		_ = json.NewEncoder(w).Encode(map[string]any{"workflow": f.workflow(), "version": f.version(f.published)})
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/42/versions/"):
		id, _ := strconv.ParseInt(strings.TrimPrefix(path, "/42/versions/"), 10, 64)
		_ = json.NewEncoder(w).Encode(map[string]any{"version": f.version(id)})
	case r.Method == http.MethodGet && path == "/42":
		w.Header().Set("ETag", f.etag())
		_ = json.NewEncoder(w).Encode(map[string]any{"workflow": f.workflow()})
	case r.Method == http.MethodPatch && path == "/42":
		f.patches++
		if preconditionFailed() {
			return
		}
		var body struct {
			Workflow map[string]any `json:"workflow"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if name, ok := body.Workflow["name"].(string); ok {
			f.name = name
		}
		if v, sent := body.Workflow["managed_by"]; sent {
			f.managedBy = v
		}
		f.stamp++
		w.Header().Set("ETag", f.etag())
		_ = json.NewEncoder(w).Encode(map[string]any{"workflow": f.workflow()})
	case r.Method == http.MethodPost && path == "/42/pause":
		f.status = "paused"
		f.stamp++
		_ = json.NewEncoder(w).Encode(map[string]any{"workflow": f.workflow()})
	case r.Method == http.MethodPost && path == "/42/activate":
		if change := f.publishOnActivate; change != nil {
			f.publishOnActivate = nil
			read := deepCopyJSON(f.versions[f.published]).(map[string]any)
			change(read)
			f.publish(read)
		}
		f.status = "active"
		f.stamp++
		_ = json.NewEncoder(w).Encode(map[string]any{"workflow": f.workflow()})
	case r.Method == http.MethodDelete && path == "/42":
		f.deletes++
		f.status = "archived"
		_ = json.NewEncoder(w).Encode(map[string]any{"workflow": f.workflow()})
	default:
		http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
	}
}

func (f *alertFake) version(id int64) map[string]any {
	if f.refusal != nil {
		return map[string]any{"id": id, "alert": nil, "alert_refusal": f.refusal}
	}
	return map[string]any{"id": id, "alert": f.versions[id], "alert_refusal": nil}
}

// edit is a change made in the dashboard: a new version, a new ETag.
func (f *alertFake) edit(change func(read map[string]any)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	read := deepCopyJSON(f.versions[f.published]).(map[string]any)
	change(read)
	f.publish(read)
}

// seed publishes an alert made outside Terraform, unmarked, for an import.
func (f *alertFake) seed(alertJSON string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var alert map[string]any
	dec := json.NewDecoder(strings.NewReader(alertJSON))
	dec.UseNumber()
	_ = dec.Decode(&alert)
	f.exists, f.status, f.interval, f.name, f.managedBy = true, "draft", 60, "tf-acc-alert", nil
	f.publish(f.compile(alert))
	f.status = "paused"
}

func (f *alertFake) counts() (puts, patches, deletes int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.puts, f.patches, f.deletes
}

func (f *alertFake) readBack() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.versions[f.published]
}

func asMap(v any) map[string]any { m, _ := v.(map[string]any); return m }
func asList(v any) []any         { l, _ := v.([]any); return l }

func sortByID(parent map[string]any, key string) {
	list := asList(parent[key])
	sort.SliceStable(list, func(i, j int) bool {
		return fmt.Sprint(asMap(list[i])["id"]) < fmt.Sprint(asMap(list[j])["id"])
	})
}

func deepCopyJSON(v any) any {
	b, _ := json.Marshal(v)
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.UseNumber()
	var out any
	_ = dec.Decode(&out)
	return out
}

// planAlert is a two-level alert with a recovery: Slack every time, email
// only if nobody acknowledged (#59), and `false` written explicitly on the
// Slack one, which the server reads back absent.
const planAlert = `{
  kind    = "incident"
  trigger = { type = "host_status", data = {} }
  scope   = { data = { condition_type = "all_hosts" } }
  levels = [
    {
      start  = { kind = "with_alert" }
      routes = [{ alert = [
        { type = "webhook_notification", data = { integration_id = 1 } },
        { type = "webhook_notification", data = { integration_id = 2 } },
      ] }]
    },
    {
      start  = { kind = "after", delay = { data = { duration_seconds = 900 } } }
      routes = [{ alert = [{ type = "webhook_notification", data = { integration_id = 3 } }] }]
    },
  ]
  recovery = { destinations = [
    { type = "webhook_notification", data = { integration_id = 1 }, only_if_unacknowledged = false },
    { type = "webhook_notification", data = { integration_id = 2 }, only_if_unacknowledged = true },
  ] }
}`

func alertPlanConfig(name, alert, extra string) string {
	return providerConfig + fmt.Sprintf(`
resource "fivenines_alert" "test" {
  name       = %q
  alert_json = jsonencode(%s)
%s}
`, name, alert, extra)
}

// The headline rule: the state keeps the configured alert while the server
// reads every configured value back, so the plan after the create is empty
// even though the read back holds ids, a default reminder loop, reordered
// destinations and no `only_if_unacknowledged = false`.
func TestAlertPlan_CreateThenEmptyPlan(t *testing.T) {
	fake := newAlertFake()
	planTest(t, fake.serve)
	cfg := alertPlanConfig("tf-acc-alert", planAlert, "")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: cfg,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("fivenines_alert.test", "id", "42"),
				// The publish activated the draft; `active` defaults to false.
				resource.TestCheckResourceAttr("fivenines_alert.test", "active", "false"),
				resource.TestCheckResourceAttr("fivenines_alert.test", "status", "paused"),
				resource.TestCheckResourceAttr("fivenines_alert.test", "managed_by", "terraform"),
				resource.TestCheckResourceAttr("fivenines_alert.test", "interval_seconds", "60"),
				resource.TestCheckResourceAttrSet("fivenines_alert.test", "published_version_id"),
				resource.TestMatchResourceAttr("fivenines_alert.test", "alert_read_json", regexp.MustCompile(`"id":"n\d{3}"`)),
			),
		}, {
			Config:   cfg,
			PlanOnly: true,
		}},
	})
	if puts, _, _ := fake.counts(); puts != 1 {
		t.Errorf("%d alert writes, want 1", puts)
	}
	// The read back really did differ from what was sent: the destinations
	// were reversed and the false dropped.
	read := fake.readBack()
	dests := asList(asMap(read["recovery"])["destinations"])
	if len(dests) != 2 || asMap(asMap(dests[0])["data"])["integration_id"] != json.Number("2") {
		t.Fatalf("fixture: the fake should have reversed the destinations, got %v", dests)
	}
	if _, ok := asMap(dests[1])["only_if_unacknowledged"]; ok {
		t.Fatal("fixture: the fake should have dropped only_if_unacknowledged = false")
	}
}

// Changing one destination publishes one new version, under the ETag the
// refresh read, and plans nothing after. A rename alone publishes nothing.
func TestAlertPlan_UpdateOneDestination(t *testing.T) {
	fake := newAlertFake()
	planTest(t, fake.serve)
	changed := strings.Replace(planAlert, "integration_id = 3", "integration_id = 4", 1)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: alertPlanConfig("tf-acc-alert", planAlert, "")},
			{
				Config: alertPlanConfig("tf-acc-alert", changed, "  interval_seconds = 120\n  active = true\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("fivenines_alert.test", plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_alert.test", "interval_seconds", "120"),
					resource.TestCheckResourceAttr("fivenines_alert.test", "status", "active"),
					resource.TestMatchResourceAttr("fivenines_alert.test", "alert_read_json", regexp.MustCompile(`"integration_id":4`)),
				),
			},
			{
				Config: alertPlanConfig("tf-acc-alert-renamed", changed, "  interval_seconds = 120\n  active = true\n"),
				Check:  resource.TestCheckResourceAttr("fivenines_alert.test", "name", "tf-acc-alert-renamed"),
			},
		},
	})
	puts, patches, _ := fake.counts()
	if puts != 2 || patches != 1 {
		t.Errorf("%d alert writes and %d patches, want 2 and 1", puts, patches)
	}
	// The create's write has no ETag to send; every write after it does.
	for _, m := range fake.ifMatches[1:] {
		if strings.HasSuffix(m, " ") {
			t.Errorf("an update wrote without If-Match: %v", fake.ifMatches)
		}
	}
}

// An edit made in the dashboard shows as drift, both a changed value and an
// added destination (which keeps every configured value, so only the
// comparison with the recorded read back sees it). The apply puts the
// configured alert back, and the plan after is empty.
func TestAlertPlan_DashboardEditShowsAsDrift(t *testing.T) {
	edits := map[string]func(read map[string]any){
		"a destination changed": func(read map[string]any) {
			level := asMap(asList(read["levels"])[1])
			step := asMap(asList(asMap(asList(level["routes"])[0])["alert"])[0])
			step["data"] = map[string]any{"integration_id": json.Number("9")}
		},
		"a destination added": func(read map[string]any) {
			level := asMap(asList(read["levels"])[1])
			route := asMap(asList(level["routes"])[0])
			route["alert"] = append(asList(route["alert"]), map[string]any{
				"id": "dash", "type": "webhook_notification", "data": map[string]any{"integration_id": json.Number("9")},
			})
		},
		// Each level still holds what it held, so the configured alert is
		// kept: only the order of the two read backs tells.
		"the levels swapped": func(read map[string]any) {
			levels := asList(read["levels"])
			levels[0], levels[1] = levels[1], levels[0]
		},
		"only_if_unacknowledged unset": func(read map[string]any) {
			for _, d := range asList(asMap(read["recovery"])["destinations"]) {
				delete(asMap(d), "only_if_unacknowledged")
			}
		},
	}
	for name, edit := range edits {
		t.Run(name, func(t *testing.T) {
			fake := newAlertFake()
			planTest(t, fake.serve)
			cfg := alertPlanConfig("tf-acc-alert", planAlert, "")

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: cfg},
					{
						PreConfig:          func() { fake.edit(edit) },
						Config:             cfg,
						PlanOnly:           true,
						ExpectNonEmptyPlan: true,
					},
					{
						Config: cfg,
						ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction("fivenines_alert.test", plancheck.ResourceActionUpdate),
						}},
					},
				},
			})
			if puts, _, _ := fake.counts(); puts != 2 {
				t.Errorf("%d alert writes, want 2: the create and the one that undid the edit", puts)
			}
			if strings.Contains(fmt.Sprint(fake.readBack()), "dash") {
				t.Error("the apply left the dashboard's destination in place")
			}
		})
	}
}

// After an import, the state holds the server's read back. A configuration
// that writes less (no ids) plans one in-place update, which publishes it once
// and marks the alert; then nothing. A configuration that is the read back
// verbatim plans nothing at all (save the managed_by mark).
func TestAlertPlan_Import(t *testing.T) {
	const seeded = `{"kind":"incident","trigger":{"type":"host_status","data":{}},"scope":{"data":{"condition_type":"all_hosts"}},
	  "levels":[{"start":{"kind":"with_alert"},"routes":[{"alert":[{"type":"webhook_notification","data":{"integration_id":1}}]}]}]}`
	const minimal = `{
  kind    = "incident"
  trigger = { type = "host_status", data = {} }
  scope   = { data = { condition_type = "all_hosts" } }
  levels  = [{ start = { kind = "with_alert" }, routes = [{ alert = [{ type = "webhook_notification", data = { integration_id = 1 } }] }] }]
}`

	t.Run("a configuration without ids", func(t *testing.T) {
		fake := newAlertFake()
		fake.seed(seeded)
		planTest(t, fake.serve)
		cfg := alertPlanConfig("tf-acc-alert", minimal, "")

		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					Config:             cfg,
					ResourceName:       "fivenines_alert.test",
					ImportState:        true,
					ImportStateId:      "42",
					ImportStatePersist: true,
				},
				{
					Config: cfg,
					ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("fivenines_alert.test", plancheck.ResourceActionUpdate),
					}},
					Check: resource.TestCheckResourceAttr("fivenines_alert.test", "managed_by", "terraform"),
				},
				{Config: cfg, PlanOnly: true},
			},
		})
		if puts, _, _ := fake.counts(); puts != 1 {
			t.Errorf("%d alert writes, want 1", puts)
		}
	})

	t.Run("the read back verbatim", func(t *testing.T) {
		fake := newAlertFake()
		fake.seed(seeded)
		fake.managedBy = "terraform"
		planTest(t, fake.serve)
		read, _ := json.Marshal(fake.readBack())
		cfg := providerConfig + fmt.Sprintf(`
resource "fivenines_alert" "test" {
  name       = "tf-acc-alert"
  alert_json = %s
}
`, jsonHCL(string(read)))

		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					Config:             cfg,
					ResourceName:       "fivenines_alert.test",
					ImportState:        true,
					ImportStateId:      "42",
					ImportStatePersist: true,
				},
				{Config: cfg, PlanOnly: true},
			},
		})
		if puts, patches, _ := fake.counts(); puts != 0 || patches != 0 {
			t.Errorf("%d alert writes and %d patches, want none", puts, patches)
		}
	})

	// The same, on an alert made in the dashboard (unmarked): the one update
	// marks it with a PATCH and publishes nothing.
	t.Run("the read back verbatim, unmarked", func(t *testing.T) {
		fake := newAlertFake()
		fake.seed(seeded)
		planTest(t, fake.serve)
		read, _ := json.Marshal(fake.readBack())
		cfg := providerConfig + fmt.Sprintf(`
resource "fivenines_alert" "test" {
  name       = "tf-acc-alert"
  alert_json = %s
}
`, jsonHCL(string(read)))

		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					Config:             cfg,
					ResourceName:       "fivenines_alert.test",
					ImportState:        true,
					ImportStateId:      "42",
					ImportStatePersist: true,
				},
				{
					Config: cfg,
					ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("fivenines_alert.test", plancheck.ResourceActionUpdate),
					}},
					Check: resource.TestCheckResourceAttr("fivenines_alert.test", "managed_by", "terraform"),
				},
				{Config: cfg, PlanOnly: true},
			},
		})
		if puts, patches, _ := fake.counts(); puts != 0 || patches != 1 {
			t.Errorf("%d alert writes and %d patches, want 0 and 1", puts, patches)
		}
	})
}

// A publish made between the refresh and the write is a 412, with what to do,
// and nothing is written.
func TestAlertPlan_ConcurrentPublishIs412(t *testing.T) {
	fake := newAlertFake()
	planTest(t, fake.serve)
	changed := strings.Replace(planAlert, "integration_id = 3", "integration_id = 4", 1)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: alertPlanConfig("tf-acc-alert", planAlert, "")},
			{
				PreConfig:   func() { fake.mu.Lock(); fake.raceOnWrite = true; fake.mu.Unlock() },
				Config:      alertPlanConfig("tf-acc-alert", changed, ""),
				ExpectError: regexp.MustCompile(`(?s)Alert published since the last refresh.*Refresh and apply\s+again.*req-412`),
			},
		},
	})
	if strings.Contains(fmt.Sprint(fake.readBack()), "integration_id:4") {
		t.Error("the stale write published")
	}
}

// Each line of a 422's `errors` is its own diagnostic, a "Not kept as sent" one
// on alert_json. On create nothing was published, so the draft is archived and
// nothing lands in state.
func TestAlertPlan_NotKeptAsSent(t *testing.T) {
	cases := map[string]struct {
		alert string
		want  string
	}{
		"an unknown key": {
			alert: strings.Replace(planAlert, `kind    = "incident"`, "kind = \"incident\"\n  levle = 1", 1),
			want:  `Not kept as sent: levle`,
		},
		// #59: nothing to acknowledge on an alert that opens no incident.
		"only_if_unacknowledged on no_incident": {
			alert: strings.Replace(planAlert, `kind    = "incident"`, `kind = "no_incident"`, 1),
			want:  `Not kept as sent: recovery\.destinations\[1\]\.only_if_unacknowledged`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			fake := newAlertFake()
			planTest(t, fake.serve)
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config:      alertPlanConfig("tf-acc-alert", tc.alert, ""),
					ExpectError: regexp.MustCompile(`(?s)Alert not kept as sent.*` + tc.want + `.*req-fake`),
				}},
			})
			if _, _, deletes := fake.counts(); deletes != 1 {
				t.Errorf("%d deletes: the unpublished draft should have been archived", deletes)
			}
		})
	}
}

// A published version that does not read as an alert belongs to
// fivenines_workflow: importing it says so, with the refusal's code.
func TestAlertPlan_AlertNullIsAnError(t *testing.T) {
	fake := newAlertFake()
	fake.seed(`{"kind":"incident"}`)
	fake.refusal = map[string]any{"code": "several_scopes", "message": "The alert page reads one scope.", "node_id": "c2"}
	planTest(t, fake.serve)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config:        alertPlanConfig("tf-acc-alert", `{ kind = "incident" }`, ""),
			ResourceName:  "fivenines_alert.test",
			ImportState:   true,
			ImportStateId: "42",
			ExpectError:   regexp.MustCompile(`(?s)alert_refusal.code "several_scopes".*node\s+"c2".*fivenines_workflow`),
		}},
	})
}

// alert_json must be one JSON object: refused by the plan itself (the
// validator's wording, not the apply's), before anything is created.
func TestAlertPlan_AlertJSONMustBeAnObject(t *testing.T) {
	fake := newAlertFake()
	planTest(t, fake.serve)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config:      providerConfig + "resource \"fivenines_alert\" \"test\" {\n  name = \"tf-acc-alert\"\n  alert_json = jsonencode([1])\n}\n",
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`Invalid alert_json(?s:.*)alert_json must be one JSON object`),
		}},
	})
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.exists {
		t.Error("the refused plan created a workflow")
	}
}
