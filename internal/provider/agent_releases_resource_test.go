package provider_test

import (
	"fmt"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// The agent release list is the same for every organisation and creates
// nothing, so this reads production's real answer: the field names and the
// meta block are what the fake in the plan test can only assume.
func TestAccAgentReleasesDataSource_read(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + `
data "fivenines_agent_releases" "latest" {
  limit = 3
}`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.fivenines_agent_releases.latest", "limit", "3"),
					// The agent has shipped far more than three releases, so the cap
					// is what decides the count.
					resource.TestCheckResourceAttr("data.fivenines_agent_releases.latest", "agent_releases.#", "3"),
					resource.TestCheckResourceAttr("data.fivenines_agent_releases.latest", "returned_count", "3"),
					resource.TestCheckResourceAttrSet("data.fivenines_agent_releases.latest", "agent_releases.0.version"),
					resource.TestCheckResourceAttrSet("data.fivenines_agent_releases.latest", "agent_releases.0.tag"),
					resource.TestCheckResourceAttrSet("data.fivenines_agent_releases.latest", "agent_releases.0.url"),
					resource.TestCheckResourceAttrSet("data.fivenines_agent_releases.latest", "stale"),
					func(s *terraform.State) error {
						attrs := s.RootModule().Resources["data.fivenines_agent_releases.latest"].Primary.Attributes
						matching, err := strconv.Atoi(attrs["matching_count"])
						if err != nil || matching < 3 {
							return fmt.Errorf("expected matching_count >= returned_count (3), got %q", attrs["matching_count"])
						}
						return nil
					},
				),
			},
		},
	})
}
