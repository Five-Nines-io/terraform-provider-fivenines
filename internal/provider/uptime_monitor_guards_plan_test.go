package provider_test

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// #80: the uptime monitor guards #78 handed over. Each turns a server 422, or
// an apply that fails as an inconsistent result, into a plan-time message or
// a request that converges. Same fake as the #57 / #60 plan tests.

// dnsMonitorConfig is a dns monitor with extra lines in its block.
func dnsMonitorConfig(extra string) string {
	return providerConfig + `
resource "fivenines_uptime_monitor" "test" {
  name            = "API Health"
  protocol        = "dns"
  hostname        = "example.com"
  dns_record_type = "A"
` + extra + `
}`
}

// Item 1: since #60 an omitted confirmation_count keeps the stored one (here
// the server's default, every one of the 3 regions), so narrowing
// probe_region_ids below it used to be a 422 at apply. It is refused at plan
// time now, naming both attributes and the fix, and nothing is sent; with the
// fix applied the next plan is empty. A count above configured regions is
// refused on create too, where the API would lower it and fail the apply.
func TestUptimeMonitorPlan_ConfirmationCountWithinRegions(t *testing.T) {
	fake := newUptimeFake(t)
	planTest(t, fake.handler)

	writes := func() int {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return len(fake.writes)
	}
	var before int
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: monitorConfig(""),
				Check:  resource.TestCheckResourceAttr(monitorAddr, "confirmation_count", "3"),
			},
			{
				PreConfig: func() { before = writes() },
				Config:    monitorConfig(`  probe_region_ids = [1]`),
				ExpectError: regexp.MustCompile(`(?s)confirmation_count is above the number of probe regions.*` +
					`keeps its\s+stored 3.*Set\s+confirmation_count\s+to\s+1\s+or\s+less,\s+or\s+add\s+regions\s+to\s+probe_region_ids`),
			},
			{
				PreConfig: func() {
					if got := writes(); got != before {
						t.Errorf("the refused plan must send nothing, it sent %d write(s)", got-before)
					}
				},
				Config: monitorConfig(`  probe_region_ids   = [1]
  confirmation_count = 1`),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkWrite(fake, "confirmation_count", 1),
					resource.TestCheckResourceAttr(monitorAddr, "confirmation_count", "1"),
					resource.TestCheckResourceAttr(monitorAddr, "probe_region_ids.#", "1"),
				),
			},
			{Config: monitorConfig(`  probe_region_ids   = [1]
  confirmation_count = 1`), PlanOnly: true},
			{
				// Back to the configuration that leaves both out: the stored
				// values hold, so nothing is refused and nothing changes.
				Config:   monitorConfig(""),
				PlanOnly: true,
			},
		},
	})

	// Value: protects=a plan that changes nothing is never refused, even when
	// the server holds a count above the regions (a region removed under the
	// monitor); fails_when=real Terraform's no-op plan is not Raw-equal to the
	// state (a plan modifier marking something unknown, say), so the guard in
	// ModifyPlan never fires and every plan of the configuration is refused;
	// why_new=TestUptimeMonitorModifyPlan builds the equal plan by hand, which
	// cannot show that Terraform plans one; seam=none; no_claim=what an apply
	// that changes something else on such a monitor gets from the API.
	t.Run("a monitor already above its regions plans clean", func(t *testing.T) {
		fake := newUptimeFake(t)
		planTest(t, fake.handler)
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					Config: monitorConfig(`  probe_region_ids = [1]`),
					Check:  resource.TestCheckResourceAttr(monitorAddr, "confirmation_count", "1"),
				},
				{
					PreConfig: func() { fake.set("confirmation_count", 3) },
					Config:    monitorConfig(`  probe_region_ids = [1]`),
					PlanOnly:  true,
				},
			},
		})
	})

	// A region list from another resource is unknown at plan time, but
	// Terraform plans the monitor again during the apply with it known, and
	// the check refuses it there, before any request.
	t.Run("a region list known only at apply is refused before any request", func(t *testing.T) {
		fake := newUptimeFake(t)
		planTest(t, fake.handler)
		regionsFromAnotherResource := monitorConfig(`  probe_region_ids = terraform_data.regions.output`) + `

resource "terraform_data" "regions" {
  input = [1]
}`
		var before int
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					Config: monitorConfig(""),
					Check: resource.ComposeAggregateTestCheckFunc(
						resource.TestCheckResourceAttr(monitorAddr, "confirmation_count", "3"),
						func(_ *terraform.State) error {
							fake.mu.Lock()
							defer fake.mu.Unlock()
							before = len(fake.writes)
							return nil
						},
					),
				},
				{
					Config:      regionsFromAnotherResource,
					ExpectError: regexp.MustCompile(`(?s)confirmation_count is above the number of probe regions.*keeps its\s+stored 3`),
				},
			},
		})
		fake.mu.Lock()
		defer fake.mu.Unlock()
		if got := len(fake.writes); got != before {
			t.Errorf("the refused apply must send nothing, it sent %d write(s)", got-before)
		}
	})

	t.Run("on create", func(t *testing.T) {
		fake := newUptimeFake(t)
		planTest(t, fake.handler)
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{{
				Config: monitorConfig(`  probe_region_ids   = [1, 2]
  confirmation_count = 3`),
				ExpectError: regexp.MustCompile(`(?s)confirmation_count is 3, but probe_region_ids names 2\s+region\(s\)`),
			}},
		})
		if fake.lastWrite() != nil {
			t.Errorf("the refused create must send nothing, it sent %v", fake.lastWrite())
		}
	})
}

// Item 2: a pinned ip_version goes with a move into dns. The dashboard turned
// IPv6 off, so the alias reads "ipv4" (derived from the switches) while the
// column still holds the "auto" written at create; a dns monitor reads the
// column. Not resent, the move would read back "auto" against the planned
// "ipv4" and fail the apply as an inconsistent result. Resent, the API writes
// it to the column and the next plan is empty.
func TestUptimeMonitorPlan_IPVersionGoesWithMoveIntoDNS(t *testing.T) {
	fake := newUptimeFake(t)
	fake.familyMode = true
	planTest(t, fake.handler)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: monitorConfig(`  ip_version = "auto"`)},
			{
				// The refresh reads "ipv4", which the configuration now pins:
				// no change, so the last write is still the create's "auto".
				PreConfig: fake.switchIPv6Off,
				Config:    monitorConfig(`  ip_version = "ipv4"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkWrite(fake, "ip_version", "auto"),
					resource.TestCheckResourceAttr(monitorAddr, "ip_version", "ipv4"),
				),
			},
			{
				Config: dnsMonitorConfig(`  ip_version = "ipv4"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkWrite(fake, "ip_version", "ipv4"),
					checkWrite(fake, "ip_families", nil),
					resource.TestCheckResourceAttr(monitorAddr, "ip_version", "ipv4"),
					resource.TestCheckResourceAttr(monitorAddr, "ip_families.#", "1"),
					resource.TestCheckResourceAttr(monitorAddr, "families.#", "0"),
				),
			},
			{Config: dnsMonitorConfig(`  ip_version = "ipv4"`), PlanOnly: true},
		},
	})
}

// Item 3: moving out of dns with ip_families set. The plan warns (the warning
// itself is pinned by TestUptimeMonitorModifyPlan: the testing framework does
// not surface warnings) and goes ahead. An unchanged list is not sent, so the
// move lands. A changed one lands too on a monitor that never checked versions
// separately; on one that did, it is the API's 422, and the two-apply path the
// warning gives (drop the list for the move, set it again after) converges.
func TestUptimeMonitorPlan_MoveOutOfDNSWithIPFamilies(t *testing.T) {
	https := func(extra string) string { return monitorConfig(extra) }

	t.Run("unchanged list", func(t *testing.T) {
		fake := newUptimeFake(t)
		planTest(t, fake.handler)
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{Config: dnsMonitorConfig(`  ip_families = ["ipv4"]`)},
				{
					Config: https(`  ip_families = ["ipv4"]`),
					Check: resource.ComposeAggregateTestCheckFunc(
						checkWrite(fake, "ip_families", nil),
						checkWrite(fake, "protocol", "https"),
						resource.TestCheckResourceAttr(monitorAddr, "protocol", "https"),
					),
				},
				{Config: https(`  ip_families = ["ipv4"]`), PlanOnly: true},
			},
		})
	})

	// The API refuses a list on the move only for a monitor with version rows,
	// and one created as dns has none: there the changed list goes and lands.
	t.Run("changed list, never checked separately", func(t *testing.T) {
		fake := newUptimeFake(t)
		planTest(t, fake.handler)
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{Config: dnsMonitorConfig(`  ip_families = ["ipv4"]`)},
				{
					Config: https(`  ip_families = ["ipv4", "ipv6"]`),
					Check: resource.ComposeAggregateTestCheckFunc(
						func(_ *terraform.State) error { return sentSet(fake, "ip_families", "ipv4", "ipv6") },
						resource.TestCheckResourceAttr(monitorAddr, "protocol", "https"),
						resource.TestCheckResourceAttr(monitorAddr, "ip_families.#", "2"),
					),
				},
				{Config: https(`  ip_families = ["ipv4", "ipv6"]`), PlanOnly: true},
			},
		})
	})

	// A monitor that checked each version separately before it moved into dns
	// keeps its version rows, and the API refuses the list on the way out.
	t.Run("changed list after version rows takes two applies", func(t *testing.T) {
		fake := newUptimeFake(t)
		fake.familyMode = true
		planTest(t, fake.handler)
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{Config: https(`  ip_families = ["ipv4"]`)},
				{Config: dnsMonitorConfig(`  ip_families = ["ipv4"]`)},
				{
					Config:      https(`  ip_families = ["ipv4", "ipv6"]`),
					ExpectError: regexp.MustCompile(`in two\s+requests`),
				},
				{
					// The first of the two applies: the list left out.
					Config: https(""),
					Check: resource.ComposeAggregateTestCheckFunc(
						checkWrite(fake, "ip_families", nil),
						resource.TestCheckResourceAttr(monitorAddr, "protocol", "https"),
					),
				},
				{
					Config: https(`  ip_families = ["ipv4", "ipv6"]`),
					Check: resource.ComposeAggregateTestCheckFunc(
						func(_ *terraform.State) error { return sentSet(fake, "ip_families", "ipv4", "ipv6") },
						resource.TestCheckResourceAttr(monitorAddr, "ip_families.#", "2"),
					),
				},
				{Config: https(`  ip_families = ["ipv4", "ipv6"]`), PlanOnly: true},
			},
		})
	})
}
