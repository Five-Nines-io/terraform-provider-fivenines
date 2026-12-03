package provider_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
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

// The migration the deprecation points at: a moved block adopts the service
// the host group already is, with no destroy and no create.
func TestAccService_movedFromHostGroup(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-service-moved")
	moved := fmt.Sprintf(providerConfig+`
moved {
  from = fivenines_host_group.test
  to   = fivenines_service.test
}

resource "fivenines_service" "test" {
  name = %[1]q
}
`, name)

	resource.Test(t, resource.TestCase{
		PreCheck: func() { testAccPreCheck(t) },
		// A fresh provider per Terraform run, as the CLI starts one: Terraform
		// moves state before it configures the provider.
		ProtoV6ProviderFactories: freshProviderFactories(),
		CheckDestroy:             testAccCheckServiceDestroyed(),
		Steps: []resource.TestStep{
			{Config: testAccHostGroupConfig(name)},
			{
				Config: moved,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("fivenines_service.test", plancheck.ResourceActionNoop),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_service.test", "name", name),
					resource.TestCheckResourceAttrSet("fivenines_service.test", "host_group_id"),
				),
			},
			{Config: moved, PlanOnly: true},
		},
	})
}
