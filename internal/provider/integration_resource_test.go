package provider_test

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/config"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

func testAccCheckIntegrationDestroyed() resource.TestCheckFunc {
	return checkDestroyed("fivenines_integration", func(ctx context.Context, id string) error {
		numericID, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			return err
		}
		_, err = testAccClient().GetIntegration(ctx, numericID)
		return err
	})
}

func testAccIntegrationWebhookConfig(name, url string) string {
	return fmt.Sprintf(providerConfig+`
resource "fivenines_integration" "test" {
  type = "webhook"
  name = %[1]q
  url  = %[2]q
}
`, name, url)
}

// Webhook is the only creatable type that needs no third-party credential, so
// it is the only one whose full lifecycle an unattended run can drive: pagerduty
// validates its routing key by firing a live alert into someone's on-call
// rotation, and pushover needs a real application token.
//
// There is deliberately no ImportState step. Every argument that identifies a
// channel is write-only, so an imported resource plans an immediate
// destroy-and-recreate; the resource does not implement ImportState at all.
func TestAccIntegration_webhookLifecycle(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-hook")
	url := fmt.Sprintf("https://example.com/hooks/%s", name)

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckIntegrationDestroyed(),
		Steps: []resource.TestStep{
			{
				Config: testAccIntegrationWebhookConfig(name, url),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_integration.test", "type", "webhook"),
					resource.TestCheckResourceAttr("fivenines_integration.test", "name", name),
					resource.TestCheckResourceAttr("fivenines_integration.test", "url", url),
					resource.TestCheckResourceAttr("fivenines_integration.test", "verify_webhook", "false"),
					// Unverified until the endpoint echoes the token back, and a
					// workflow notification node refuses to deliver until then.
					resource.TestCheckResourceAttr("fivenines_integration.test", "verified", "false"),
					// Returned once, by this create, and never readable again —
					// if these are empty the secret is gone for good.
					resource.TestCheckResourceAttrSet("fivenines_integration.test", "webhook_signing_secret"),
					resource.TestCheckResourceAttrSet("fivenines_integration.test", "webhook_verification_token"),
					resource.TestCheckResourceAttrSet("fivenines_integration.test", "webhook_verification_header"),
					resource.TestCheckResourceAttrSet("fivenines_integration.test", "id"),
				),
			},
			{
				// No PATCH exists, so every argument is RequiresReplace. This
				// proves the plan replaces rather than trying an in-place update
				// that would land in the unreachable Update method.
				Config: testAccIntegrationWebhookConfig(name, url+"-changed"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_integration.test", "url", url+"-changed"),
				),
			},
		},
	})
}

// The name the server falls back to when the configuration omits one is the
// channel's own identifier, the URL, cut to 40 characters the Rails way
// (`url.truncate(40)` in IntegrationsController: 37 characters and "..."). That only works because `name` is
// Optional+Computed; as Optional-only the apply would fail with an
// inconsistent-result error the moment the server filled it in.
func TestAccIntegration_webhookNameDefaultsToURL(t *testing.T) {
	url := fmt.Sprintf("https://example.com/hooks/%s", acctest.RandomWithPrefix("tf-acc-unnamed"))

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckIntegrationDestroyed(),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(providerConfig+`
resource "fivenines_integration" "test" {
  type = "webhook"
  url  = %[1]q
}
`, url),
				Check: resource.TestCheckResourceAttr("fivenines_integration.test", "name", railsTruncate(url, 40)),
			},
		},
	})
}

// These never reach the API: ValidateConfig rejects them at plan time. That is
// the point — for pagerduty an apply that got as far as the API would have sent
// a live test alert before failing.
func TestAccIntegration_rejectsUncreatableTypes(t *testing.T) {
	for _, tc := range []struct {
		integrationType string
		wantErr         *regexp.Regexp
	}{
		{"slack", regexp.MustCompile(`Settings > Integrations`)},
		{"email", regexp.MustCompile(`6-digit code`)},
		{"carrier_pigeon", regexp.MustCompile(`not a known integration type`)},
	} {
		t.Run(tc.integrationType, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				PreCheck:                 func() { testAccPreCheck(t) },
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config: fmt.Sprintf(providerConfig+`
resource "fivenines_integration" "test" {
  type = %[1]q
}
`, tc.integrationType),
					ExpectError: tc.wantErr,
				}},
			})
		})
	}
}

func TestAccIntegration_rejectsMissingAndForeignAttributes(t *testing.T) {
	for name, tc := range map[string]struct {
		config  string
		wantErr *regexp.Regexp
	}{
		"webhook without url": {
			config:  `type = "webhook"`,
			wantErr: regexpMissingRequired,
		},
		"pagerduty without name": {
			config:  `type = "pagerduty"` + "\n  routing_key = \"k\"",
			wantErr: regexpMissingRequired,
		},
		"routing_key on a webhook": {
			config:  `type = "webhook"` + "\n  url = \"https://example.com/h\"\n  routing_key = \"k\"",
			wantErr: regexp.MustCompile(`do not use "routing_key"`),
		},
		"mattermost without name": {
			config:  `type = "mattermost"` + "\n  url = \"https://chat.example.com/hooks/abcdefghij0123456789klmnop\"",
			wantErr: regexpMissingRequired,
		},
		"mattermost without url": {
			config:  `type = "mattermost"`,
			wantErr: regexpMissingRequired,
		},
	} {
		t.Run(name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				PreCheck:                 func() { testAccPreCheck(t) },
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config: fmt.Sprintf(providerConfig+`
resource "fivenines_integration" "test" {
  %s
}
`, tc.config),
					ExpectError: tc.wantErr,
				}},
			})
		})
	}
}

// testAccMattermostURLEnv names the incoming webhook URL of a real Mattermost
// channel the server can post to. Creating a Mattermost channel posts a
// "connected" message to it, and only a 2xx creates the channel, so there is no
// way to drive this lifecycle without one; unset, the test skips.
const testAccMattermostURLEnv = "FIVENINES_ACC_MATTERMOST_URL"

func testAccIntegrationMattermostConfig(name string) string {
	return fmt.Sprintf(providerConfig+`
variable "mattermost_url" {
  type      = string
  sensitive = true
}

resource "fivenines_integration" "test" {
  type = "mattermost"
  name = %[1]q
  url  = var.mattermost_url
}
`, name)
}

// Each step that creates the channel posts a message to it: one for the create,
// one for the rename's replacement. The rename has to destroy the old channel
// before creating the new one, since the server refuses a URL that is still
// connected in the organisation. A crashed run leaves the channel connected
// until the sweeper removes it, an hour later; a run inside that hour fails its
// create with "already connected".
func TestAccIntegration_mattermostLifecycle(t *testing.T) {
	hookURL := os.Getenv(testAccMattermostURLEnv)
	if hookURL == "" {
		t.Skipf("%s is not set: a Mattermost channel can only be created against a real incoming webhook", testAccMattermostURLEnv)
	}
	name := acctest.RandomWithPrefix("tf-acc-mattermost")
	vars := config.Variables{"mattermost_url": config.StringVariable(hookURL)}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckIntegrationDestroyed(),
		Steps: []resource.TestStep{
			{
				Config:          testAccIntegrationMattermostConfig(name),
				ConfigVariables: vars,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_integration.test", "type", "mattermost"),
					resource.TestCheckResourceAttr("fivenines_integration.test", "name", name),
					// Not TestCheckResourceAttr: its failure message prints both
					// values, and the go test -v log is uploaded as an artifact,
					// where GitHub does not mask secrets.
					resource.TestCheckResourceAttrWith("fivenines_integration.test", "url", func(got string) error {
						if got != hookURL {
							return fmt.Errorf("url in state differs from the configured webhook URL (values withheld)")
						}
						return nil
					}),
					// The connect message was the proof: verified from the start.
					resource.TestCheckResourceAttr("fivenines_integration.test", "verified", "true"),
					resource.TestCheckNoResourceAttr("fivenines_integration.test", "webhook_signing_secret"),
					resource.TestCheckResourceAttrSet("fivenines_integration.test", "id"),
				),
			},
			{
				Config:          testAccIntegrationMattermostConfig(name),
				ConfigVariables: vars,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config:          testAccIntegrationMattermostConfig(name + "-renamed"),
				ConfigVariables: vars,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("fivenines_integration.test", plancheck.ResourceActionDestroyBeforeCreate),
					},
				},
				Check: resource.TestCheckResourceAttr("fivenines_integration.test", "name", name+"-renamed"),
			},
		},
	})
}

// railsTruncate is ActiveSupport's String#truncate with its default "..."
// omission: a string over n characters keeps n-3 of them and ends in "...".
func railsTruncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-3] + "..."
}
