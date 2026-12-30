package provider_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

// Uptime monitor plan tests for #57 (IP versions), #60 (thresholds) and #64
// (instance links, certificate): real Terraform against a fake API. What they
// guard is plan-time: a static default that sends a value on every apply, a
// computed value planned from state that the apply then moves ("Provider
// produced inconsistent result after apply"), and a server-side change that
// plans a diff when it should only refresh.

const monitorAddr = "fivenines_uptime_monitor.test"

// uptimeFake is one uptime monitor, answering the way the API's controller
// does for the fields under test: an absent key keeps the stored value, an
// omitted (or, for the regions, empty) list or threshold on create takes the
// server's default (every region, 3 to recover), and the IP versions follow the recipe in docs/public-api.md.
type uptimeFake struct {
	t *testing.T

	mu sync.Mutex
	// mon is nil until the POST.
	mon map[string]interface{}
	// familyMode answers like a monitor that checks each IP version
	// separately: `families` is filled in, and a move of the target to an
	// IPv4 literal turns IPv6 off.
	familyMode bool
	// column is the ip_version column: the word an API write of either IP
	// attribute last stored. The dashboard's switches never write it
	// (switchIPv6Off), and a dns monitor reads its versions from it.
	column string
	// versionRows is set once the monitor has checked each version
	// separately: the API keeps its version rows through a move into dns,
	// and only such a monitor has a move out of dns refused with IP
	// versions ("in two requests"). A monitor created as dns never gets any.
	versionRows bool
	writes      []map[string]interface{} // every POST and PATCH body, in order

	// dnsSeed is the answer a dns monitor's first successful check reads,
	// dnsChecked the server's `dns_record_events.any?`: see firstDNSCheck.
	// recordsWritten is `dns_expected_records_pinned_at`: a client wrote the
	// records, [] on a dns monitor included, so the server neither fills them
	// in nor forgets them.
	dnsSeed        []interface{}
	dnsChecked     bool
	recordsWritten bool
	// seedOnWrite runs firstDNSCheck after the next POST or PATCH is stored
	// and before it answers: the check landing inside the apply, ahead of
	// its read-back.
	seedOnWrite bool
}

func newUptimeFake(t *testing.T) *uptimeFake {
	return &uptimeFake{t: t}
}

func (f *uptimeFake) set(key string, value interface{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mon[key] = value
}

// switchIPv6Off is what the dashboard does on a monitor that checks each
// version separately: IPv6 off, and ip_version reading the word derived from
// what is left.
func (f *uptimeFake) switchIPv6Off() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.familyMode = true
	f.mon["ip_families"] = []interface{}{"ipv4"}
	f.mon["ip_version"] = "ipv4"
}

// firstDNSCheck is Uptime::ResultProcessorJob#detect_dns_record_change for a
// successful dns check: the first one of a name seeds dns_expected_records when
// no client ever sent any, and records an event, so no later check seeds again.
func (f *uptimeFake) firstDNSCheck() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.firstDNSCheckLocked()
}

func (f *uptimeFake) firstDNSCheckLocked() {
	if f.mon == nil || f.mon["protocol"] != "dns" || f.dnsChecked {
		return
	}
	if records, _ := f.mon["dns_expected_records"].([]interface{}); len(records) == 0 && !f.recordsWritten {
		f.mon["dns_expected_records"] = slices.Clone(f.dnsSeed)
	}
	f.dnsChecked = true
}

// target is what a dns check asks: a write that changes it makes the server
// forget what was seen of the former one (#114).
func (f *uptimeFake) target() [3]interface{} {
	return [3]interface{}{f.mon["protocol"], f.mon["hostname"], f.mon["dns_record_type"]}
}

func (f *uptimeFake) lastWrite() map[string]interface{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.writes) == 0 {
		return nil
	}
	return f.writes[len(f.writes)-1]
}

func (f *uptimeFake) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	switch {
	case r.Method == http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
		return
	case r.Method == http.MethodPost || r.Method == http.MethodPatch:
		var body map[string]map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			f.t.Errorf("decoding the request body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		attrs := body["uptime_monitor"]
		f.writes = append(f.writes, attrs)
		if _, both := attrs["ip_version"]; both {
			if _, families := attrs["ip_families"]; families {
				f.t.Errorf("ip_version and ip_families were sent together: %v", attrs)
			}
		}

		if r.Method == http.MethodPost {
			f.dnsChecked, f.recordsWritten = false, false
			f.mon = map[string]interface{}{
				"id": "mon-uuid", "status": "unknown", "url": nil, "hostname": nil, "port": nil,
				"http_method": "GET", "ip_version": "auto",
				"ip_families": []interface{}{"ipv4", "ipv6"}, "interval_seconds": 300,
				"timeout_seconds": 15, "keyword": nil, "keyword_absent": false,
				"follow_redirects": true, "expected_status_codes": []interface{}{200},
				"probe_region_ids": []interface{}{1, 2, 3}, "host_ids": []interface{}{},
				"dns_record_type": nil, "dns_expected_records": []interface{}{},
				"custom_headers": map[string]interface{}{}, "custom_body": nil, "content_type": nil,
				// #2267: the thresholds the server fills in when they are omitted.
				"confirmation_count": 3, "recovery_count": 3,
				"ssl_expires_at": nil, "ssl_issued_at": nil, "ssl_certificate": nil,
				"last_error": nil, "next_check_at": nil, "last_check_at": nil,
				"created_at": "2026-12-01T00:00:00Z", "updated_at": "2026-12-01T00:00:00Z",
			}
		}
		if f.mon == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		wasDNS := r.Method == http.MethodPatch && f.mon["protocol"] == "dns"
		if r.Method == http.MethodPost {
			f.column = "auto"
		}
		if f.familyMode {
			f.versionRows = true
		}
		if refusal := f.refusal(r.Method, attrs, wasDNS); refusal != "" {
			w.WriteHeader(http.StatusUnprocessableEntity)
			json.NewEncoder(w).Encode(map[string]interface{}{"errors": []string{refusal}})
			return
		}
		target := movesToIPv4Literal(attrs)
		// The API's literal_target_keeps_its_version: on a monitor that checks
		// each version separately, a move to an IPv4 address may not ask for
		// IPv6, and the whole write is refused.
		if target && f.familyMode {
			if sent, ok := attrs["ip_families"].([]interface{}); ok && slices.Contains(sent, interface{}("ipv6")) {
				w.WriteHeader(http.StatusUnprocessableEntity)
				json.NewEncoder(w).Encode(map[string]interface{}{"errors": []string{
					"The target is an IP address of one version: keep that version on, the other cannot be checked.",
				}})
				return
			}
		}
		before := f.target()
		held, _ := f.mon["dns_expected_records"].([]interface{})
		for k, v := range attrs {
			if k == "ip_version" || k == "ip_families" {
				continue
			}
			f.mon[k] = v
		}
		dns := f.mon["protocol"] == "dns"
		records, named := attrs["dns_expected_records"].([]interface{})
		if none := dns && len(records) == 0; named && (none || !slices.Equal(records, held)) {
			f.recordsWritten = none || len(records) > 0
		}
		if after := f.target(); r.Method == http.MethodPatch && after != before && (dns || after[0] != before[0]) {
			f.dnsChecked = false
			f.recordsWritten = f.recordsWritten || len(records) > 0
			if !f.recordsWritten {
				f.mon["dns_expected_records"] = []interface{}{}
			}
		}
		if v, ok := attrs["probe_region_ids"].([]interface{}); ok {
			// The API reads the regions through a join with no ORDER BY: the
			// database's order, here the regions' ids, never the one written.
			regions := slices.Clone(v)
			slices.SortFunc(regions, func(a, b interface{}) int { return jsonInt(a) - jsonInt(b) })
			if r.Method == http.MethodPost && len(regions) == 0 {
				// assign_create_defaults: an empty list on create is no list,
				// every active region.
				regions = []interface{}{1, 2, 3}
			}
			f.mon["probe_region_ids"] = regions
		}
		if v, ok := attrs["ip_families"]; ok {
			families := ipv4First(v)
			f.mon["ip_families"] = families
			f.mon["ip_version"] = derivedIPVersion(families)
			f.column = derivedIPVersion(families)
		}
		if v, ok := attrs["ip_version"].(string); ok {
			f.mon["ip_version"] = v
			f.mon["ip_families"] = aliasFamilies(v)
			f.column = v
		}
		if target && f.familyMode {
			// IPv6 goes off as no_record. ip_version keeps "auto", which on such
			// a monitor names every version it can check: here IPv4 alone.
			f.mon["ip_families"] = []interface{}{"ipv4"}
		}
		if wasDNS && f.mon["protocol"] != "dns" && f.versionRows {
			// Back out of dns, the versions are the switches again.
			f.familyMode = true
		}
		if f.mon["protocol"] == "dns" {
			// A dns monitor checks no version separately (AAAA is a record
			// type there): both IP attributes read the column.
			f.familyMode = false
			f.mon["ip_version"] = f.column
			f.mon["ip_families"] = aliasFamilies(f.column)
		}
		if r.Method == http.MethodPost {
			// The API's assign_create_defaults: a confirmation_count above
			// the regions is lowered to their number on create.
			if regions := len(f.mon["probe_region_ids"].([]interface{})); regions > 0 && jsonInt(f.mon["confirmation_count"]) > regions {
				f.mon["confirmation_count"] = regions
			}
		}
		if f.seedOnWrite {
			f.seedOnWrite = false
			f.firstDNSCheckLocked()
		}
	case r.Method != http.MethodGet:
		f.t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if f.mon == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	resp := maps.Clone(f.mon)
	resp["families"] = []interface{}{}
	if f.familyMode {
		resp["families"] = familiesFor(resp["ip_families"])
	}
	w.Header().Set("ETag", `"monitor"`)
	if r.Method == http.MethodPost {
		w.WriteHeader(http.StatusCreated)
	}
	json.NewEncoder(w).Encode(map[string]interface{}{"uptime_monitor": resp})
}

// refusal is the 422 the API answers a write with, "" when it takes it.
// Called with the lock held, before anything is written.
//   - Leaving dns with either IP attribute, on a monitor with version rows:
//     UptimeMonitor#read_api_ip_versions (`families.any? && !dns? &&
//     attribute_in_database(:protocol) == "dns"`).
//   - An update leaving confirmation_count above the regions:
//     confirmation_count_within_region_count (a create clamps instead).
func (f *uptimeFake) refusal(method string, attrs map[string]interface{}, wasDNS bool) string {
	protocol, _ := attrs["protocol"].(string)
	_, version := attrs["ip_version"]
	_, families := attrs["ip_families"]
	if wasDNS && f.versionRows && protocol != "" && protocol != "dns" && (version || families) {
		return "Change the protocol and the IP versions in two requests: once it leaves dns, " +
			"this monitor's IP versions are its switches."
	}
	if method != http.MethodPatch {
		return ""
	}
	count := jsonInt(f.mon["confirmation_count"])
	if v, ok := attrs["confirmation_count"]; ok {
		count = jsonInt(v)
	}
	regions := f.mon["probe_region_ids"].([]interface{})
	if v, ok := attrs["probe_region_ids"].([]interface{}); ok {
		regions = v
	}
	if len(regions) > 0 && count > len(regions) {
		return fmt.Sprintf("Confirmation count cannot exceed the number of selected regions (%d)", len(regions))
	}
	return ""
}

// jsonInt reads a number as the fake stores it: an int it set itself, or a
// float64 decoded from a request body.
func jsonInt(v interface{}) int {
	switch n := v.(type) {
	case int:
		return n
	case float64:
		return int(n)
	}
	return 0
}

// aliasFamilies is what ip_version names on a monitor that runs one check.
func aliasFamilies(version string) []interface{} {
	if version == "auto" {
		return []interface{}{"ipv4", "ipv6"}
	}
	return []interface{}{version}
}

func movesToIPv4Literal(attrs map[string]interface{}) bool {
	for _, key := range []string{"url", "hostname"} {
		if v, ok := attrs[key].(string); ok && strings.Contains(v, "192.0.2.") {
			return true
		}
	}
	return false
}

func ipv4First(v interface{}) []interface{} {
	var out []interface{}
	for _, family := range []string{"ipv4", "ipv6"} {
		for _, sent := range v.([]interface{}) {
			if sent == family {
				out = append(out, family)
			}
		}
	}
	return out
}

func derivedIPVersion(families []interface{}) string {
	if len(families) == 2 {
		return "auto"
	}
	return families[0].(string)
}

func familiesFor(ipFamilies interface{}) []interface{} {
	on := ipFamilies.([]interface{})
	var out []interface{}
	for _, family := range []string{"ipv4", "ipv6"} {
		enabled := slices.Contains(on, interface{}(family))
		entry := map[string]interface{}{
			"family": family, "enabled": enabled, "status": nil, "disabled_reason": "customer",
			"address": nil, "last_result_at": nil, "last_error": nil, "certificate": nil,
		}
		if enabled {
			entry["status"] = "up"
			entry["disabled_reason"] = nil
		}
		out = append(out, entry)
	}
	return out
}

// expectWrite checks what the last POST or PATCH said about key: want is the
// JSON value sent (compared through fmt), or nil for "the key was omitted".
func expectWrite(f *uptimeFake, key string, want interface{}) error {
	body := f.lastWrite()
	got, present := body[key]
	switch {
	case want == nil && present:
		return fmt.Errorf("expected %s to be omitted from the last write, it sent %#v", key, got)
	case want != nil && !present:
		return fmt.Errorf("expected the last write to send %s = %v, it omitted it", key, want)
	case want != nil && fmt.Sprint(got) != fmt.Sprint(want):
		return fmt.Errorf("expected the last write to send %s = %v, it sent %v", key, want, got)
	}
	return nil
}

// sentSet is expectWrite for a list whose order does not matter.
func sentSet(f *uptimeFake, key string, want ...string) error {
	got, present := f.lastWrite()[key]
	if !present {
		return fmt.Errorf("expected the last write to send %s, it omitted it", key)
	}
	list, ok := got.([]interface{})
	if !ok {
		return fmt.Errorf("expected %s to be a list, got %#v", key, got)
	}
	var values []string
	for _, v := range list {
		values = append(values, v.(string))
	}
	slices.Sort(values)
	slices.Sort(want)
	if !slices.Equal(values, want) {
		return fmt.Errorf("expected the last write to send %s = %v, it sent %v", key, want, values)
	}
	return nil
}

func monitorConfig(extra string) string {
	return providerConfig + `
resource "fivenines_uptime_monitor" "test" {
  name     = "API Health"
  protocol = "https"
  url      = "https://example.com/health"
` + extra + `
}`
}

func checkWrite(f *uptimeFake, key string, want interface{}) resource.TestCheckFunc {
	return func(_ *terraform.State) error { return expectWrite(f, key, want) }
}

// #57 and #60 for a configuration that sets none of the attributes: the
// provider used to send ip_version = "auto" and both thresholds at 1 on every
// create, and "auto" on every update too. Now nothing is sent, the server's
// values land in state, and a dashboard switch, a certificate read and a link
// made elsewhere all refresh without a diff. An unrelated update then sends
// none of them, so IPv6 stays off.
func TestUptimeMonitorPlan_OmittedSettingsAreTheServers(t *testing.T) {
	fake := newUptimeFake(t)
	planTest(t, fake.handler)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: monitorConfig(""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectUnknownValue(monitorAddr, tfjsonpath.New("ip_version")),
						plancheck.ExpectUnknownValue(monitorAddr, tfjsonpath.New("ip_families")),
						plancheck.ExpectUnknownValue(monitorAddr, tfjsonpath.New("confirmation_count")),
						plancheck.ExpectUnknownValue(monitorAddr, tfjsonpath.New("recovery_count")),
						plancheck.ExpectUnknownValue(monitorAddr, tfjsonpath.New("host_ids")),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkWrite(fake, "ip_version", nil),
					checkWrite(fake, "ip_families", nil),
					checkWrite(fake, "confirmation_count", nil),
					checkWrite(fake, "recovery_count", nil),
					checkWrite(fake, "host_ids", nil),
					resource.TestCheckResourceAttr(monitorAddr, "ip_version", "auto"),
					resource.TestCheckResourceAttr(monitorAddr, "ip_families.#", "2"),
					resource.TestCheckTypeSetElemAttr(monitorAddr, "ip_families.*", "ipv6"),
					resource.TestCheckResourceAttr(monitorAddr, "families.#", "0"),
					resource.TestCheckResourceAttr(monitorAddr, "confirmation_count", "3"),
					resource.TestCheckResourceAttr(monitorAddr, "recovery_count", "3"),
					resource.TestCheckResourceAttr(monitorAddr, "host_ids.#", "0"),
					resource.TestCheckNoResourceAttr(monitorAddr, "ssl_certificate.fingerprint"),
					resource.TestCheckNoResourceAttr(monitorAddr, "ssl_issued_at"),
				),
			},
			{Config: monitorConfig(""), PlanOnly: true},
			{
				// The server moves the monitor to per-version checks, a user
				// switches IPv6 off in the dashboard, a check reads the
				// certificate, and someone links an instance.
				PreConfig: func() {
					fake.switchIPv6Off()
					fake.set("host_ids", []interface{}{"3cac0e44-0000-4000-8000-000000000001"})
					fake.set("ssl_expires_at", "2027-03-01T00:00:00Z")
					fake.set("ssl_issued_at", "2026-12-01T00:00:00Z")
					fake.set("ssl_certificate", map[string]interface{}{
						"fingerprint": "ab12", "common_name": "example.com",
						"dns_names": []interface{}{"example.com"}, "ip_addresses": []interface{}{},
						"names_truncated": false, "serial": "4A3F", "issuer": "/CN=R11",
						"issued_at": "2026-12-01T00:00:00Z", "expires_at": "2027-03-01T00:00:00Z",
						"signature_algorithm": "ecdsa-with-SHA384",
						"public_key":          map[string]interface{}{"type": "EC", "bits": 256, "curve": "P-256"},
						"tls_version":         "TLSv1.3", "cipher": "TLS_AES_256_GCM_SHA384",
						"chain": []interface{}{map[string]interface{}{
							"subject": "/CN=example.com", "issuer": "/CN=R11", "fingerprint": "ab12",
							"issued_at": "2026-12-01T00:00:00Z", "expires_at": "2027-03-01T00:00:00Z", "is_ca": false,
						}},
					})
				},
				Config:   monitorConfig(""),
				PlanOnly: true,
			},
			{
				// The certificate rotates: still only a refresh.
				PreConfig: func() { fake.set("ssl_issued_at", "2027-02-01T00:00:00Z") },
				Config:    monitorConfig(""),
				PlanOnly:  true,
			},
			{
				Config: strings.Replace(monitorConfig(""), `"API Health"`, `"API Health v2"`, 1),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectKnownValue(monitorAddr, tfjsonpath.New("ip_version"), knownvalue.StringExact("ipv4")),
						plancheck.ExpectKnownValue(monitorAddr, tfjsonpath.New("ip_families"),
							knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact("ipv4")})),
						plancheck.ExpectKnownValue(monitorAddr, tfjsonpath.New("host_ids"),
							knownvalue.SetSizeExact(1)),
						plancheck.ExpectKnownValue(monitorAddr, tfjsonpath.New("recovery_count"), knownvalue.Int64Exact(3)),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkWrite(fake, "ip_version", nil),
					checkWrite(fake, "ip_families", nil),
					checkWrite(fake, "host_ids", nil),
					resource.TestCheckResourceAttr(monitorAddr, "ip_families.#", "1"),
					resource.TestCheckResourceAttr(monitorAddr, "families.#", "2"),
					resource.TestCheckResourceAttr(monitorAddr, "families.1.family", "ipv6"),
					resource.TestCheckResourceAttr(monitorAddr, "families.1.enabled", "false"),
					resource.TestCheckResourceAttr(monitorAddr, "families.1.disabled_reason", "customer"),
					resource.TestCheckNoResourceAttr(monitorAddr, "families.1.status"),
					resource.TestCheckResourceAttr(monitorAddr, "host_ids.#", "1"),
					resource.TestCheckResourceAttr(monitorAddr, "ssl_issued_at", "2027-02-01T00:00:00Z"),
					resource.TestCheckResourceAttr(monitorAddr, "ssl_certificate.public_key.bits", "256"),
					resource.TestCheckResourceAttr(monitorAddr, "ssl_certificate.chain.0.subject", "/CN=example.com"),
					resource.TestCheckResourceAttr(monitorAddr, "ssl_certificate.ip_addresses.#", "0"),
				),
			},
			{Config: strings.Replace(monitorConfig(""), `"API Health"`, `"API Health v2"`, 1), PlanOnly: true},
		},
	})
}

// ip_families is a set sent alone: the write order is ignored, a change sends
// the list and never ip_version, and ip_version, which the API reads back
// derived from the list, is left unknown in the plan rather than planned from
// state (which would be an inconsistent result).
func TestUptimeMonitorPlan_IPFamiliesSendsOnlyTheList(t *testing.T) {
	fake := newUptimeFake(t)
	planTest(t, fake.handler)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: monitorConfig(`  ip_families = ["ipv6", "ipv4"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					func(_ *terraform.State) error { return sentSet(fake, "ip_families", "ipv4", "ipv6") },
					checkWrite(fake, "ip_version", nil),
					resource.TestCheckResourceAttr(monitorAddr, "ip_version", "auto"),
				),
			},
			// The API reads IPv4 first: no diff from the order written.
			{Config: monitorConfig(`  ip_families = ["ipv6", "ipv4"]`), PlanOnly: true},
			{
				Config: monitorConfig(`  ip_families = ["ipv4"]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectUnknownValue(monitorAddr, tfjsonpath.New("ip_version")),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					func(_ *terraform.State) error { return sentSet(fake, "ip_families", "ipv4") },
					checkWrite(fake, "ip_version", nil),
					resource.TestCheckResourceAttr(monitorAddr, "ip_version", "ipv4"),
				),
			},
			{Config: monitorConfig(`  ip_families = ["ipv4"]`), PlanOnly: true},
			{
				// An unrelated change does not resend an unchanged list.
				Config: monitorConfig(`  ip_families = ["ipv4"]
  interval_seconds = 600`),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkWrite(fake, "ip_families", nil),
					checkWrite(fake, "ip_version", nil),
				),
			},
		},
	})
}

// Migrating a configuration off the deprecated ip_version: the line is
// replaced by ip_families in one apply, which sends only the list, and the
// alias reads back what the API derives.
func TestUptimeMonitorPlan_MigratingFromIPVersion(t *testing.T) {
	fake := newUptimeFake(t)
	planTest(t, fake.handler)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: monitorConfig(`  ip_version = "ipv4"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectUnknownValue(monitorAddr, tfjsonpath.New("ip_families")),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkWrite(fake, "ip_version", "ipv4"),
					checkWrite(fake, "ip_families", nil),
					resource.TestCheckResourceAttr(monitorAddr, "ip_families.#", "1"),
					resource.TestCheckTypeSetElemAttr(monitorAddr, "ip_families.*", "ipv4"),
				),
			},
			{Config: monitorConfig(`  ip_version = "ipv4"`), PlanOnly: true},
			{
				// Changing the alias leaves ip_families unknown: "auto" may not
				// turn on both versions.
				Config: monitorConfig(`  ip_version = "auto"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectUnknownValue(monitorAddr, tfjsonpath.New("ip_families")),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkWrite(fake, "ip_version", "auto"),
					resource.TestCheckResourceAttr(monitorAddr, "ip_families.#", "2"),
				),
			},
			{
				Config: monitorConfig(`  ip_families = ["ipv4"]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectUnknownValue(monitorAddr, tfjsonpath.New("ip_version")),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					func(_ *terraform.State) error { return sentSet(fake, "ip_families", "ipv4") },
					checkWrite(fake, "ip_version", nil),
					resource.TestCheckResourceAttr(monitorAddr, "ip_version", "ipv4"),
				),
			},
			{Config: monitorConfig(`  ip_families = ["ipv4"]`), PlanOnly: true},
		},
	})
}

// Moving the target of a monitor that checks each version separately to an
// IPv4 literal turns IPv6 off server-side. With ip_families left out of the
// configuration, planning it from state would fail the apply as an
// inconsistent result; it is left unknown instead.
func TestUptimeMonitorPlan_TargetMoveLeavesIPVersionsUnknown(t *testing.T) {
	fake := newUptimeFake(t)
	fake.familyMode = true
	planTest(t, fake.handler)

	moved := strings.Replace(monitorConfig(""), "https://example.com/health", "https://192.0.2.10/health", 1)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: monitorConfig(""),
				Check:  resource.TestCheckResourceAttr(monitorAddr, "families.#", "2"),
			},
			{
				Config: moved,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectUnknownValue(monitorAddr, tfjsonpath.New("ip_families")),
						plancheck.ExpectUnknownValue(monitorAddr, tfjsonpath.New("ip_version")),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkWrite(fake, "ip_families", nil),
					checkWrite(fake, "ip_version", nil),
					resource.TestCheckResourceAttr(monitorAddr, "ip_families.#", "1"),
					resource.TestCheckResourceAttr(monitorAddr, "ip_version", "auto"),
					resource.TestCheckResourceAttr(monitorAddr, "families.1.enabled", "false"),
				),
			},
			{Config: moved, PlanOnly: true},
		},
	})
}

// The other two ways a target moves: a tcp monitor's hostname, and a url only
// known at apply (another resource's output). Either leaves both IP attributes
// unknown, since either may turn a version off.
func TestUptimeMonitorPlan_HostnameAndUnknownTargetMoves(t *testing.T) {
	ipVersionsUnknown := resource.ConfigPlanChecks{
		PreApply: []plancheck.PlanCheck{
			plancheck.ExpectUnknownValue(monitorAddr, tfjsonpath.New("ip_families")),
			plancheck.ExpectUnknownValue(monitorAddr, tfjsonpath.New("ip_version")),
		},
	}

	t.Run("hostname", func(t *testing.T) {
		fake := newUptimeFake(t)
		fake.familyMode = true
		planTest(t, fake.handler)

		tcp := func(hostname string) string {
			return providerConfig + `
resource "fivenines_uptime_monitor" "test" {
  name     = "TCP"
  protocol = "tcp"
  hostname = "` + hostname + `"
  port     = 443
}`
		}
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{Config: tcp("example.com")},
				{
					Config:           tcp("192.0.2.10"),
					ConfigPlanChecks: ipVersionsUnknown,
					Check: resource.ComposeAggregateTestCheckFunc(
						checkWrite(fake, "ip_families", nil),
						resource.TestCheckResourceAttr(monitorAddr, "ip_families.#", "1"),
					),
				},
				{Config: tcp("192.0.2.10"), PlanOnly: true},
			},
		})
	})

	t.Run("url unknown until apply", func(t *testing.T) {
		fake := newUptimeFake(t)
		fake.familyMode = true
		planTest(t, fake.handler)

		fromData := func(url string) string {
			return providerConfig + `
resource "terraform_data" "target" {
  input = "` + url + `"
}

resource "fivenines_uptime_monitor" "test" {
  name     = "API Health"
  protocol = "https"
  url      = terraform_data.target.output
}`
		}
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{Config: fromData("https://example.com/health")},
				{
					Config:           fromData("https://192.0.2.10/health"),
					ConfigPlanChecks: ipVersionsUnknown,
					Check:            resource.TestCheckResourceAttr(monitorAddr, "ip_families.#", "1"),
				},
				{Config: fromData("https://192.0.2.10/health"), PlanOnly: true},
			},
		})
	})
}

// The same move with the configuration pinning both versions. The list equals
// the stored one, but it still goes with the move: left home, the server would
// turn IPv6 off anyway and the apply would fail as an inconsistent result after
// the target had moved. Sent, the API refuses the move with its reason and
// nothing changes. Pinned to IPv4 alone, the move goes through.
func TestUptimeMonitorPlan_TargetMoveSendsPinnedIPFamilies(t *testing.T) {
	fake := newUptimeFake(t)
	fake.familyMode = true
	planTest(t, fake.handler)

	both := monitorConfig(`  ip_families = ["ipv4", "ipv6"]`)
	ipv4 := monitorConfig(`  ip_families = ["ipv4"]`)
	toLiteral := func(config string) string {
		return strings.Replace(config, "https://example.com/health", "https://192.0.2.10/health", 1)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: both},
			{
				Config:      toLiteral(both),
				ExpectError: regexp.MustCompile(`keep that version\s+on`),
			},
			{
				Config: both,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(monitorAddr, "url", "https://example.com/health"),
					resource.TestCheckResourceAttr(monitorAddr, "ip_families.#", "2"),
				),
			},
			{
				Config: toLiteral(ipv4),
				Check: resource.ComposeAggregateTestCheckFunc(
					func(_ *terraform.State) error { return sentSet(fake, "ip_families", "ipv4") },
					resource.TestCheckResourceAttr(monitorAddr, "ip_families.#", "1"),
				),
			},
			{Config: toLiteral(ipv4), PlanOnly: true},
		},
	})
}

// The two IP attributes are one setting, and the API refuses a pair that
// disagrees: setting both is a plan-time error, before anything is sent.
func TestUptimeMonitorPlan_IPVersionConflictsWithIPFamilies(t *testing.T) {
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("the API must not be called for a config that fails validation")
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: monitorConfig(`  ip_version  = "auto"
  ip_families = ["ipv4", "ipv6"]`),
			ExpectError: regexp.MustCompile(`(?s)Invalid Attribute Combination.*ip_families`),
		}},
	})
}

// #64: host_ids is a set of instance links. Linking, relinking and `[]` each
// send the whole set (the last as the explicit [] the API needs, since it
// drops a null), import reads the links back, and once the configuration
// stops managing the attribute a link made in the dashboard is only a refresh.
func TestUptimeMonitorPlan_HostIDsLinkRelinkClear(t *testing.T) {
	fake := newUptimeFake(t)
	planTest(t, fake.handler)

	const (
		a = "3cac0e44-0000-4000-8000-00000000000a"
		b = "3cac0e44-0000-4000-8000-00000000000b"
		c = "3cac0e44-0000-4000-8000-00000000000c"
	)
	hosts := func(ids string) string { return monitorConfig("  host_ids = " + ids) }
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: hosts(fmt.Sprintf("[%q, %q]", a, b)),
				Check: resource.ComposeAggregateTestCheckFunc(
					func(_ *terraform.State) error { return sentSet(fake, "host_ids", a, b) },
					resource.TestCheckResourceAttr(monitorAddr, "host_ids.#", "2"),
				),
			},
			{
				Config: hosts(fmt.Sprintf("[%q, %q]", c, b)),
				Check: resource.ComposeAggregateTestCheckFunc(
					func(_ *terraform.State) error { return sentSet(fake, "host_ids", b, c) },
					resource.TestCheckTypeSetElemAttr(monitorAddr, "host_ids.*", c),
				),
			},
			{Config: hosts(fmt.Sprintf("[%q, %q]", b, c)), PlanOnly: true},
			{
				Config: hosts("[]"),
				Check: resource.ComposeAggregateTestCheckFunc(
					func(_ *terraform.State) error { return sentSet(fake, "host_ids") },
					resource.TestCheckResourceAttr(monitorAddr, "host_ids.#", "0"),
				),
			},
			{Config: hosts("[]"), PlanOnly: true},
			{
				ResourceName:      monitorAddr,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				PreConfig: func() { fake.set("host_ids", []interface{}{a}) },
				Config:    monitorConfig(""),
				PlanOnly:  true,
			},
		},
	})
}

// A host id in uppercase would be downcased by the API and read back
// different from the plan; it is refused at plan time instead.
func TestUptimeMonitorPlan_HostIDsMustBeLowercaseUUIDs(t *testing.T) {
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("the API must not be called for a config that fails validation")
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config:      monitorConfig(`  host_ids = ["3CAC0E44-0000-4000-8000-00000000000A"]`),
			ExpectError: regexp.MustCompile(`(?s)must be a\s+lowercase UUID`),
		}},
	})
}

// #60, option A: dropping the static defaults changes nothing for a monitor
// already holding values. A configuration that stops setting them plans no
// change, and later updates keep the stored values rather than the server's
// create defaults.
func TestUptimeMonitorPlan_ThresholdsKeepStoredValues(t *testing.T) {
	fake := newUptimeFake(t)
	planTest(t, fake.handler)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				// What every monitor created by an earlier release holds.
				Config: monitorConfig(`  confirmation_count = 1
  recovery_count     = 1`),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkWrite(fake, "confirmation_count", 1),
					checkWrite(fake, "recovery_count", 1),
				),
			},
			{Config: monitorConfig(""), PlanOnly: true},
			{
				Config: monitorConfig(`  interval_seconds = 600`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectKnownValue(monitorAddr, tfjsonpath.New("confirmation_count"), knownvalue.Int64Exact(1)),
						plancheck.ExpectKnownValue(monitorAddr, tfjsonpath.New("recovery_count"), knownvalue.Int64Exact(1)),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(monitorAddr, "confirmation_count", "1"),
					resource.TestCheckResourceAttr(monitorAddr, "recovery_count", "1"),
				),
			},
		},
	})
}
