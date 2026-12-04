package provider_test

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func testAccCheckUptimeMonitorDestroyed() resource.TestCheckFunc {
	return checkDestroyed("fivenines_uptime_monitor", func(ctx context.Context, id string) error {
		_, _, err := testAccClient().GetUptimeMonitor(ctx, id)
		return err
	})
}

func testAccUptimeMonitorHTTPSConfig(name, url string, interval int) string {
	return fmt.Sprintf(providerConfig+`
resource "fivenines_uptime_monitor" "test" {
  name             = %[1]q
  protocol         = "https"
  url              = %[2]q
  interval_seconds = %[3]d
}
`, name, url, interval)
}

func TestAccUptimeMonitor_httpsLifecycle(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-monitor")

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckUptimeMonitorDestroyed(),
		Steps: []resource.TestStep{
			{
				Config: testAccUptimeMonitorHTTPSConfig(name, "https://example.com/health", 300),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "name", name),
					resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "url", "https://example.com/health"),
					resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "http_method", "GET"),
					resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "ip_version", "auto"),
					// Nothing IP-related was sent (#57), so the server's choice:
					// both versions, the alias's "auto".
					resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "ip_families.#", "2"),
					resource.TestCheckResourceAttrSet("fivenines_uptime_monitor.test", "families.#"),
					// #60: the thresholds were not sent either, so the server's
					// create defaults (every region must fail, 3 to recover).
					resource.TestCheckResourceAttrSet("fivenines_uptime_monitor.test", "confirmation_count"),
					resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "recovery_count", "3"),
					resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "host_ids.#", "0"),
					resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "follow_redirects", "true"),
					// Unset optional attributes must read back as null.
					resource.TestCheckNoResourceAttr("fivenines_uptime_monitor.test", "keyword"),
					resource.TestCheckNoResourceAttr("fivenines_uptime_monitor.test", "port"),
					resource.TestCheckNoResourceAttr("fivenines_uptime_monitor.test", "dns_record_type"),
				),
			},
			{
				ResourceName:      "fivenines_uptime_monitor.test",
				ImportState:       true,
				ImportStateVerify: true,
				// The monitor starts checking as soon as it exists, so by the
				// import its first check may have landed: these move on their
				// own and are not what the import is proving.
				ImportStateVerifyIgnore: []string{
					"status",
					"last_check_at",
					"next_check_at",
					"last_error",
					"ssl_expires_at",
					"ssl_issued_at",
					"ssl_certificate",
					"families",
					"updated_at",
				},
			},
			{
				Config: testAccUptimeMonitorHTTPSConfig(name+"-renamed", "https://example.com/status", 600),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "name", name+"-renamed"),
					resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "url", "https://example.com/status"),
					resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "interval_seconds", "600"),
				),
			},
		},
	})
}

// Dropping keyword from the configuration has to clear it on the API. With
// `omitempty` the key never reached the request body and the keyword stuck.
func TestAccUptimeMonitor_clearsKeyword(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-monitor")

	withKeyword := fmt.Sprintf(providerConfig+`
resource "fivenines_uptime_monitor" "test" {
  name     = %[1]q
  protocol = "https"
  url      = "https://example.com/health"
  keyword  = "healthy"
}
`, name)

	withoutKeyword := fmt.Sprintf(providerConfig+`
resource "fivenines_uptime_monitor" "test" {
  name     = %[1]q
  protocol = "https"
  url      = "https://example.com/health"
}
`, name)

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckUptimeMonitorDestroyed(),
		Steps: []resource.TestStep{
			{
				Config: withKeyword,
				Check:  resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "keyword", "healthy"),
			},
			{
				Config: withoutKeyword,
				Check:  resource.TestCheckNoResourceAttr("fivenines_uptime_monitor.test", "keyword"),
			},
		},
	})
}

// dns_expected_records is the array version of the same bug: the API normalises
// an emptied list to null, and `omitempty` meant the provider could never send
// the empty list that gets it there.
//
// Step 1 waits for the monitor's first check before step 2 clears the list
// (#104). The server auto-seeds the list from the first successful check when
// it finds it empty and the monitor has no DNS record event yet, so a clear
// that lands before that check is processed gets re-seeded with the live
// records, and the refresh after step 2 plans to remove them.
func TestAccUptimeMonitor_clearsDNSExpectedRecords(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-monitor")

	dnsConfig := func(records string) string {
		return fmt.Sprintf(providerConfig+`
resource "fivenines_uptime_monitor" "test" {
  name                 = %[1]q
  protocol             = "dns"
  hostname             = "example.com"
  dns_record_type      = "A"
  dns_expected_records = %[2]s
}
`, name, records)
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckUptimeMonitorDestroyed(),
		Steps: []resource.TestStep{
			{
				Config: dnsConfig(`["93.184.216.34"]`),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "dns_expected_records.#", "1"),
					resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "dns_expected_records.0", "93.184.216.34"),
					testAccWaitForFirstCheck(t, "fivenines_uptime_monitor.test"),
				),
			},
			{
				Config: dnsConfig(`[]`),
				Check:  resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "dns_expected_records.#", "0"),
			},
		},
	})
}

// firstCheckTimeout bounds testAccWaitForFirstCheck. The first check runs
// about a second after the monitor is created; this leaves room for a missed
// first round and the next one, a little over a minute later.
const firstCheckTimeout = 3 * time.Minute

// testAccWaitForFirstCheck polls the monitor until its first successful check
// has been processed: last_check_at set and last_error still null. A step
// that clears a dns monitor's pinned dns_expected_records (on purpose, or by
// moving it out of dns) needs it on the step before.
//
// That is the point after which the server never auto-seeds
// dns_expected_records again (Uptime::ResultProcessorJob). Each result is
// processed under the monitor's result lock, which reloads the monitor, stamps
// last_check_at and then, for a successful dns check, records the DNS record
// event in one block; the seed reads the pin from that reload and is gated on
// the monitor having no event at all. So once last_check_at is visible, the
// result that set it has already read the pin (here the pinned record, so it
// does not seed), and every later result waits for its event and finds it.
// A failed check stamps last_check_at too but records no event and sets
// last_error, so the wait goes on until a successful one has been processed.
func testAccWaitForFirstCheck(t *testing.T, addr string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[addr]
		if !ok {
			return fmt.Errorf("%s is not in state", addr)
		}
		id := rs.Primary.ID
		start := time.Now()
		for {
			m, _, err := testAccClient().GetUptimeMonitor(context.Background(), id)
			if err != nil {
				return fmt.Errorf("reading %s (%s) while waiting for its first check: %w", addr, id, err)
			}
			if m.LastCheckAt != nil && m.LastError == nil {
				t.Logf("%s: first check processed after waiting %s (last_check_at %s)",
					addr, time.Since(start).Round(time.Millisecond), *m.LastCheckAt)
				return nil
			}
			if time.Since(start) > firstCheckTimeout {
				if m.LastCheckAt == nil {
					return fmt.Errorf("%s (%s): no check processed within %s (last_check_at still null), "+
						"so the server may still auto-seed dns_expected_records after the next step", addr, id, firstCheckTimeout)
				}
				return fmt.Errorf("%s (%s): no successful check processed within %s (last_check_at %s, last_error %q), "+
					"so the server may still auto-seed dns_expected_records after the next step", addr, id, firstCheckTimeout, *m.LastCheckAt, *m.LastError)
			}
			time.Sleep(time.Second)
		}
	}
}

func TestAccUptimeMonitor_rejectsMissingProtocolFields(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-monitor")

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(providerConfig+`
resource "fivenines_uptime_monitor" "test" {
  name     = %[1]q
  protocol = "https"
}
`, name),
				PlanOnly:    true,
				ExpectError: regexpMissingRequired,
			},
			{
				Config: fmt.Sprintf(providerConfig+`
resource "fivenines_uptime_monitor" "test" {
  name     = %[1]q
  protocol = "tcp"
  hostname = "example.com"
}
`, name),
				PlanOnly:    true,
				ExpectError: regexpMissingRequired,
			},
			{
				Config: fmt.Sprintf(providerConfig+`
resource "fivenines_uptime_monitor" "test" {
  name     = %[1]q
  protocol = "dns"
  hostname = "example.com"
}
`, name),
				PlanOnly:    true,
				ExpectError: regexpMissingRequired,
			},
		},
	})
}

// #57 and #64 against the real API: ip_families is written and read back as a
// set, and the instance links are linked, relinked, cleared with [] and
// imported, each followed by the empty plan the framework checks after every
// apply step.
func TestAccUptimeMonitor_ipFamiliesAndHostLinks(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-monitor")

	config := func(families, hosts string) string {
		return fmt.Sprintf(providerConfig+`
resource "fivenines_instance" "a" {
  display_name = "%[1]s-a"
}

resource "fivenines_instance" "b" {
  display_name = "%[1]s-b"
}

resource "fivenines_uptime_monitor" "test" {
  name        = %[1]q
  protocol    = "https"
  url         = "https://example.com/health"
  ip_families = %[2]s
  host_ids    = %[3]s
}
`, name, families, hosts)
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckUptimeMonitorDestroyed(),
		Steps: []resource.TestStep{
			{
				Config: config(`["ipv4"]`, `[fivenines_instance.a.id]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "ip_families.#", "1"),
					resource.TestCheckTypeSetElemAttr("fivenines_uptime_monitor.test", "ip_families.*", "ipv4"),
					resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "ip_version", "ipv4"),
					resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "host_ids.#", "1"),
					resource.TestCheckTypeSetElemAttrPair("fivenines_uptime_monitor.test", "host_ids.*", "fivenines_instance.a", "id"),
				),
			},
			{
				Config: config(`["ipv6", "ipv4"]`, `[fivenines_instance.b.id, fivenines_instance.a.id]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "ip_families.#", "2"),
					resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "host_ids.#", "2"),
				),
			},
			{
				Config: config(`["ipv4", "ipv6"]`, `[fivenines_instance.b.id]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "host_ids.#", "1"),
					resource.TestCheckTypeSetElemAttrPair("fivenines_uptime_monitor.test", "host_ids.*", "fivenines_instance.b", "id"),
				),
			},
			{
				ResourceName:      "fivenines_uptime_monitor.test",
				ImportState:       true,
				ImportStateVerify: true,
				ImportStateVerifyIgnore: []string{
					"status",
					"last_check_at",
					"next_check_at",
					"last_error",
					"ssl_expires_at",
					"ssl_issued_at",
					"ssl_certificate",
					"families",
					"updated_at",
				},
			},
			{
				Config: config(`["ipv4", "ipv6"]`, `[]`),
				Check:  resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "host_ids.#", "0"),
			},
		},
	})
}

// #80, item 1 against the real API: a monitor created on two regions without
// confirmation_count holds the server's 2. Narrowing the regions to one while
// the configuration still leaves the count out is refused at plan time, so
// nothing reaches the API; setting the count as the message says applies.
// The regions come from the data source, so they are known at plan time.
func TestAccUptimeMonitor_confirmationCountWithinRegions(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-monitor")

	config := func(regions, extra string) string {
		return fmt.Sprintf(providerConfig+`
data "fivenines_probe_regions" "all" {}

# The active regions in id order (zero-padded, as sort() compares strings),
# so slice() picks the same ones on every run.
locals {
  padded  = sort([for r in data.fivenines_probe_regions.all.regions : format("%%010d", r.id) if r.status == "active"])
  regions = [for id in local.padded : tonumber(id)]
}

resource "fivenines_uptime_monitor" "test" {
  name             = %[1]q
  protocol         = "https"
  url              = "https://example.com/health"
  probe_region_ids = %[2]s
%[3]s
}
`, name, regions, extra)
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckUptimeMonitorDestroyed(),
		Steps: []resource.TestStep{
			{
				Config: config(`slice(local.regions, 0, 2)`, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "probe_region_ids.#", "2"),
					resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "confirmation_count", "2"),
				),
			},
			{
				Config:   config(`slice(local.regions, 0, 1)`, ""),
				PlanOnly: true,
				ExpectError: regexp.MustCompile(`(?s)confirmation_count is above the number of probe regions.*` +
					`keeps its\s+stored 2`),
			},
			{
				Config: config(`slice(local.regions, 0, 1)`, `  confirmation_count = 1`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "probe_region_ids.#", "1"),
					resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "confirmation_count", "1"),
				),
			},
		},
	})
}

// #80, items 2 and 3 against the real API, as far as the suite can take
// them: a pinned ip_version goes with a move into dns and the API takes it
// (the dashboard switch that made the resend necessary is out of the suite's
// reach: the plan test covers that), and a move out of dns with an unchanged
// ip_families plans with a warning, sends no list and converges.
//
// The dns configuration pins dns_expected_records (#104): left out, the
// server auto-seeds it from the monitor's first check, about a second after
// the create or the move into dns, and a refresh that lands after the seed
// plans to remove the seeded records, failing the empty plan after the step.
// The move out of dns clears the pin (the provider sends [] for an https
// monitor), and the server still processes a dns result checked before the
// move, seeding the records onto the https monitor if that result is its
// first, so that subtest waits for the first check before moving.
func TestAccUptimeMonitor_dnsMovesWithPinnedIPVersions(t *testing.T) {
	https := func(name, ip string) string {
		return fmt.Sprintf(providerConfig+`
resource "fivenines_uptime_monitor" "test" {
  name     = %[1]q
  protocol = "https"
  url      = "https://example.com/health"
%[2]s
}
`, name, ip)
	}
	dns := func(name, ip string) string {
		return fmt.Sprintf(providerConfig+`
resource "fivenines_uptime_monitor" "test" {
  name                 = %[1]q
  protocol             = "dns"
  hostname             = "example.com"
  dns_record_type      = "A"
  dns_expected_records = ["93.184.216.34"]
%[2]s
}
`, name, ip)
	}

	t.Run("into dns with ip_version", func(t *testing.T) {
		name := acctest.RandomWithPrefix("tf-acc-monitor")
		resource.Test(t, resource.TestCase{
			PreCheck:                 func() { testAccPreCheck(t) },
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			CheckDestroy:             testAccCheckUptimeMonitorDestroyed(),
			Steps: []resource.TestStep{
				{Config: https(name, `  ip_version = "ipv4"`)},
				{
					Config: dns(name, `  ip_version = "ipv4"`),
					Check: resource.ComposeAggregateTestCheckFunc(
						resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "protocol", "dns"),
						resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "ip_version", "ipv4"),
						resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "ip_families.#", "1"),
					),
				},
			},
		})
	})

	t.Run("out of dns with ip_families", func(t *testing.T) {
		name := acctest.RandomWithPrefix("tf-acc-monitor")
		resource.Test(t, resource.TestCase{
			PreCheck:                 func() { testAccPreCheck(t) },
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			CheckDestroy:             testAccCheckUptimeMonitorDestroyed(),
			Steps: []resource.TestStep{
				{
					Config: dns(name, `  ip_families = ["ipv4"]`),
					Check:  testAccWaitForFirstCheck(t, "fivenines_uptime_monitor.test"),
				},
				{
					Config: https(name, `  ip_families = ["ipv4"]`),
					Check: resource.ComposeAggregateTestCheckFunc(
						resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "protocol", "https"),
						resource.TestCheckResourceAttr("fivenines_uptime_monitor.test", "ip_families.#", "1"),
						resource.TestCheckTypeSetElemAttr("fivenines_uptime_monitor.test", "ip_families.*", "ipv4"),
					),
				},
			},
		})
	})
}

// #87 against the live API: probe_region_ids written in descending id order
// (the API reads them through a join with no ORDER BY, which comes back in id
// order) apply and plan nothing; an order-only edit to ascending applies and
// plans nothing too.
func TestAccUptimeMonitor_probeRegionIDsOutOfOrder(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-monitor")

	config := func(regions string) string {
		return fmt.Sprintf(providerConfig+`
data "fivenines_probe_regions" "all" {}

locals {
  padded  = sort([for r in data.fivenines_probe_regions.all.regions : format("%%010d", r.id) if r.status == "active"])
  regions = [for id in local.padded : tonumber(id)]
}

resource "fivenines_uptime_monitor" "test" {
  name             = %[1]q
  protocol         = "https"
  url              = "https://example.com/health"
  probe_region_ids = %[2]s
}
`, name, regions)
	}
	descending := config(`reverse(slice(local.regions, 0, 2))`)
	ascending := config(`slice(local.regions, 0, 2)`)

	const addr = "fivenines_uptime_monitor.test"
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckUptimeMonitorDestroyed(),
		Steps: []resource.TestStep{
			{
				Config: descending,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "probe_region_ids.#", "2"),
					func(s *terraform.State) error {
						return checkRegionOrder(s, addr, true)
					},
				),
			},
			{Config: descending, PlanOnly: true},
			{
				Config: ascending,
				Check: func(s *terraform.State) error {
					return checkRegionOrder(s, addr, false)
				},
			},
			{Config: ascending, PlanOnly: true},
		},
	})
}

// checkRegionOrder checks the two regions in state are in descending (or
// ascending) id order.
func checkRegionOrder(s *terraform.State, addr string, descending bool) error {
	attrs := s.RootModule().Resources[addr].Primary.Attributes
	first, err := strconv.ParseInt(attrs["probe_region_ids.0"], 10, 64)
	if err != nil {
		return err
	}
	second, err := strconv.ParseInt(attrs["probe_region_ids.1"], 10, 64)
	if err != nil {
		return err
	}
	if (first > second) != descending {
		return fmt.Errorf("expected probe_region_ids in the written order (descending=%v), got %d, %d", descending, first, second)
	}
	return nil
}

// #92 against the live provider: probe_region_ids = [] and a repeated region
// are refused at plan time. Plan-only, so nothing is created; the plan tests
// cover the create and the update against the fake.
func TestAccUptimeMonitor_refusesEmptyAndRepeatedRegions(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-monitor")
	config := func(regions string) string {
		return fmt.Sprintf(providerConfig+`
resource "fivenines_uptime_monitor" "test" {
  name               = %[1]q
  protocol           = "https"
  url                = "https://example.com/health"
  probe_region_ids   = %[2]s
  confirmation_count = 1
}
`, name, regions)
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      config(`[]`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`(?s)Empty List.*On\s+a\s+new\s+monitor,\s+leave\s+probe_region_ids\s+out\s+to\s+check\s+from\s+every\s+active\s+region.*On\s+an\s+existing\s+monitor,\s+name\s+its\s+regions`),
			},
			{
				Config:      config(`[1, 1]`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`(?s)Duplicate List Value.*probe_region_ids names 1 more than\s+once`),
			},
		},
	})
}

// #97 against the live provider: a null probe region id is refused at plan
// time, with the attribute named. Plan-only, so nothing is created; the plan
// tests cover an element known only at apply against the fake.
func TestAccUptimeMonitor_refusesNullRegion(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-monitor")

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(providerConfig+`
resource "fivenines_uptime_monitor" "test" {
  name               = %[1]q
  protocol           = "https"
  url                = "https://example.com/health"
  probe_region_ids   = [1, null]
  confirmation_count = 1
}
`, name),
			PlanOnly:    true,
			ExpectError: nullRefused("probe_region_ids[1]", "probe_region_ids", probeRegionEntry),
		}},
	})
}
