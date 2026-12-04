package provider_test

import (
	"context"
	"fmt"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func testAccCheckServiceDestroyed() resource.TestCheckFunc {
	return checkDestroyed("fivenines_service", func(ctx context.Context, id string) error {
		_, _, err := testAccClient().GetService(ctx, id)
		return err
	})
}

// testAccServiceConfig is a service holding (or not) a task and an instance
// created beside it, the instance joining from its own side when instanceSide
// is set. members is the body of the service's member arguments.
func testAccServiceConfig(name, description, members string, instanceSide bool) string {
	serviceIDs := ""
	if instanceSide {
		serviceIDs = "  service_ids = [fivenines_service.test.id]"
	}
	return fmt.Sprintf(providerConfig+`
resource "fivenines_task" "member" {
  name          = "%[1]s-task"
  schedule_type = "cron"
  schedule      = "0 3 * * *"
}

resource "fivenines_instance" "member" {
  display_name = "%[1]s-host"
%[4]s
}

resource "fivenines_service" "test" {
  name        = %[1]q
  description = %[2]q
%[3]s
}
`, name, description, members, serviceIDs)
}

// Full CRUD plus import, with membership written from both sides: task_ids
// from the service, then the instance joining through its own service_ids
// while the service leaves host_ids unset, which must read back with no diff.
func TestAccService_lifecycle(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-service")
	withTask := `  task_ids = [fivenines_task.member.id]`

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckServiceDestroyed(),
		Steps: []resource.TestStep{
			{
				Config: testAccServiceConfig(name, "first", withTask, false),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_service.test", "name", name),
					resource.TestCheckResourceAttr("fivenines_service.test", "description", "first"),
					resource.TestCheckResourceAttrSet("fivenines_service.test", "id"),
					resource.TestCheckResourceAttr("fivenines_service.test", "task_ids.#", "1"),
					resource.TestCheckTypeSetElemAttrPair("fivenines_service.test", "task_ids.*",
						"fivenines_task.member", "id"),
					resource.TestCheckResourceAttr("fivenines_service.test", "host_ids.#", "0"),
				),
			},
			{Config: testAccServiceConfig(name, "first", withTask, false), PlanOnly: true},
			{
				// Renamed, the task list emptied, and the instance joins from
				// its own side.
				Config: testAccServiceConfig(name+"-renamed", "second", `  task_ids = []`, true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_service.test", "name", name+"-renamed"),
					resource.TestCheckResourceAttr("fivenines_service.test", "task_ids.#", "0"),
					resource.TestCheckResourceAttr("fivenines_instance.member", "service_ids.#", "1"),
					resource.TestCheckTypeSetElemAttrPair("fivenines_instance.member", "service_ids.*",
						"fivenines_service.test", "id"),
				),
			},
			// The service's unset host_ids now reads the instance back without
			// planning it away.
			{
				Config:   testAccServiceConfig(name+"-renamed", "second", `  task_ids = []`, true),
				PlanOnly: true,
			},
			{
				Config: testAccServiceConfig(name+"-renamed", "second", `  task_ids = []`, true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_service.test", "host_ids.#", "1"),
					resource.TestCheckTypeSetElemAttrPair("fivenines_service.test", "host_ids.*",
						"fivenines_instance.member", "id"),
				),
			},
			{
				ResourceName:      "fivenines_service.test",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// The way out of fivenines_host_group, gone since v0.29.0 with the API's
// /api/v1/host_groups: a moved block adopts the service a v0.28.0 state's host
// group already is, with no destroy and no create, through the host_group_id
// the API still publishes on services. This provider cannot create a host
// group any more, so the test creates the service and then rewrites the state
// into the host group v0.28.0 would have stored for it.
func TestAccService_movedFromHostGroup(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-service-moved")
	dir := t.TempDir()
	moved := fmt.Sprintf(providerConfig+`
moved {
  from = fivenines_host_group.test
  to   = fivenines_service.test
}

resource "fivenines_service" "test" {
  name = %[1]q
}
`, name)

	var serviceID string
	var groupID int64
	resource.Test(t, resource.TestCase{
		PreCheck: func() { testAccPreCheck(t) },
		// A fresh provider per Terraform run, as the CLI starts one: Terraform
		// moves state before it configures the provider.
		ProtoV6ProviderFactories: freshProviderFactories(),
		WorkingDir:               dir,
		CheckDestroy:             testAccCheckServiceDestroyed(),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(providerConfig+`
resource "fivenines_service" "test" {
  name = %[1]q
}
`, name),
				Check: func(s *terraform.State) error {
					rs := s.RootModule().Resources["fivenines_service.test"].Primary
					serviceID = rs.ID
					n, err := strconv.ParseInt(rs.Attributes["host_group_id"], 10, 64)
					if err != nil {
						return fmt.Errorf("the API reported no host_group_id for the service (%q): the move cannot resolve without it", rs.Attributes["host_group_id"])
					}
					groupID = n
					return nil
				},
			},
			{
				PreConfig: func() { seedLegacyState(t, dir, v028HostGroup("test", groupID, name)) },
				Config:    moved,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("fivenines_service.test", plancheck.ResourceActionNoop),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					// The service created above, adopted: serviceID is only
					// known once the first step ran.
					func(s *terraform.State) error {
						return resource.TestCheckResourceAttr("fivenines_service.test", "id", serviceID)(s)
					},
					resource.TestCheckResourceAttr("fivenines_service.test", "name", name),
				),
			},
			{Config: moved, PlanOnly: true},
		},
	})
}
