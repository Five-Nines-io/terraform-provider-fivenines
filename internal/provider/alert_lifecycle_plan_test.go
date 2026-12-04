package provider_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

// Value: protects=an alert archived in the dashboard leaves state at refresh and the next apply creates a new one; fails_when=Read stops treating status archived as gone; why_new=no alert test archives outside Terraform; seam=none; no_claim=a 404 on GET
func TestAlertPlan_ArchivedInDashboardIsRecreated(t *testing.T) {
	fake := newAlertFake()
	planTest(t, fake.serve)
	cfg := alertPlanConfig("tf-acc-alert", planAlert, "")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: cfg},
			{
				// DELETE archives, and GET keeps answering 200 for it.
				PreConfig: func() { fake.mu.Lock(); fake.status = "archived"; fake.mu.Unlock() },
				Config:    cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("fivenines_alert.test", plancheck.ResourceActionCreate),
				}},
				Check: resource.TestCheckResourceAttr("fivenines_alert.test", "status", "paused"),
			},
		},
	})
	if puts, _, _ := fake.counts(); puts != 2 {
		t.Errorf("%d alert writes, want 2: the first create and the one after the archive", puts)
	}
}

// Value: protects=a create that fails after the publish keeps the live alert in state, tainted, so the next apply replaces it; fails_when=Create returns the error without recording state; why_new=no test fails a create after its publish; seam=none; no_claim=the delete-fails or read-refused variants
func TestAlertPlan_CreateFailingAfterPublishIsTaintedAndReplaced(t *testing.T) {
	fake := newAlertFake()
	var failPause atomic.Bool
	failPause.Store(true)
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/workflows/42/pause" && failPause.Load() {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"error":"pause failed"}`)
			return
		}
		fake.serve(w, r)
	})
	cfg := alertPlanConfig("tf-acc-alert", planAlert, "")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      cfg,
				ExpectError: regexp.MustCompile(`Error pausing workflow`),
			},
			{
				PreConfig: func() { failPause.Store(false) },
				Config:    cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("fivenines_alert.test", plancheck.ResourceActionReplace),
				}},
				Check: resource.TestCheckResourceAttr("fivenines_alert.test", "status", "paused"),
			},
		},
	})
	if _, _, deletes := fake.counts(); deletes < 1 {
		t.Error("the published alert left by the failed create was never archived")
	}
}

// Value: protects=changing only interval_seconds publishes the alert with the new interval; fails_when=Update writes only when alert_json changed; why_new=the update test changes alert and interval together; seam=none; no_claim=an unset interval
func TestAlertPlan_IntervalOnlyChangePublishes(t *testing.T) {
	fake := newAlertFake()
	planTest(t, fake.serve)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: alertPlanConfig("tf-acc-alert", planAlert, "")},
			{
				Config: alertPlanConfig("tf-acc-alert", planAlert, "  interval_seconds = 120\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("fivenines_alert.test", plancheck.ResourceActionUpdate),
				}},
				Check: resource.TestCheckResourceAttr("fivenines_alert.test", "interval_seconds", "120"),
			},
		},
	})
	if puts, _, _ := fake.counts(); puts != 2 {
		t.Errorf("%d alert writes, want 2: the create and the interval change", puts)
	}
}

// Value: protects=importing a workflow with nothing published fails with what to do; fails_when=Read imports a draft with a null alert_json; why_new=import tests seed a published alert; seam=none; no_claim=a tainted half-created alert's refresh
func TestAlertPlan_ImportOfUnpublishedWorkflowIsAnError(t *testing.T) {
	fake := newAlertFake()
	fake.exists, fake.status, fake.interval, fake.name = true, "draft", 60, "tf-acc-alert"
	planTest(t, fake.serve)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config:        alertPlanConfig("tf-acc-alert", `{ kind = "incident" }`, ""),
			ResourceName:  "fivenines_alert.test",
			ImportState:   true,
			ImportStateId: "42",
			ExpectError:   regexp.MustCompile(`(?s)Alert has nothing published.*no published\s+version.*Publish\s+one`),
		}},
	})
}

// Value: protects=a create whose write is refused and whose draft cannot be archived stays in state, tainted, and refreshes without error; fails_when=Read errors or reads a null alert_json on an alert with nothing published; why_new=the other tainted test has a published version; seam=none; no_claim=the archive's own error wording
func TestAlertPlan_RefusedCreateWhoseArchiveFailsIsTainted(t *testing.T) {
	fake := newAlertFake()
	var failDelete atomic.Bool
	failDelete.Store(true)
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete && failDelete.Load() {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"error":"archive failed"}`)
			return
		}
		fake.serve(w, r)
	})
	refused := alertPlanConfig("tf-acc-alert", `{ kind = "incident", levle = 1 }`, "")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: refused,
				// Both diagnostics, in whichever order Terraform prints them.
				ExpectError: regexp.MustCompile(`(?s)(Alert not kept as sent.*Error archiving the unpublished alert|Error archiving the unpublished alert.*Alert not kept as sent)`),
			},
			{
				// The draft is in state with nothing published: the refresh
				// reads it without error, and the plan replaces it.
				PreConfig: func() { failDelete.Store(false) },
				Config:    alertPlanConfig("tf-acc-alert", planAlert, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("fivenines_alert.test", plancheck.ResourceActionReplace),
				}},
				Check: resource.TestCheckResourceAttrSet("fivenines_alert.test", "alert_read_json"),
			},
		},
	})
}

// Value: protects=a rename whose PATCH meets a publish made since the refresh fails with the 412 diagnostic and publishes nothing; fails_when=the PATCH drops If-Match or the 412 is reported without what to do; why_new=the 412 test only covers the alert write; seam=none; no_claim=a 412 on both writes in one apply
func TestAlertPlan_RenameAfterAConcurrentPublishIs412(t *testing.T) {
	fake := newAlertFake()
	var race atomic.Bool
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch && race.CompareAndSwap(true, false) {
			fake.mu.Lock()
			fake.stamp++
			fake.mu.Unlock()
		}
		fake.serve(w, r)
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: alertPlanConfig("tf-acc-alert", planAlert, "")},
			{
				PreConfig:   func() { race.Store(true) },
				Config:      alertPlanConfig("tf-acc-alert-renamed", planAlert, ""),
				ExpectError: regexp.MustCompile(`(?s)Alert published since the last refresh.*req-412`),
			},
		},
	})
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.name != "tf-acc-alert" {
		t.Errorf("the stale rename was written: name %q", fake.name)
	}
}

// Value: protects=`active = true` leaves the published alert active (no pause), and turning it off pauses it without publishing; fails_when=reconcileWorkflowActive ignores wantActive or Update republishes on an active-only change; why_new=every other alert test keeps the default active = false on create; seam=none; no_claim=the publish-then-pause window under active = false (fivenines_server#2786)
func TestAlertPlan_ActiveThenPaused(t *testing.T) {
	fake := newAlertFake()
	planTest(t, fake.serve)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: alertPlanConfig("tf-acc-alert", planAlert, "  active = true\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_alert.test", "active", "true"),
					resource.TestCheckResourceAttr("fivenines_alert.test", "status", "active"),
				),
			},
			{
				Config: alertPlanConfig("tf-acc-alert", planAlert, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("fivenines_alert.test", plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_alert.test", "active", "false"),
					resource.TestCheckResourceAttr("fivenines_alert.test", "status", "paused"),
				),
			},
		},
	})
	if puts, _, _ := fake.counts(); puts != 1 {
		t.Errorf("%d alert writes, want 1: turning active off publishes nothing", puts)
	}
}

// Value: protects=a publish made by someone else during an apply (here while it activates the alert, an apply that writes no alert) is never recorded as the baseline, so the next plan shows it; fails_when=Create or Update record whatever version is published when the apply ends; why_new=the 412 tests cover a publish before the write, not one after it or with no write; seam=fake publishOnActivate; no_claim=a publish between the PUT and the reconcile of an apply that writes (same code path, same expected-version rule)
func TestAlertPlan_PublishDuringTheApplyIsDrift(t *testing.T) {
	fake := newAlertFake()
	planTest(t, fake.serve)
	cfg := alertPlanConfig("tf-acc-alert", planAlert, "")
	active := alertPlanConfig("tf-acc-alert", planAlert, "  active = true\n")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: cfg},
			{
				// Turning the alert on writes no alert; someone adds a
				// destination in the dashboard meanwhile.
				PreConfig: func() {
					fake.mu.Lock()
					defer fake.mu.Unlock()
					fake.publishOnActivate = func(read map[string]any) {
						level := asMap(asList(read["levels"])[1])
						route := asMap(asList(level["routes"])[0])
						route["alert"] = append(asList(route["alert"]), map[string]any{
							"id": "dash", "type": "webhook_notification", "data": map[string]any{"integration_id": json.Number("9")},
						})
					}
				},
				Config:             active,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: active,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("fivenines_alert.test", plancheck.ResourceActionUpdate),
				}},
			},
		},
	})
	if strings.Contains(fmt.Sprint(fake.readBack()), "dash") {
		t.Error("the destination added during the apply was never shown nor removed")
	}
}
