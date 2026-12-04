package provider_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func testAccCheckTaskDestroyed() resource.TestCheckFunc {
	return checkDestroyed("fivenines_task", func(ctx context.Context, id string) error {
		_, _, err := testAccClient().GetTask(ctx, id)
		return err
	})
}

func testAccTaskCronConfig(name, schedule string) string {
	return fmt.Sprintf(providerConfig+`
resource "fivenines_task" "test" {
  name          = %[1]q
  schedule_type = "cron"
  schedule      = %[2]q
}
`, name, schedule)
}

func testAccTaskIntervalConfig(name string, seconds int) string {
	return fmt.Sprintf(providerConfig+`
resource "fivenines_task" "test" {
  name             = %[1]q
  schedule_type    = "interval"
  interval_seconds = %[2]d
}
`, name, seconds)
}

func TestAccTask_cronLifecycle(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-task")

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckTaskDestroyed(),
		Steps: []resource.TestStep{
			{
				Config: testAccTaskCronConfig(name, "0 2 * * *"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_task.test", "name", name),
					resource.TestCheckResourceAttr("fivenines_task.test", "schedule", "0 2 * * *"),
					resource.TestCheckResourceAttr("fivenines_task.test", "time_zone", "UTC"),
					resource.TestCheckResourceAttrSet("fivenines_task.test", "ping_key"),
					resource.TestCheckResourceAttrSet("fivenines_task.test", "ping_url"),
					resource.TestMatchResourceAttr("fivenines_task.test", "fail_url", regexp.MustCompile(`/fail$`)),
					testAccCheckTaskFailURL("fivenines_task.test"),
					resource.TestCheckResourceAttr("fivenines_task.test", "last_outcome", "unreported"),
					resource.TestCheckResourceAttr("fivenines_task.test", "monitoring_status", "waiting"),
					resource.TestCheckNoResourceAttr("fivenines_task.test", "last_failure_at"),
					resource.TestCheckNoResourceAttr("fivenines_task.test", "last_failure_reason"),
					// A cron task has no interval: the API returns null and it
					// has to stay null rather than land in state as 0.
					resource.TestCheckNoResourceAttr("fivenines_task.test", "interval_seconds"),
				),
			},
			{
				ResourceName:      "fivenines_task.test",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config: testAccTaskCronConfig(name+"-renamed", "30 3 * * *"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_task.test", "name", name+"-renamed"),
					resource.TestCheckResourceAttr("fivenines_task.test", "schedule", "30 3 * * *"),
				),
			},
		},
	})
}

// testAccCheckTaskFailURL asserts fail_url is ping_url with /fail appended,
// the server's contract for the two verbs sharing one secret.
func testAccCheckTaskFailURL(name string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[name]
		if !ok {
			return fmt.Errorf("%s not in state", name)
		}
		ping, fail := rs.Primary.Attributes["ping_url"], rs.Primary.Attributes["fail_url"]
		if ping == "" || fail != ping+"/fail" {
			// Neither URL is printed: both embed the task's ping key.
			return fmt.Errorf("expected fail_url to be ping_url + \"/fail\" (ping_url set: %v)", ping != "")
		}
		return nil
	}
}

// testAccPingTask POSTs to the task's ping_url or fail_url, the way a job
// would. The URL is the credential (no API key), so the suite's key is all the
// test needs to reach it: it reads the URL out of state.
func testAccPingTask(name, attr, body string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[name]
		if !ok {
			return fmt.Errorf("%s not in state", name)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, rs.Primary.Attributes[attr], strings.NewReader(body))
		if err != nil {
			return fmt.Errorf("building the %s request: %w", attr, err)
		}
		req.Header.Set("Content-Type", "text/plain")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			// The error embeds the URL, and so the ping key: do not wrap it.
			return fmt.Errorf("POST %s failed", attr)
		}
		defer resp.Body.Close()
		io.Copy(io.Discard, resp.Body)
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("POST %s answered %d", attr, resp.StatusCode)
		}
		return nil
	}
}

// A job reports a failed run through fail_url, then a successful one through
// ping_url (#67). Each refresh has to bring the outcome into state while the
// plan stays empty: the ping-driven attributes are Computed with no plan
// modifier, and this is the live half of TestTaskPlan_PingOutcomesNeverPlanADiff.
func TestAccTask_reportsFailureThroughFailURL(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-task")
	reason := "tf-acc: backup storage full\nexit 12"
	cfg := testAccTaskCronConfig(name, "0 2 * * *")

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckTaskDestroyed(),
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_task.test", "last_outcome", "unreported"),
					testAccPingTask("fivenines_task.test", "fail_url", reason),
				),
			},
			{
				Config: cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_task.test", "last_outcome", "failure"),
					resource.TestCheckResourceAttr("fivenines_task.test", "monitoring_status", "failed"),
					resource.TestCheckResourceAttr("fivenines_task.test", "last_failure_reason", reason),
					resource.TestCheckResourceAttrSet("fivenines_task.test", "last_failure_at"),
					resource.TestCheckResourceAttrSet("fivenines_task.test", "last_ping_at"),
					testAccPingTask("fivenines_task.test", "ping_url", ""),
				),
			},
			{
				Config: cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_task.test", "last_outcome", "success"),
					resource.TestCheckResourceAttr("fivenines_task.test", "monitoring_status", "ok"),
					// The failure's reason survives the success.
					resource.TestCheckResourceAttr("fivenines_task.test", "last_failure_reason", reason),
				),
			},
		},
	})
}

func TestAccTask_intervalLifecycle(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-task")

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckTaskDestroyed(),
		Steps: []resource.TestStep{
			{
				Config: testAccTaskIntervalConfig(name, 300),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_task.test", "interval_seconds", "300"),
					// Mirror image of the cron case: no schedule, so null.
					resource.TestCheckNoResourceAttr("fivenines_task.test", "schedule"),
				),
			},
			{
				Config: testAccTaskIntervalConfig(name, 900),
				Check:  resource.TestCheckResourceAttr("fivenines_task.test", "interval_seconds", "900"),
			},
		},
	})
}

// Removing an optional attribute from the configuration has to clear it
// server-side. host_id used to be dropped from the PATCH body when null, so the
// association survived and every subsequent plan diffed.
func TestAccTask_clearsHostAssociation(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-task")

	withHost := fmt.Sprintf(providerConfig+`
resource "fivenines_instance" "host" {
  display_name = %[1]q
}

resource "fivenines_task" "test" {
  name             = %[1]q
  schedule_type    = "interval"
  interval_seconds = 300
  host_id          = fivenines_instance.host.id
}
`, name)

	withoutHost := fmt.Sprintf(providerConfig+`
resource "fivenines_instance" "host" {
  display_name = %[1]q
}

resource "fivenines_task" "test" {
  name             = %[1]q
  schedule_type    = "interval"
  interval_seconds = 300
}
`, name)

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckTaskDestroyed(),
		Steps: []resource.TestStep{
			{
				Config: withHost,
				Check:  resource.TestCheckResourceAttrPair("fivenines_task.test", "host_id", "fivenines_instance.host", "id"),
			},
			{
				Config: withoutHost,
				Check:  resource.TestCheckNoResourceAttr("fivenines_task.test", "host_id"),
			},
		},
	})
}

// The API rejects these with a 422; the provider should say so at plan time.
func TestAccTask_rejectsIncompleteSchedule(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-task")

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(providerConfig+`
resource "fivenines_task" "test" {
  name          = %[1]q
  schedule_type = "cron"
}
`, name),
				PlanOnly:    true,
				ExpectError: regexpMissingRequired,
			},
			{
				Config: fmt.Sprintf(providerConfig+`
resource "fivenines_task" "test" {
  name          = %[1]q
  schedule_type = "interval"
}
`, name),
				PlanOnly:    true,
				ExpectError: regexpMissingRequired,
			},
		},
	})
}
