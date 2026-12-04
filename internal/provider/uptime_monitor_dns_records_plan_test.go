package provider_test

import (
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

// #108: dns_expected_records is Optional+Computed. Left out, nothing is sent
// and the records the probe auto-seeds from a dns monitor's first successful
// check are read back without a diff, whether that check lands before the
// apply's read-back or after it; [] clears them; a list pins them. Same fake
// as the #57 / #60 plan tests, which seeds the way Uptime::ResultProcessorJob
// does (firstDNSCheck).

const dnsSeedRecord = "198.51.100.14"

func newDNSSeedFake(t *testing.T) *uptimeFake {
	fake := newUptimeFake(t)
	fake.dnsSeed = []interface{}{dnsSeedRecord}
	planTest(t, fake.handler)
	return fake
}

func dnsRecordsPath() tfjsonpath.Path { return tfjsonpath.New("dns_expected_records") }

func expectDNSRecords(values ...string) plancheck.PlanCheck {
	checks := make([]knownvalue.Check, 0, len(values))
	for _, v := range values {
		checks = append(checks, knownvalue.StringExact(v))
	}
	return plancheck.ExpectKnownValue(monitorAddr, dnsRecordsPath(), knownvalue.ListExact(checks))
}

func renamedDNSMonitorConfig(name, extra string) string {
	return strings.Replace(dnsMonitorConfig(extra), `"API Health"`, `"`+name+`"`, 1)
}

// The issue's case: the seed lands after the create's read-back. The create
// plans the records unknown and sends no key; the refresh that reads the seed
// plans nothing (it planned "-> null" before); an unrelated update plans the
// seed from state and still sends no key, so the seed survives.
func TestUptimeMonitorPlan_DNSRecordsSeedAfterCreate(t *testing.T) {
	fake := newDNSSeedFake(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: dnsMonitorConfig(""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectUnknownValue(monitorAddr, dnsRecordsPath()),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkWrite(fake, "dns_expected_records", nil),
					resource.TestCheckResourceAttr(monitorAddr, "dns_expected_records.#", "0"),
				),
			},
			{Config: dnsMonitorConfig(""), PlanOnly: true},
			{
				PreConfig: fake.firstDNSCheck,
				Config:    dnsMonitorConfig(""),
				PlanOnly:  true,
			},
			{
				Config: renamedDNSMonitorConfig("API Health v2", ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(monitorAddr, plancheck.ResourceActionUpdate),
						expectDNSRecords(dnsSeedRecord),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkWrite(fake, "dns_expected_records", nil),
					resource.TestCheckResourceAttr(monitorAddr, "dns_expected_records.#", "1"),
					resource.TestCheckResourceAttr(monitorAddr, "dns_expected_records.0", dnsSeedRecord),
				),
			},
			{Config: renamedDNSMonitorConfig("API Health v2", ""), PlanOnly: true},
		},
	})
}

// The other order: the first check lands before the create's read-back (or
// an update's), so the apply reads the seed back where the plan said nothing
// was there yet. The plan holds unknown in both, so neither is an
// inconsistent result, and the next plan is empty.
func TestUptimeMonitorPlan_DNSRecordsSeedInsideTheApply(t *testing.T) {
	t.Run("create", func(t *testing.T) {
		fake := newDNSSeedFake(t)
		fake.seedOnWrite = true

		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					Config: dnsMonitorConfig(""),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectUnknownValue(monitorAddr, dnsRecordsPath()),
						},
					},
					Check: resource.ComposeAggregateTestCheckFunc(
						checkWrite(fake, "dns_expected_records", nil),
						resource.TestCheckResourceAttr(monitorAddr, "dns_expected_records.#", "1"),
						resource.TestCheckResourceAttr(monitorAddr, "dns_expected_records.0", dnsSeedRecord),
					),
				},
				{Config: dnsMonitorConfig(""), PlanOnly: true},
			},
		})
	})

	// A dns monitor with no records yet (its first check has not run) is
	// renamed, and the check lands between the refresh and the PATCH's
	// answer. Planning the [] from state would fail the apply.
	t.Run("update", func(t *testing.T) {
		fake := newDNSSeedFake(t)

		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{Config: dnsMonitorConfig("")},
				{
					PreConfig: func() {
						fake.mu.Lock()
						defer fake.mu.Unlock()
						fake.seedOnWrite = true
					},
					Config: renamedDNSMonitorConfig("API Health v2", ""),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectUnknownValue(monitorAddr, dnsRecordsPath()),
						},
					},
					Check: resource.ComposeAggregateTestCheckFunc(
						checkWrite(fake, "dns_expected_records", nil),
						resource.TestCheckResourceAttr(monitorAddr, "dns_expected_records.0", dnsSeedRecord),
					),
				},
				{Config: renamedDNSMonitorConfig("API Health v2", ""), PlanOnly: true},
			},
		})
	})
}

// [] clears, and is sent as []. On a brand-new monitor the first check seeds
// the records anyway (the server stores [] as null, the same as never set), so
// the next plan clears them again; once that check has run nothing seeds
// again, so the records stay cleared and the plan stays empty. Removing the
// attribute afterwards keeps the cleared records, with no diff.
func TestUptimeMonitorPlan_DNSRecordsClearWithEmptyList(t *testing.T) {
	fake := newDNSSeedFake(t)
	cleared := `  dns_expected_records = []`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: dnsMonitorConfig(cleared),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{expectDNSRecords()},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkWrite(fake, "dns_expected_records", []interface{}{}),
					resource.TestCheckResourceAttr(monitorAddr, "dns_expected_records.#", "0"),
				),
			},
			{
				// The first check seeds over the [] once.
				PreConfig: fake.firstDNSCheck,
				Config:    dnsMonitorConfig(cleared),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(monitorAddr, plancheck.ResourceActionUpdate),
						expectDNSRecords(),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkWrite(fake, "dns_expected_records", []interface{}{}),
					resource.TestCheckResourceAttr(monitorAddr, "dns_expected_records.#", "0"),
				),
			},
			{
				// A later check does not seed again: no loop.
				PreConfig: fake.firstDNSCheck,
				Config:    dnsMonitorConfig(cleared),
				PlanOnly:  true,
			},
			{Config: dnsMonitorConfig(""), PlanOnly: true},
			{
				// Empty records on a dns monitor: unknown in an update's plan
				// (the provider cannot see that the first check already ran),
				// nothing sent, and [] read back.
				Config: renamedDNSMonitorConfig("API Health v2", ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectUnknownValue(monitorAddr, dnsRecordsPath()),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkWrite(fake, "dns_expected_records", nil),
					resource.TestCheckResourceAttr(monitorAddr, "dns_expected_records.#", "0"),
				),
			},
			{Config: renamedDNSMonitorConfig("API Health v2", ""), PlanOnly: true},
		},
	})
}

// A list pins the records: sent on create, never overwritten by the seed
// (it writes only over no records), and sent again on every update that
// configures it, so a pinned list replaces a seeded one.
func TestUptimeMonitorPlan_DNSRecordsPinned(t *testing.T) {
	fake := newDNSSeedFake(t)
	pinned := `  dns_expected_records = ["192.0.2.10", "192.0.2.11"]`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: dnsMonitorConfig(pinned),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{expectDNSRecords("192.0.2.10", "192.0.2.11")},
				},
				Check: checkWrite(fake, "dns_expected_records", []interface{}{"192.0.2.10", "192.0.2.11"}),
			},
			{
				PreConfig: fake.firstDNSCheck,
				Config:    dnsMonitorConfig(pinned),
				PlanOnly:  true,
			},
			{
				Config: renamedDNSMonitorConfig("API Health v2", pinned),
				Check:  checkWrite(fake, "dns_expected_records", []interface{}{"192.0.2.10", "192.0.2.11"}),
			},
			{
				// Removing the pin keeps the pinned records: nothing is sent.
				Config:   renamedDNSMonitorConfig("API Health v2", ""),
				PlanOnly: true,
			},
		},
	})
}

// A protocol change does not touch the records server-side, and a
// configuration that leaves them out sends nothing, so a move out of dns
// plans the seeded records from state and keeps them. On the https monitor,
// dns_expected_records = [] clears them (a list is refused there, see
// TestUptimeMonitorPlan_HTTPSRejectsDNSRecords).
func TestUptimeMonitorPlan_DNSRecordsAcrossAProtocolChange(t *testing.T) {
	fake := newDNSSeedFake(t)
	https := providerConfig + `
resource "fivenines_uptime_monitor" "test" {
  name     = "API Health"
  protocol = "https"
  url      = "https://example.com/health"
  hostname = "example.com"
%s
}`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: dnsMonitorConfig("")},
			{
				PreConfig: fake.firstDNSCheck,
				Config:    dnsMonitorConfig(""),
				PlanOnly:  true,
			},
			{
				Config: strings.Replace(https, "%s", "", 1),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(monitorAddr, plancheck.ResourceActionUpdate),
						expectDNSRecords(dnsSeedRecord),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkWrite(fake, "protocol", "https"),
					checkWrite(fake, "dns_expected_records", nil),
					resource.TestCheckResourceAttr(monitorAddr, "dns_expected_records.0", dnsSeedRecord),
				),
			},
			{Config: strings.Replace(https, "%s", "", 1), PlanOnly: true},
			{
				// [] is accepted off dns, and clears what the move kept.
				Config: strings.Replace(https, "%s", "  dns_expected_records = []", 1),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{expectDNSRecords()},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkWrite(fake, "dns_expected_records", []interface{}{}),
					resource.TestCheckResourceAttr(monitorAddr, "dns_expected_records.#", "0"),
				),
			},
			{Config: strings.Replace(https, "%s", "", 1), PlanOnly: true},
		},
	})
}

// Under `ignore_changes = [dns_expected_records]` a pin edited in the
// dashboard is the plan's value, and an unrelated update sends that, not the
// list the configuration still holds: sending the configuration's would
// overwrite the edit and read back different from the plan.
func TestUptimeMonitorPlan_DNSRecordsIgnoreChanges(t *testing.T) {
	fake := newDNSSeedFake(t)
	ignored := `  dns_expected_records = ["192.0.2.10"]
  lifecycle {
    ignore_changes = [dns_expected_records]
  }`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: dnsMonitorConfig(ignored)},
			{
				PreConfig: func() { fake.set("dns_expected_records", []interface{}{"192.0.2.99"}) },
				Config:    dnsMonitorConfig(ignored),
				PlanOnly:  true,
			},
			{
				Config: renamedDNSMonitorConfig("API Health v2", ignored),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{expectDNSRecords("192.0.2.99")},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkWrite(fake, "dns_expected_records", []interface{}{"192.0.2.99"}),
					resource.TestCheckResourceAttr(monitorAddr, "dns_expected_records.0", "192.0.2.99"),
				),
			},
			{Config: renamedDNSMonitorConfig("API Health v2", ignored), PlanOnly: true},
		},
	})
}

// Not cleared by its absence any more, dns_expected_records keeps its own
// "not used by this protocol" message for a list: removing it does not clear
// the records, so the message says how to ([], accepted on every protocol).
func TestUptimeMonitorPlan_HTTPSRejectsDNSRecords(t *testing.T) {
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("the API must not be called for a config that fails validation")
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: monitorConfig(`  dns_expected_records = ["192.0.2.10"]`),
			ExpectError: regexp.MustCompile(`(?s)"https" monitors do not use "dns_expected_records".*keeps\s+any\s+records` +
				`.*set\s+dns_expected_records\s+=\s+\[\]\s+to\s+clear\s+them`),
		}},
	})
}
