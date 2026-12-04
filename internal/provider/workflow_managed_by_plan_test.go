package provider_test

import (
	"fmt"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

const workflowAddr = "fivenines_workflow.test"

// checkFake runs an assertion on the fake under its lock, as a step's Check.
func checkFake(f *workflowLifecycleFake, check func() error) resource.TestCheckFunc {
	return func(*terraform.State) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		return check()
	}
}

// A new workflow is marked by its create request, reads back "terraform", and
// the second plan is empty (#65).
func TestWorkflowPlan_CreateMarksTheWorkflowTerraformManaged(t *testing.T) {
	fake := &workflowLifecycleFake{}
	planTest(t, fake.serve)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: workflowLifecycleConfig(lifecycleGraph, ""),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{
					plancheck.ExpectKnownValue(workflowAddr, tfjsonpath.New("managed_by"), knownvalue.StringExact("terraform")),
				},
			},
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(workflowAddr, "managed_by", "terraform"),
				checkFake(fake, func() error {
					if len(fake.writes) == 0 || fake.writes[0]["managed_by"] != "terraform" {
						return fmt.Errorf("the create body did not carry managed_by = terraform: %v", fake.writes)
					}
					return nil
				}),
			),
		}, {
			Config:   workflowLifecycleConfig(lifecycleGraph, ""),
			PlanOnly: true,
		}},
	})
}

// A workflow with no mark (created by an earlier provider version, imported, or
// cleared by an API write that sent null) plans one in-place update that marks
// it, and nothing after it. The fake moves updated_at when the mark changes, as
// the server's save does: the update plan has to leave it unknown, or the apply
// fails with "Provider produced inconsistent result" on updated_at.
func TestWorkflowPlan_AnUnmarkedWorkflowIsMarkedOnce(t *testing.T) {
	fake := &workflowLifecycleFake{}
	planTest(t, fake.serve)
	var writesBefore, publishesBefore int

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: workflowLifecycleConfig(lifecycleGraph, ""),
		}, {
			PreConfig: func() {
				fake.mu.Lock()
				defer fake.mu.Unlock()
				fake.managedBy = nil
				// The create left updated_at at the marked value: back to the
				// earlier one, so the marking PATCH really moves it and a plan
				// that kept it known fails the apply, not just the plan check.
				fake.updatedAt = ""
				writesBefore = len(fake.writes)
				publishesBefore = countAction(fake.actions, "publish")
			},
			Config: workflowLifecycleConfig(lifecycleGraph, ""),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(workflowAddr, plancheck.ResourceActionUpdate),
					plancheck.ExpectKnownValue(workflowAddr, tfjsonpath.New("managed_by"), knownvalue.StringExact("terraform")),
					plancheck.ExpectUnknownValue(workflowAddr, tfjsonpath.New("updated_at")),
				},
			},
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(workflowAddr, "managed_by", "terraform"),
				resource.TestCheckResourceAttr(workflowAddr, "updated_at", "2026-02-01T00:00:00Z"),
				checkFake(fake, func() error {
					patches := fake.writes[writesBefore:]
					if len(patches) != 1 || patches[0]["managed_by"] != "terraform" {
						return fmt.Errorf("expected one PATCH carrying managed_by = terraform, got %v", patches)
					}
					if n := countAction(fake.actions, "publish"); n != publishesBefore {
						return fmt.Errorf("marking the workflow published a new version (%d publishes, was %d)", n, publishesBefore)
					}
					return nil
				}),
			),
		}, {
			Config:   workflowLifecycleConfig(lifecycleGraph, ""),
			PlanOnly: true,
		}},
	})
}

// An API that drops managed_by (older than the field) must neither taint a
// working workflow nor end in core's opaque "inconsistent result after apply":
// the create warns and keeps the workflow, the refresh reads the null, and the
// marking update fails with the provider's error naming the cause, in place.
func TestWorkflowPlan_AMarkTheAPIDropsIsAClearErrorNotAReplacement(t *testing.T) {
	fake := &workflowLifecycleFake{dropsManagedBy: true}
	planTest(t, fake.serve)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: workflowLifecycleConfig(lifecycleGraph, ""),
			Check:  resource.TestCheckResourceAttr(workflowAddr, "managed_by", "terraform"),
			// The refresh reads the server's null and plans the marking again.
			ExpectNonEmptyPlan: true,
		}, {
			Config:      workflowLifecycleConfig(lifecycleGraph, ""),
			ExpectError: regexp.MustCompile(`Managed-by mark not kept`),
		}, {
			// Still the one workflow: the error replaced nothing.
			Config:             workflowLifecycleConfig(lifecycleGraph, ""),
			PlanOnly:           true,
			ExpectNonEmptyPlan: true,
		}},
	})
	fake.mu.Lock()
	defer fake.mu.Unlock()
	// The closing destroy archives the one workflow; any earlier delete, or a
	// second create, is a replacement.
	if fake.creates != 1 || slices.Index(fake.actions, "delete") != len(fake.actions)-1 {
		t.Errorf("creates %d, actions %v: the dropped mark replaced the workflow", fake.creates, fake.actions)
	}
}

// DELETE archives a workflow and GET keeps answering 200 for it, so a workflow
// archived outside Terraform (deleted in the dashboard) has to leave state and
// plan a fresh create. Before, under `active = false` the plan showed nothing,
// and under `active = true` the apply patched the archived workflow and called
// /activate on it, reviving it.
func TestWorkflowPlan_AnArchivedWorkflowLeavesState(t *testing.T) {
	for _, active := range []string{"false", "true"} {
		t.Run("active="+active, func(t *testing.T) {
			fake := &workflowLifecycleFake{}
			planTest(t, fake.serve)
			var actionsBefore int

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config: workflowLifecycleConfig(lifecycleGraph, active),
				}, {
					PreConfig: func() {
						fake.mu.Lock()
						defer fake.mu.Unlock()
						fake.status = "archived"
						actionsBefore = len(fake.actions)
					},
					Config: workflowLifecycleConfig(lifecycleGraph, active),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(workflowAddr, plancheck.ResourceActionCreate),
						},
					},
					Check: resource.ComposeAggregateTestCheckFunc(
						resource.TestCheckResourceAttr(workflowAddr, "active", active),
						checkFake(fake, func() error {
							// The replacement's create publishes its graph first: an
							// /activate before any publish is the archived one revived.
							after := fake.actions[actionsBefore:]
							if len(after) == 0 || after[0] != "publish" {
								return fmt.Errorf("actions after the archive %v: the archived workflow was reused, not replaced", after)
							}
							return nil
						}),
					),
				}, {
					Config:   workflowLifecycleConfig(lifecycleGraph, active),
					PlanOnly: true,
				}},
			})
		})
	}
}

func countAction(actions []string, action string) int {
	n := 0
	for _, a := range actions {
		if a == action {
			n++
		}
	}
	return n
}
