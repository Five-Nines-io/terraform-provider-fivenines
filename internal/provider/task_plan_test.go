package provider_test

import (
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

// #8's headline claim is that schedule_type updates IN PLACE: the API permits it
// on PATCH, so the RequiresReplace plan modifier that used to guard it is gone.
// Only a plan test can hold that line. The unit tests drive Create and Update
// directly, so a RequiresReplace reintroduced on the attribute would leave every
// one of them green while every practitioner switching a task from cron to
// interval silently destroys it — and a task replacement issues a NEW ping_key,
// so every deployed job keeps pinging a URL that no longer exists.

// taskAPI is a fake tasks endpoint that remembers the last PATCH body, so the
// tests can assert both the plan Terraform produced and the request it caused.
type taskAPI struct {
	mu sync.Mutex

	name            string
	scheduleType    string
	schedule        interface{}
	intervalSeconds interface{}
	status          string

	// The ping state (#67): moved only by ping(), the way POST /ping/:key and
	// POST /ping/:key/fail move it server-side, never by an API write.
	lastPingAt        interface{}
	lastOutcome       string
	lastFailureAt     interface{}
	lastFailureReason interface{}

	patches []map[string]interface{}
	deletes int

	// onPatch runs under the lock when a PATCH arrives, before it is applied:
	// a ping landing between Terraform's plan and its apply.
	onPatch func()
}

func newTaskAPI(scheduleType string, schedule interface{}, intervalSeconds interface{}) *taskAPI {
	return &taskAPI{
		name:            "nightly backup",
		scheduleType:    scheduleType,
		schedule:        schedule,
		intervalSeconds: intervalSeconds,
		status:          "active",
		lastOutcome:     "unreported",
	}
}

// ping records a run the way Task#record_ping! does: the outcome follows the
// verb, and a failure stamps its time and its reason (nil for a bodyless
// /fail), which the next success leaves in place.
func (a *taskAPI) ping(at string, failed bool, reason interface{}) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.recordPing(at, failed, reason)
}

func (a *taskAPI) recordPing(at string, failed bool, reason interface{}) {
	a.lastPingAt = at
	if failed {
		a.lastOutcome = "failure"
		a.lastFailureAt = at
		a.lastFailureReason = reason
		return
	}
	a.lastOutcome = "success"
}

// monitoringStatus mirrors Task#monitoring_status server-side: it is DERIVED, not
// stored, and `paused` there is just the lifecycle column showing through. A fake
// that reports a fixed value would let the resource read a health it cannot get.
// The fake never goes late, so its ladder is paused > waiting > failed > ok.
func (a *taskAPI) monitoringStatus() string {
	switch {
	case a.status == "paused":
		return "paused"
	case a.lastPingAt == nil:
		return "waiting"
	case a.lastOutcome == "failure":
		return "failed"
	}
	return "ok"
}

func (a *taskAPI) body() map[string]interface{} {
	return map[string]interface{}{"task": map[string]interface{}{
		"id": "3cac0e44-0000-4000-8000-000000000001", "name": a.name,
		"schedule_type": a.scheduleType, "schedule": a.schedule,
		"interval_seconds": a.intervalSeconds, "time_zone": "UTC",
		"grace_period_minutes": 5, "status": a.status, "monitoring_status": a.monitoringStatus(),
		"ping_key": "8f14e45f-ceea-467a-9f3a-0000000000a1",
		"ping_url": "https://app.fivenines.io/ping/8f14e45f-ceea-467a-9f3a-0000000000a1",
		"fail_url": "https://app.fivenines.io/ping/8f14e45f-ceea-467a-9f3a-0000000000a1/fail",
		"host_id":  nil, "expected_ping_at": "2026-01-02T03:00:00Z", "last_ping_at": a.lastPingAt,
		"last_outcome": a.lastOutcome, "last_failure_at": a.lastFailureAt, "last_failure_reason": a.lastFailureReason,
		"created_at": "2026-01-01T00:00:00Z", "updated_at": "2026-01-01T00:00:00Z",
	}}
}

func (a *taskAPI) handler(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()

	switch {
	case r.Method == http.MethodDelete:
		a.deletes++
		w.WriteHeader(http.StatusNoContent)
		return
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/pause"):
		a.status = "paused"
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/resume"):
		a.status = "active"
	case r.Method == http.MethodPatch:
		if a.onPatch != nil {
			a.onPatch()
		}
		raw, _ := io.ReadAll(r.Body)
		var payload struct {
			Task map[string]interface{} `json:"task"`
		}
		json.Unmarshal(raw, &payload)
		a.patches = append(a.patches, payload.Task)
		if v, ok := payload.Task["name"].(string); ok {
			a.name = v
		}
		if v, ok := payload.Task["schedule_type"].(string); ok {
			a.scheduleType = v
		}
		if v, ok := payload.Task["schedule"]; ok {
			a.schedule = v
		}
		if v, ok := payload.Task["interval_seconds"]; ok {
			a.intervalSeconds = v
		}
	case r.Method == http.MethodPost:
		w.Header().Set("ETag", `"task"`)
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(a.body())
		return
	}

	w.Header().Set("ETag", `"task"`)
	json.NewEncoder(w).Encode(a.body())
}

// replaced reports whether the task was destroyed mid-run. Every test case ends
// with a teardown destroy, so exactly one DELETE is the clean outcome and a
// second one is the replacement this resource must not plan.
func (a *taskAPI) replaced() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.deletes > 1
}

func (a *taskAPI) lastPatch() map[string]interface{} {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.patches) == 0 {
		return nil
	}
	return a.patches[len(a.patches)-1]
}

// Switching cron -> interval must plan an Update, reach the API as a PATCH
// carrying the new schedule_type, and never destroy the task.
func TestTaskPlan_ScheduleTypeSwitchesInPlace(t *testing.T) {
	api := newTaskAPI("cron", "0 3 * * *", nil)
	planTest(t, api.handler)

	cron := providerConfig + `
resource "fivenines_task" "test" {
  name          = "nightly backup"
  schedule_type = "cron"
  schedule      = "0 3 * * *"
}`
	interval := providerConfig + `
resource "fivenines_task" "test" {
  name             = "nightly backup"
  schedule_type    = "interval"
  interval_seconds = 3600
}`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cron,
				Check:  resource.TestCheckResourceAttr("fivenines_task.test", "schedule_type", "cron"),
			},
			{
				Config: interval,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("fivenines_task.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_task.test", "schedule_type", "interval"),
					resource.TestCheckResourceAttr("fivenines_task.test", "interval_seconds", "3600"),
					// The ping key survives an in-place switch. Under the old
					// RequiresReplace it would not have, which is the whole cost
					// of getting this wrong.
					resource.TestCheckResourceAttr("fivenines_task.test", "ping_key", "8f14e45f-ceea-467a-9f3a-0000000000a1"),
				),
			},
		},
	})

	if api.replaced() {
		t.Error("switching schedule_type destroyed the task instead of updating it in place")
	}
	patch := api.lastPatch()
	if patch == nil {
		t.Fatal("expected the switch to reach the API as a PATCH")
	}
	if got := patch["schedule_type"]; got != "interval" {
		t.Errorf("expected schedule_type=interval in the PATCH body, got %v", got)
	}
	if got := patch["interval_seconds"]; got != float64(3600) {
		t.Errorf("expected interval_seconds=3600 in the PATCH body, got %v", got)
	}
	// schedule keeps its omitempty: it is Optional+Computed, and the API holds on
	// to the cron expression it already stored. Sending an explicit null here
	// would clear a value the practitioner only stopped mentioning.
	if _, ok := patch["schedule"]; ok {
		t.Errorf("expected schedule to be omitted once it is unset, got %v", patch["schedule"])
	}
}

// The mirror image. #8's claim is bidirectional, and the two directions do not
// share a code path in the plan: interval -> cron drops interval_seconds and
// supplies schedule, so a RequiresReplace or an omitempty mistake could bite one
// direction and not the other.
func TestTaskPlan_IntervalToCronSwitchesInPlace(t *testing.T) {
	api := newTaskAPI("interval", nil, float64(3600))
	planTest(t, api.handler)

	interval := providerConfig + `
resource "fivenines_task" "test" {
  name             = "nightly backup"
  schedule_type    = "interval"
  interval_seconds = 3600
}`
	cron := providerConfig + `
resource "fivenines_task" "test" {
  name          = "nightly backup"
  schedule_type = "cron"
  schedule      = "0 3 * * *"
}`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: interval,
				Check:  resource.TestCheckResourceAttr("fivenines_task.test", "interval_seconds", "3600"),
			},
			{
				Config: cron,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("fivenines_task.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_task.test", "schedule_type", "cron"),
					resource.TestCheckResourceAttr("fivenines_task.test", "schedule", "0 3 * * *"),
					resource.TestCheckResourceAttr("fivenines_task.test", "ping_key", "8f14e45f-ceea-467a-9f3a-0000000000a1"),
				),
			},
		},
	})

	if api.replaced() {
		t.Error("switching schedule_type destroyed the task instead of updating it in place")
	}
	patch := api.lastPatch()
	if patch == nil {
		t.Fatal("expected the switch to reach the API as a PATCH")
	}
	if got := patch["schedule_type"]; got != "cron" {
		t.Errorf("expected schedule_type=cron in the PATCH body, got %v", got)
	}
	if got := patch["schedule"]; got != "0 3 * * *" {
		t.Errorf("expected the cron expression in the PATCH body, got %v", got)
	}
	if _, ok := patch["interval_seconds"]; ok {
		t.Errorf("expected interval_seconds to be omitted once it is unset, got %v", patch["interval_seconds"])
	}
	// host_id carries NO omitempty, so dropping it from the config has to reach
	// the API as an explicit null that clears the association — an omitted key
	// would silently leave a stale host attached.
	if v, ok := patch["host_id"]; !ok || v != nil {
		t.Errorf("expected an explicit null host_id in the PATCH body, got %v (present=%v)", v, ok)
	}
}

// name is Required and NOT Computed, yet mapTaskToState writes the API's value
// back over it. That is the hazard TODOS.md files under "Required name
// attributes are overwritten from the API response", and it names tasks. So long
// as the server echoes the name it was sent, a rename is an ordinary in-place
// update — this pins that, and pins that it does not go through a replacement
// (which would issue a new ping_key for a change of label).
func TestTaskPlan_RenameInPlace(t *testing.T) {
	api := newTaskAPI("cron", "0 3 * * *", nil)
	planTest(t, api.handler)

	cfg := func(name string) string {
		return providerConfig + `
resource "fivenines_task" "test" {
  name          = "` + name + `"
  schedule_type = "cron"
  schedule      = "0 3 * * *"
}`
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg("nightly backup"),
				Check:  resource.TestCheckResourceAttr("fivenines_task.test", "name", "nightly backup"),
			},
			{
				Config: cfg("nightly database backup"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("fivenines_task.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_task.test", "name", "nightly database backup"),
					resource.TestCheckResourceAttr("fivenines_task.test", "ping_key", "8f14e45f-ceea-467a-9f3a-0000000000a1"),
				),
			},
		},
	})

	if api.replaced() {
		t.Error("renaming the task destroyed it instead of updating it in place")
	}
	if got := api.lastPatch()["name"]; got != "nightly database backup" {
		t.Errorf("expected the new name in the PATCH body, got %v", got)
	}
}

// The cross-field validation #8 kept has to fire at PLAN time, before the API is
// called: a cron task with no schedule is a 422 the practitioner would otherwise
// only see mid-apply.
func TestTaskPlan_CronRequiresSchedule(t *testing.T) {
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("the API must not be called for a config that fails validation")
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerConfig + `
resource "fivenines_task" "test" {
  name          = "nightly backup"
  schedule_type = "cron"
}`,
			ExpectError: regexp.MustCompile(`(?s)"schedule" is required when "schedule_type" is "cron"`),
		}},
	})
}

func TestTaskPlan_IntervalRequiresIntervalSeconds(t *testing.T) {
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("the API must not be called for a config that fails validation")
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerConfig + `
resource "fivenines_task" "test" {
  name          = "nightly backup"
  schedule_type = "interval"
}`,
			ExpectError: regexp.MustCompile(`(?s)"interval_seconds" is required when "schedule_type" is "interval"`),
		}},
	})
}

// paused is Optional+Computed and driven by the pause/resume endpoints rather
// than by the PATCH body. Toggling it must plan an update and leave state
// agreeing with the status the API reports back.
func TestTaskPlan_PauseAndResumeInPlace(t *testing.T) {
	api := newTaskAPI("cron", "0 3 * * *", nil)
	planTest(t, api.handler)

	cfg := func(paused string) string {
		return providerConfig + `
resource "fivenines_task" "test" {
  name          = "nightly backup"
  schedule_type = "cron"
  schedule      = "0 3 * * *"
  paused        = ` + paused + `
}`
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg("true"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_task.test", "paused", "true"),
					resource.TestCheckResourceAttr("fivenines_task.test", "status", "paused"),
				),
			},
			{
				Config: cfg("false"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("fivenines_task.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_task.test", "paused", "false"),
					resource.TestCheckResourceAttr("fivenines_task.test", "status", "active"),
				),
			},
			// Back again. Update has two pause branches and they are separate
			// code: the step above only exercises resume, so pausing an
			// already-created task would otherwise never run offline.
			{
				Config: cfg("true"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("fivenines_task.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_task.test", "paused", "true"),
					resource.TestCheckResourceAttr("fivenines_task.test", "status", "paused"),
				),
			},
		},
	})

	if api.replaced() {
		t.Error("pausing or resuming destroyed the task instead of updating it in place")
	}
}

const (
	taskPingURL = "https://app.fivenines.io/ping/8f14e45f-ceea-467a-9f3a-0000000000a1"
	taskFailURL = taskPingURL + "/fail"
)

// #67's lead decision: no attribute that moves on every ping may plan an update.
// last_outcome, last_failure_at, last_failure_reason, last_ping_at and
// monitoring_status all move outside Terraform, a /fail and then a success
// between two plans, and each plan has to stay empty while the refresh still
// brings the new values into state. A plan modifier or a Default on any of them
// would turn every ping into "update in place" noise, and only a real plan can
// show that: the unit tests never compare a plan to the configuration.
//
// The config also renders a copy of the cron wrapper the resource example ships
// (only the resource address differs), so its interpolation of ping_url and
// fail_url is planned, not trusted. Keep the two in step by hand.
func TestTaskPlan_PingOutcomesNeverPlanADiff(t *testing.T) {
	api := newTaskAPI("cron", "0 3 * * *", nil)
	planTest(t, api.handler)

	cfg := providerConfig + `
resource "fivenines_task" "test" {
  name          = "nightly backup"
  schedule_type = "cron"
  schedule      = "0 3 * * *"
}

output "backup_wrapper" {
  sensitive = true
  value     = <<-EOT
    #!/bin/sh
    log=$(mktemp) || exit 1
    trap 'rm -f "$log"' EXIT
    /usr/local/bin/backup.sh > "$log" 2>&1
    rc=$?
    if [ "$rc" -eq 0 ]; then
      curl -fsS -m 10 --retry 3 -X POST '${fivenines_task.test.ping_url}'
    else
      tail -c 4000 "$log" | curl -fsS -m 10 --retry 3 -H 'Content-Type: text/plain' --data-binary @- '${fivenines_task.test.fail_url}'
    fi
    exit "$rc"
  EOT
}`

	reason := "vzdump 101 failed: backup storage full\n  at 03:00:04"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_task.test", "fail_url", taskFailURL),
					resource.TestCheckResourceAttr("fivenines_task.test", "last_outcome", "unreported"),
					resource.TestCheckResourceAttr("fivenines_task.test", "monitoring_status", "waiting"),
					resource.TestCheckNoResourceAttr("fivenines_task.test", "last_failure_at"),
					resource.TestCheckNoResourceAttr("fivenines_task.test", "last_failure_reason"),
					resource.TestCheckOutput("backup_wrapper", `#!/bin/sh
log=$(mktemp) || exit 1
trap 'rm -f "$log"' EXIT
/usr/local/bin/backup.sh > "$log" 2>&1
rc=$?
if [ "$rc" -eq 0 ]; then
  curl -fsS -m 10 --retry 3 -X POST '`+taskPingURL+`'
else
  tail -c 4000 "$log" | curl -fsS -m 10 --retry 3 -H 'Content-Type: text/plain' --data-binary @- '`+taskFailURL+`'
fi
exit "$rc"
`),
				),
			},
			// The job fails and says why.
			{
				PreConfig: func() { api.ping("2026-01-02T03:00:04Z", true, reason) },
				Config:    cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_task.test", "monitoring_status", "failed"),
					resource.TestCheckResourceAttr("fivenines_task.test", "last_outcome", "failure"),
					resource.TestCheckResourceAttr("fivenines_task.test", "last_failure_at", "2026-01-02T03:00:04Z"),
					resource.TestCheckResourceAttr("fivenines_task.test", "last_failure_reason", reason),
					resource.TestCheckResourceAttr("fivenines_task.test", "last_ping_at", "2026-01-02T03:00:04Z"),
				),
			},
			// The next run succeeds: the outcome clears, the failure's time and
			// reason stay, and the plan is still empty.
			{
				PreConfig: func() { api.ping("2026-01-03T03:00:02Z", false, nil) },
				Config:    cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_task.test", "monitoring_status", "ok"),
					resource.TestCheckResourceAttr("fivenines_task.test", "last_outcome", "success"),
					resource.TestCheckResourceAttr("fivenines_task.test", "last_failure_at", "2026-01-02T03:00:04Z"),
					resource.TestCheckResourceAttr("fivenines_task.test", "last_failure_reason", reason),
				),
			},
			// A bodyless /fail, the normal case for a bare curl: the reason
			// goes back to null and the plan stays empty.
			{
				PreConfig: func() { api.ping("2026-01-04T03:00:09Z", true, nil) },
				Config:    cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_task.test", "last_outcome", "failure"),
					resource.TestCheckResourceAttr("fivenines_task.test", "last_failure_at", "2026-01-04T03:00:09Z"),
					resource.TestCheckNoResourceAttr("fivenines_task.test", "last_failure_reason"),
				),
			},
		},
	})

	if api.replaced() {
		t.Error("a ping between two plans destroyed the task")
	}
	if len(api.patches) != 0 {
		t.Errorf("a ping between two plans must not cause a write, got %d PATCH(es)", len(api.patches))
	}
}

// The two halves of the plan-modifier split, on an ordinary update (a rename).
// ping_key, ping_url and fail_url are fixed for the task's life, so the plan
// keeps them known and a consumer of fail_url (the cron wrapper, a webhook
// target) sees no change. The ping-driven fields are planned unknown on purpose:
// the fake records a /fail as the PATCH arrives, a ping landing between plan and
// apply, and a UseStateForUnknown on any of them would fail that apply with
// "Provider produced inconsistent result after apply".
func TestTaskPlan_UpdateKeepsPingURLsAndTakesFreshPingState(t *testing.T) {
	api := newTaskAPI("cron", "0 3 * * *", nil)
	planTest(t, api.handler)

	cfg := func(name string) string {
		return providerConfig + `
resource "fivenines_task" "test" {
  name          = "` + name + `"
  schedule_type = "cron"
  schedule      = "0 3 * * *"
}`
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg("nightly backup"),
				Check:  resource.TestCheckResourceAttr("fivenines_task.test", "fail_url", taskFailURL),
			},
			{
				PreConfig: func() {
					api.mu.Lock()
					defer api.mu.Unlock()
					api.onPatch = func() { api.recordPing("2026-01-02T03:00:04Z", true, "disk full") }
				},
				Config: cfg("nightly database backup"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("fivenines_task.test", plancheck.ResourceActionUpdate),
						plancheck.ExpectKnownValue("fivenines_task.test", tfjsonpath.New("ping_key"),
							knownvalue.StringExact("8f14e45f-ceea-467a-9f3a-0000000000a1")),
						plancheck.ExpectKnownValue("fivenines_task.test", tfjsonpath.New("ping_url"),
							knownvalue.StringExact(taskPingURL)),
						plancheck.ExpectKnownValue("fivenines_task.test", tfjsonpath.New("fail_url"),
							knownvalue.StringExact(taskFailURL)),
						plancheck.ExpectUnknownValue("fivenines_task.test", tfjsonpath.New("last_outcome")),
						plancheck.ExpectUnknownValue("fivenines_task.test", tfjsonpath.New("last_failure_at")),
						plancheck.ExpectUnknownValue("fivenines_task.test", tfjsonpath.New("last_failure_reason")),
						plancheck.ExpectUnknownValue("fivenines_task.test", tfjsonpath.New("monitoring_status")),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_task.test", "name", "nightly database backup"),
					resource.TestCheckResourceAttr("fivenines_task.test", "fail_url", taskFailURL),
					resource.TestCheckResourceAttr("fivenines_task.test", "last_outcome", "failure"),
					resource.TestCheckResourceAttr("fivenines_task.test", "last_failure_reason", "disk full"),
					resource.TestCheckResourceAttr("fivenines_task.test", "monitoring_status", "failed"),
				),
			},
		},
	})
}
