package provider_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"testing"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// DELETE /api/v1/workflows/{id} archives the workflow rather than removing the
// row (WorkflowsController#destroy calls archive!), and GET keeps answering 200
// for it. An archived workflow is a destroyed one.
func testAccCheckWorkflowDestroyed() resource.TestCheckFunc {
	return checkDestroyed("fivenines_workflow", func(ctx context.Context, id string) error {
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

// The smallest graph the server publishes: GraphValidator refuses one with no
// node, or with no trigger. A lone host_status trigger needs no data and, with
// no step after it, pages nobody.
const testAccWorkflowGraph = `{"nodes":[{"id":"t","type":"host_status","data":{}}],"edges":[]}`

func testAccWorkflowConfig(name, description string, interval int) string {
	return fmt.Sprintf(providerConfig+`
resource "fivenines_workflow" "test" {
  name             = %[1]q
  description      = %[2]q
  interval_seconds = %[3]d
}
`, name, description, interval)
}

// A workflow with no published graph stays a draft, which is enough to cover
// the metadata lifecycle without depending on the org's node type catalogue.
func TestAccWorkflow_metadataLifecycle(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-workflow")

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckWorkflowDestroyed(),
		Steps: []resource.TestStep{
			{
				Config: testAccWorkflowConfig(name, "created by the acceptance suite", 60),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_workflow.test", "name", name),
					resource.TestCheckResourceAttr("fivenines_workflow.test", "interval_seconds", "60"),
					resource.TestCheckResourceAttr("fivenines_workflow.test", "active", "false"),
					resource.TestCheckResourceAttr("fivenines_workflow.test", "status", "draft"),
					// The create marks it, so the dashboard shows it as Terraform's (#65).
					resource.TestCheckResourceAttr("fivenines_workflow.test", "managed_by", "terraform"),
					// A draft has no published version and no derived trigger.
					resource.TestCheckNoResourceAttr("fivenines_workflow.test", "published_version_id"),
				),
			},
			{
				ResourceName:      "fivenines_workflow.test",
				ImportState:       true,
				ImportStateVerify: true,
				// The graph is no longer ignored: Read follows published_version_id
				// to the version endpoint, and a draft has nothing published, so
				// both sides of the comparison are null.
			},
			{
				Config: testAccWorkflowConfig(name+"-renamed", "updated by the acceptance suite", 300),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_workflow.test", "name", name+"-renamed"),
					resource.TestCheckResourceAttr("fivenines_workflow.test", "interval_seconds", "300"),
				),
			},
		},
	})
}

// Reformatting the graph must not publish a new version. The plan still shows an
// in-place update: the framework applies semantic equality in ReadResource,
// CreateResource and UpdateResource but not in PlanResourceChange, so a
// reformatted config always differs from the stored string at plan time. What
// jsontypes.Normalized buys is that shouldPublishGraph suppresses the republish,
// which is the part that actually costs something — asserted here by pinning the
// published version id across the reformat.
func TestAccWorkflow_executionGraphIgnoresFormatting(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-workflow")

	config := func(graph string) string {
		return fmt.Sprintf(providerConfig+`
resource "fivenines_workflow" "test" {
  name                 = %[1]q
  execution_graph_json = %[2]q
}
`, name, graph)
	}

	compact := testAccWorkflowGraph
	reformatted := "{\n  \"edges\": [],\n  \"nodes\": [\n    {\"data\": {}, \"id\": \"t\", \"type\": \"host_status\"}\n  ]\n}"
	var publishedBefore string

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckWorkflowDestroyed(),
		Steps: []resource.TestStep{
			{
				Config: config(compact),
				Check:  captureAttr("fivenines_workflow.test", "published_version_id", &publishedBefore),
			},
			{
				Config: config(reformatted),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("fivenines_workflow.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: expectAttrUnchanged("fivenines_workflow.test", "published_version_id", &publishedBefore),
			},
		},
	})
}

// A workflow archived outside Terraform (deleted in the dashboard, or by the
// API as here) leaves state, so the next plan creates a fresh workflow instead
// of patching the archived one, and under `active = true` reviving it. Both
// `active` values, since each failed differently before: no drift at all under
// false, a revival under true.
func TestAccWorkflow_archivedWorkflowLeavesState(t *testing.T) {
	for _, active := range []bool{false, true} {
		t.Run(fmt.Sprintf("active=%t", active), func(t *testing.T) {
			name := acctest.RandomWithPrefix("tf-acc-workflow")
			config := fmt.Sprintf(providerConfig+`
resource "fivenines_workflow" "test" {
  name                 = %[1]q
  execution_graph_json = %[2]q
  active               = %[3]t
}
`, name, testAccWorkflowGraph, active)
			var archivedID string

			resource.Test(t, resource.TestCase{
				PreCheck:                 func() { testAccPreCheck(t) },
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				CheckDestroy:             testAccCheckWorkflowDestroyed(),
				Steps: []resource.TestStep{
					{
						Config: config,
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr("fivenines_workflow.test", "managed_by", "terraform"),
							resource.TestCheckResourceAttr("fivenines_workflow.test", "active", fmt.Sprintf("%t", active)),
							captureAttr("fivenines_workflow.test", "id", &archivedID),
						),
					},
					{
						PreConfig: func() {
							id, err := strconv.ParseInt(archivedID, 10, 64)
							if err != nil {
								t.Fatalf("parsing the workflow id %q: %v", archivedID, err)
							}
							if err := testAccClient().DeleteWorkflow(context.Background(), id); err != nil {
								t.Fatalf("archiving workflow %d out of band: %v", id, err)
							}
						},
						Config: config,
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{
								plancheck.ExpectResourceAction("fivenines_workflow.test", plancheck.ResourceActionCreate),
							},
						},
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr("fivenines_workflow.test", "active", fmt.Sprintf("%t", active)),
							func(state *terraform.State) error {
								rs := state.RootModule().Resources["fivenines_workflow.test"]
								if rs == nil || rs.Primary.ID == archivedID {
									return fmt.Errorf("the archived workflow %s is still the one in state", archivedID)
								}
								return nil
							},
						),
					},
				},
			})
		})
	}
}

// captureAttr records an attribute value so a later step can assert it did not
// move. TestCheckResourceAttrPair cannot express this: pointing it at the same
// resource and the same attribute compares a value to itself and always passes.
func captureAttr(resourceName, attr string, out *string) resource.TestCheckFunc {
	return func(state *terraform.State) error {
		rs, ok := state.RootModule().Resources[resourceName]
		if !ok {
			return fmt.Errorf("%s not found in state", resourceName)
		}
		value, ok := rs.Primary.Attributes[attr]
		if !ok || value == "" {
			return fmt.Errorf("%s.%s is not set", resourceName, attr)
		}
		*out = value
		return nil
	}
}

func expectAttrUnchanged(resourceName, attr string, want *string) resource.TestCheckFunc {
	return func(state *terraform.State) error {
		rs, ok := state.RootModule().Resources[resourceName]
		if !ok {
			return fmt.Errorf("%s not found in state", resourceName)
		}
		if got := rs.Primary.Attributes[attr]; got != *want {
			return fmt.Errorf("%s.%s changed from %q to %q; the reformat republished",
				resourceName, attr, *want, got)
		}
		return nil
	}
}

// The graph is read back from the published version, so importing a workflow
// that has one recovers it — the point of #10.
//
// The comparison is semantic, not byte-for-byte: state holds the string the
// configuration wrote, while an import holds the API's re-serialisation of the
// same graph, and nothing promises those agree on key order. ImportStateVerify
// compares raw strings, so the graph is excluded there and checked properly here.
func TestAccWorkflow_importRecoversThePublishedGraph(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-workflow")
	graph := testAccWorkflowGraph

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckWorkflowDestroyed(),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(providerConfig+`
resource "fivenines_workflow" "test" {
  name                 = %[1]q
  execution_graph_json = %[2]q
}
`, name, graph),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("fivenines_workflow.test", "published_version_id"),
					resource.TestCheckResourceAttr("fivenines_workflow.test", "execution_graph_json", graph),
				),
			},
			{
				ResourceName:            "fivenines_workflow.test",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"execution_graph_json"},
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("expected 1 imported instance, got %d", len(states))
					}
					imported := states[0].Attributes["execution_graph_json"]
					if imported == "" {
						return fmt.Errorf("import did not recover the published graph")
					}
					var want, got interface{}
					if err := json.Unmarshal([]byte(graph), &want); err != nil {
						return err
					}
					if err := json.Unmarshal([]byte(imported), &got); err != nil {
						return fmt.Errorf("imported graph is not valid JSON: %w", err)
					}
					if !reflect.DeepEqual(want, got) {
						return fmt.Errorf("imported graph %s is not the published graph %s", imported, graph)
					}
					return nil
				},
			},
		},
	})
}
