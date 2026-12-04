package provider_test

import (
	"fmt"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// The read-only acceptance cases: data sources that create nothing, so they read
// the acceptance organisation's real answer and leave nothing for the sweeper.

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

// The organisation's accounting as production serializes it: the CI
// organisation's plan allows monitors and status pages (CLAUDE.md, "Acceptance
// suite"), so the counters, the breakdown and the feature map are all there to
// read. Their values move as other tests create things, so only presence and
// the invariants are asserted.
func TestAccOrganizationDataSource_accounting(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + `
data "fivenines_organization" "this" {}`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("data.fivenines_organization.this", "monitors_used"),
					resource.TestCheckResourceAttrSet("data.fivenines_organization.this", "status_pages_used"),
					resource.TestCheckResourceAttrSet("data.fivenines_organization.this", "data_retention_months"),
					resource.TestCheckResourceAttrSet("data.fivenines_organization.this", "monitors_by_type.servers"),
					resource.TestCheckResourceAttrSet("data.fivenines_organization.this", "monitors_by_type.odoo_databases"),
					func(s *terraform.State) error {
						attrs := s.RootModule().Resources["data.fivenines_organization.this"].Primary.Attributes
						// The breakdown sums to the total by construction.
						used, _ := strconv.Atoi(attrs["monitors_used"])
						sum := 0
						for _, kind := range []string{"servers", "tasks", "uptime", "network_devices", "mqtt_topic_monitors", "odoo_databases"} {
							n, err := strconv.Atoi(attrs["monitors_by_type."+kind])
							if err != nil {
								return fmt.Errorf("monitors_by_type.%s: %q is not a count", kind, attrs["monitors_by_type."+kind])
							}
							sum += n
						}
						if sum != used {
							return fmt.Errorf("monitors_by_type sums to %d, monitors_used is %d", sum, used)
						}
						features, err := strconv.Atoi(attrs["features.%"])
						if err != nil || features == 0 {
							return fmt.Errorf("expected a non-empty features map, got %q entries", attrs["features.%"])
						}
						// A limit and its remainder are null together.
						if (attrs["monitors_limit"] == "") != (attrs["monitors_remaining"] == "") {
							return fmt.Errorf("monitors_limit %q and monitors_remaining %q disagree on null",
								attrs["monitors_limit"], attrs["monitors_remaining"])
						}
						return nil
					},
				),
			},
		},
	})
}

// The node-type catalogue as production serializes it: every entry carries a
// JSON Schema and an availability verdict, and none carries the name or the
// description the deprecated attributes used to read.
func TestAccWorkflowNodeTypesDataSource_schemaAndAvailability(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + `
data "fivenines_workflow_node_types" "all" {}`,
				Check: func(s *terraform.State) error {
					attrs := s.RootModule().Resources["data.fivenines_workflow_node_types.all"].Primary.Attributes
					count, err := strconv.Atoi(attrs["node_types.#"])
					if err != nil || count == 0 {
						return fmt.Errorf("expected a non-empty catalogue, got %q entries", attrs["node_types.#"])
					}
					for i := 0; i < count; i++ {
						prefix := fmt.Sprintf("node_types.%d.", i)
						if attrs[prefix+"available"] == "" {
							return fmt.Errorf("%s has no available verdict", attrs[prefix+"type"])
						}
						if attrs[prefix+"schema_json"] == "" {
							return fmt.Errorf("%s has no schema_json", attrs[prefix+"type"])
						}
					}
					return nil
				},
			},
		},
	})
}
