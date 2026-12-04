package provider_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"testing"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

// An alert is a workflow on the server, and DELETE archives it.
func testAccCheckAlertDestroyed() resource.TestCheckFunc {
	return checkDestroyed("fivenines_alert", func(ctx context.Context, id string) error {
		numericID, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			return err
		}
		w, _, err := testAccClient().GetWorkflow(ctx, numericID)
		if err == nil && w.Status == "archived" {
			return &client.APIError{StatusCode: http.StatusNotFound, Message: "archived"}
		}
		return err
	})
}

// testAccAlertConfig is a two-level alert whose destinations are two webhook
// integrations of the suite (never verified, so nothing is ever delivered,
// and the alert stays paused under the default `active = false`): level 1
// pages hook a, level 2 pages `levelTwo` 15 minutes later if nobody
// acknowledged. The recovery goes to hook a every time (`false` written
// explicitly, which reads back absent) and to hook b only if nobody
// acknowledged (#59).
func testAccAlertConfig(name, levelTwo string) string {
	return fmt.Sprintf(providerConfig+`
resource "fivenines_integration" "a" {
  type = "webhook"
  name = "%[1]s-a"
  url  = "https://example.com/hooks/%[1]s-a"
}

resource "fivenines_integration" "b" {
  type = "webhook"
  name = "%[1]s-b"
  url  = "https://example.com/hooks/%[1]s-b"
}

resource "fivenines_alert" "test" {
  name = %[1]q
  alert_json = jsonencode({
    schema_version = 1
    kind           = "incident"
    trigger        = { type = "host_status", data = {} }
    scope          = { data = { condition_type = "all_hosts" } }
    levels = [
      {
        start   = { kind = "with_alert" }
        routing = { kind = "always" }
        routes  = [{ alert = [{ type = "webhook_notification", data = { integration_id = fivenines_integration.a.id } }] }]
      },
      {
        start  = { kind = "after", delay = { data = { duration_seconds = 900 } } }
        routes = [{ alert = [{ type = "webhook_notification", data = { integration_id = fivenines_integration.%[2]s.id } }] }]
      },
    ]
    recovery = {
      destinations = [
        { type = "webhook_notification", data = { integration_id = fivenines_integration.a.id }, only_if_unacknowledged = false },
        { type = "webhook_notification", data = { integration_id = fivenines_integration.b.id }, only_if_unacknowledged = true },
      ]
    }
  })
}
`, name, levelTwo)
}

// The lifecycle against the real server: the plan after the create is empty
// (the harness checks it after every apply) although the read back holds ids,
// defaults and the recovery reordered; an import reads the same; changing one
// destination publishes a new version; an edit made outside Terraform shows as
// drift, and the next apply puts the configured alert back.
func TestAccAlert_lifecycle(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-alert")
	var id int64
	var versionBefore string

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckAlertDestroyed(),
		Steps: []resource.TestStep{
			{
				Config: testAccAlertConfig(name, "b"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_alert.test", "name", name),
					resource.TestCheckResourceAttr("fivenines_alert.test", "active", "false"),
					resource.TestCheckResourceAttr("fivenines_alert.test", "status", "paused"),
					resource.TestCheckResourceAttr("fivenines_alert.test", "managed_by", "terraform"),
					resource.TestCheckResourceAttrSet("fivenines_alert.test", "published_version_id"),
					// The read back carries the acknowledgement gate #59's
					// destination hangs off.
					resource.TestMatchResourceAttr("fivenines_alert.test", "alert_read_json", regexp.MustCompile(`"ack_gate"`)),
					resource.TestCheckResourceAttrWith("fivenines_alert.test", "id", func(v string) error {
						var err error
						id, err = strconv.ParseInt(v, 10, 64)
						return err
					}),
					resource.TestCheckResourceAttrWith("fivenines_alert.test", "published_version_id", func(v string) error {
						versionBefore = v
						return nil
					}),
				),
			},
			{
				ResourceName:      "fivenines_alert.test",
				ImportState:       true,
				ImportStateVerify: true,
				// An import has no configuration to keep: alert_json is the read
				// back until the first apply writes the configured one.
				ImportStateVerifyIgnore: []string{"alert_json"},
			},
			{
				Config: testAccAlertConfig(name, "a"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("fivenines_alert.test", plancheck.ResourceActionUpdate),
				}},
				Check: resource.TestCheckResourceAttrWith("fivenines_alert.test", "published_version_id", func(v string) error {
					if v == versionBefore {
						return fmt.Errorf("changing a destination published no new version (still %s)", v)
					}
					return nil
				}),
			},
			{
				// The dashboard's edit, made through the same API: level 2 back
				// to hook b.
				PreConfig:          func() { testAccEditAlertLevelTwo(t, id) },
				Config:             testAccAlertConfig(name, "a"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: testAccAlertConfig(name, "a"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("fivenines_alert.test", plancheck.ResourceActionUpdate),
				}},
			},
		},
	})
}

// testAccEditAlertLevelTwo reads the alert's published version and writes it
// back with level 2 paging the other hook, as an edit in the dashboard would.
func testAccEditAlertLevelTwo(t *testing.T, id int64) {
	t.Helper()
	ctx := context.Background()
	c := testAccClient()
	w, etag, err := c.GetWorkflow(ctx, id)
	if err != nil || w.PublishedVersionID == nil {
		t.Fatalf("reading alert %d: %v", id, err)
	}
	v, err := c.GetWorkflowVersion(ctx, id, *w.PublishedVersionID)
	if err != nil {
		t.Fatalf("reading alert %d's version: %v", id, err)
	}
	var alert map[string]any
	if err := json.Unmarshal(v.Alert, &alert); err != nil {
		t.Fatal(err)
	}
	levels, _ := alert["levels"].([]any)
	level, _ := levels[1].(map[string]any)
	route, _ := level["routes"].([]any)[0].(map[string]any)
	step, _ := route["alert"].([]any)[0].(map[string]any)
	recovery, _ := alert["recovery"].(map[string]any)
	var other any
	for _, d := range recovery["destinations"].([]any) {
		dest := d.(map[string]any)
		if dest["only_if_unacknowledged"] == true {
			other = dest["data"].(map[string]any)["integration_id"]
		}
	}
	step["data"].(map[string]any)["integration_id"] = other
	body, _ := json.Marshal(alert)
	if _, _, _, err := c.WriteWorkflowAlert(ctx, id, etag, client.WriteAlertInput{Alert: body}); err != nil {
		t.Fatalf("editing alert %d: %v", id, err)
	}
}

// #59: on an alert that opens no incident there is nothing to acknowledge, so
// the server refuses the flag, and the diagnostic names its path.
func TestAccAlert_onlyIfUnacknowledgedNeedsAnIncident(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-alert")

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckAlertDestroyed(),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(providerConfig+`
resource "fivenines_integration" "a" {
  type = "webhook"
  name = %[1]q
  url  = "https://example.com/hooks/%[1]s"
}

resource "fivenines_alert" "test" {
  name = %[1]q
  alert_json = jsonencode({
    kind    = "no_incident"
    trigger = { type = "host_status", data = {} }
    scope   = { data = { condition_type = "all_hosts" } }
    levels  = [{ start = { kind = "with_alert" }, routes = [{ alert = [{ type = "webhook_notification", data = { integration_id = fivenines_integration.a.id } }] }] }]
    recovery = {
      destinations = [{ type = "webhook_notification", data = { integration_id = fivenines_integration.a.id }, only_if_unacknowledged = true }]
    }
  })
}
`, name),
			ExpectError: regexp.MustCompile(`Not kept as sent:\s+recovery\.destinations\[0\]\.only_if_unacknowledged`),
		}},
	})
}
