package provider_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// fivenines_dashboard_share and the section destroy (#69), against
// fakeDashboardAPI (dashboard_plan_test.go): an idempotent POST /share, a
// DELETE /share that revokes, and a section DELETE that releases or deletes
// its panels by its `panels` query parameter.

const shareDashboardOnly = providerConfig + `
resource "fivenines_dashboard" "test" {
  name = "Fleet health"
}
`

const shareDashboardShared = shareDashboardOnly + `
resource "fivenines_dashboard_share" "test" {
  dashboard_id = fivenines_dashboard.test.id
}
`

// Share on, an empty second plan, import, then share off: removing the
// resource revokes the link and plans nothing after.
func TestDashboardSharePlan_ShareThenUnshare(t *testing.T) {
	api := newFakeDashboardAPI()
	planTest(t, api.handler())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: shareDashboardShared,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("fivenines_dashboard_share.test", "id", "12"),
				resource.TestCheckResourceAttr("fivenines_dashboard_share.test", "dashboard_id", "12"),
				// The URL the API returned, verbatim: never one the provider built.
				resource.TestCheckResourceAttr("fivenines_dashboard_share.test", "share_url", "https://fivenines.test/share/dashboard/fake-slug-1"),
			),
		}, {
			// The dashboard's read-only `shared` follows on refresh, and the
			// change outside its own configuration plans nothing.
			Config: shareDashboardShared,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("fivenines_dashboard.test", "shared", "true"),
				resource.TestCheckResourceAttr("fivenines_dashboard.test", "share_url", "https://fivenines.test/share/dashboard/fake-slug-1"),
			),
		}, {
			Config:   shareDashboardShared,
			PlanOnly: true,
		}, {
			ResourceName:      "fivenines_dashboard_share.test",
			ImportState:       true,
			ImportStateId:     "12",
			ImportStateVerify: true,
		}, {
			Config: shareDashboardOnly,
			Check: func(_ *terraform.State) error {
				api.mu.Lock()
				defer api.mu.Unlock()
				if api.shared || api.unshares != 1 {
					return fmt.Errorf("removing the share resource must revoke the link once: shared=%v unshares=%d", api.shared, api.unshares)
				}
				return nil
			},
		}, {
			Config:   shareDashboardOnly,
			PlanOnly: true,
		}},
	})
}

// A dashboard shared with its Share button, while the configuration says
// nothing about sharing, must not plan an unshare.
func TestDashboardSharePlan_SharedInTheDashboardPlansNothing(t *testing.T) {
	api := newFakeDashboardAPI()
	planTest(t, api.handler())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: shareDashboardOnly,
		}, {
			PreConfig: func() {
				api.mu.Lock()
				defer api.mu.Unlock()
				api.shared = true
				api.shareURL = "https://fivenines.test/share/dashboard/from-the-button"
			},
			Config:   shareDashboardOnly,
			PlanOnly: true,
		}, {
			Config: shareDashboardOnly,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("fivenines_dashboard.test", "shared", "true"),
				func(_ *terraform.State) error {
					api.mu.Lock()
					defer api.mu.Unlock()
					if !api.shared || api.unshares != 0 {
						return fmt.Errorf("an apply that says nothing about sharing revoked the link: shared=%v unshares=%d", api.shared, api.unshares)
					}
					return nil
				},
			),
		}},
	})
}

// A link revoked in the dashboard leaves state, so the next plan shares the
// dashboard again (with a new URL: a revoked slug never comes back).
func TestDashboardSharePlan_RevokedInTheDashboardPlansAReshare(t *testing.T) {
	api := newFakeDashboardAPI()
	planTest(t, api.handler())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: shareDashboardShared,
		}, {
			PreConfig: func() {
				api.mu.Lock()
				defer api.mu.Unlock()
				api.shared = false
			},
			Config:             shareDashboardShared,
			PlanOnly:           true,
			ExpectNonEmptyPlan: true,
		}, {
			Config: shareDashboardShared,
			Check:  resource.TestCheckResourceAttr("fivenines_dashboard_share.test", "share_url", "https://fivenines.test/share/dashboard/fake-slug-2"),
		}},
	})
}

// Sharing an already shared dashboard adopts its link rather than minting a
// new one: the API's share is idempotent, so a link already handed out keeps
// working.
func TestDashboardSharePlan_AdoptsAnExistingLink(t *testing.T) {
	api := newFakeDashboardAPI()
	planTest(t, api.handler())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: shareDashboardOnly,
		}, {
			PreConfig: func() {
				api.mu.Lock()
				defer api.mu.Unlock()
				api.shared = true
				api.shareURL = "https://fivenines.test/share/dashboard/from-the-button"
			},
			Config: shareDashboardShared,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("fivenines_dashboard_share.test", "share_url", "https://fivenines.test/share/dashboard/from-the-button"),
				func(_ *terraform.State) error {
					api.mu.Lock()
					defer api.mu.Unlock()
					if api.mints != 0 {
						return fmt.Errorf("sharing a shared dashboard minted a new link")
					}
					return nil
				},
			),
		}},
	})
}

// The share URL is Sensitive: a plan that outputs it unmarked is refused by
// Terraform itself, which is how a configuration would otherwise print the
// credential.
func TestDashboardSharePlan_URLIsSensitive(t *testing.T) {
	planTest(t, newFakeDashboardAPI().handler())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: shareDashboardShared + `
output "link" {
  value = fivenines_dashboard_share.test.share_url
}`,
			ExpectError: regexp.MustCompile(`(?s)Output refers to sensitive values`),
		}},
	})
}

// --- Section destroy ---

// Destroying a section keeps the panels in it: the provider asks the API to
// RELEASE them (`panels=release`), never to delete them, so a panel that is a
// fivenines_dashboard_visualization of its own survives with no section.
// ignore_changes keeps the panel in the section until the section's DELETE
// runs; without it Terraform moves the panel out first and the test would
// prove nothing.
func TestDashboardSectionPlan_DestroyKeepsAManagedPanel(t *testing.T) {
	api := newFakeDashboardAPI()
	planTest(t, api.handler())

	withSection := shareDashboardOnly + `
resource "fivenines_dashboard_section" "compute" {
  dashboard_id = fivenines_dashboard.test.id
  name         = "Compute"
}

resource "fivenines_dashboard_visualization" "cpu" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "cpu_usage"
  section      = fivenines_dashboard_section.compute.name

  lifecycle {
    ignore_changes = [section]
  }
}`
	sectionGone := shareDashboardOnly + `
resource "fivenines_dashboard_visualization" "cpu" {
  dashboard_id = fivenines_dashboard.test.id
  metric       = "cpu_usage"

  lifecycle {
    ignore_changes = [section]
  }
}`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: withSection,
			Check:  resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "section", "Compute"),
		}, {
			Config: sectionGone,
			Check: resource.ComposeAggregateTestCheckFunc(
				func(_ *terraform.State) error {
					api.mu.Lock()
					defer api.mu.Unlock()
					if api.sectionDeletes != 1 || api.sectionDeletePanels != "release" {
						return fmt.Errorf("expected one section DELETE with panels=release, got %d with %q", api.sectionDeletes, api.sectionDeletePanels)
					}
					if api.panel == nil {
						return fmt.Errorf("the section destroy deleted the managed panel")
					}
					return nil
				},
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "id", "88"),
			),
		}, {
			// The refresh reads the released panel (no section, moved below the
			// grid) and the configuration owns neither: nothing to do.
			Config: sectionGone,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckNoResourceAttr("fivenines_dashboard_visualization.cpu", "section"),
				resource.TestCheckResourceAttr("fivenines_dashboard_visualization.cpu", "layout.y", "100"),
			),
		}, {
			Config:   sectionGone,
			PlanOnly: true,
		}},
	})
}
