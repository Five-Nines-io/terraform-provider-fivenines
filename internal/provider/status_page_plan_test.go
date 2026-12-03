package provider_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

// Status page custom domain plan tests (#56): real Terraform against a fake
// API. The hazards are all plan-time: the static `false` default on
// custom_domain_enabled planned `true -> false` on every page the server had
// switched on, and a non-canonical custom_domain only fails once Terraform
// compares the apply to the plan.

// statusPageFake is one status page whose fields are whatever the last write
// said, the way StatusPage's strong params work: an absent key keeps the
// stored value. proof selects the server: true answers like fivenines_server
// #1251 for an organization under the proof rule (custom_domain_status and
// custom_domain_verification derived from the stored fields), false like the
// API before it, which has neither key.
type statusPageFake struct {
	t     *testing.T
	proof bool
	// noWhiteLabel answers like an organization without the white-label
	// feature: the controller refuses a request turning the domain on, and
	// sanitize_white_label_features drops the domain on every save.
	noWhiteLabel bool

	mu          sync.Mutex
	page        map[string]interface{}
	writes      []map[string]interface{} // every POST and PATCH body, in order
	beforePatch map[string]interface{}   // stored just before the next PATCH lands
}

func newStatusPageFake(t *testing.T, proof bool) *statusPageFake {
	return &statusPageFake{t: t, proof: proof, page: map[string]interface{}{
		"id": 1, "name": "", "slug": "ab1c", "description": nil,
		"public": false, "uptime": true,
		"custom_domain": nil, "custom_domain_enabled": false,
		"custom_footer": nil, "custom_footer_enabled": false,
		"incidents_history_enabled": false, "theme_variant": "system",
		"contact_url": nil, "subscriptions_enabled": true,
		"uptime_green_tolerance_seconds": 0, "uptime_window_days": 90,
		"search_indexing_enabled": true, "badge_visibility": "follow_page",
		"logo_url": nil, "sections": []interface{}{}, "items": []interface{}{},
		"created_at": "2026-01-01T00:00:00Z", "updated_at": "2026-01-01T00:00:00Z",
	}}
}

// set changes the stored page behind Terraform's back, as the dashboard or a
// server migration would.
func (f *statusPageFake) set(key string, value interface{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.page[key] = value
}

func (f *statusPageFake) lastWrite() map[string]interface{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.writes) == 0 {
		return nil
	}
	return f.writes[len(f.writes)-1]
}

func (f *statusPageFake) handler(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	f.mu.Lock()
	if r.Method == http.MethodPost || r.Method == http.MethodPatch {
		var body map[string]map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			f.mu.Unlock()
			f.t.Errorf("decoding the request body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		attrs := body["status_page"]
		f.writes = append(f.writes, attrs)
		if r.Method == http.MethodPatch && f.beforePatch != nil {
			maps.Copy(f.page, f.beforePatch)
			f.beforePatch = nil
		}

		if f.noWhiteLabel && attrs["custom_domain_enabled"] == true {
			f.mu.Unlock()
			w.WriteHeader(http.StatusUnprocessableEntity)
			json.NewEncoder(w).Encode(map[string]interface{}{"errors": []string{"Custom domains need a white-label plan"}})
			return
		}
		next := maps.Clone(f.page)
		maps.Copy(next, attrs)
		if f.noWhiteLabel {
			next["custom_domain"] = nil
			next["custom_domain_enabled"] = false
		}
		// validates :custom_domain, presence: true, if: :custom_domain_enabled?
		if domain, _ := next["custom_domain"].(string); next["custom_domain_enabled"] == true && domain == "" {
			f.mu.Unlock()
			w.WriteHeader(http.StatusUnprocessableEntity)
			json.NewEncoder(w).Encode(map[string]interface{}{"errors": []string{"Custom domain can't be blank"}})
			return
		}
		f.page = next
	}
	resp := maps.Clone(f.page)
	f.mu.Unlock()

	if f.proof {
		domain, _ := resp["custom_domain"].(string)
		status := "disabled"
		if resp["custom_domain_enabled"] == true && domain != "" {
			status = "pending"
		}
		if s, ok := resp["fake_status"]; ok {
			status = s.(string)
		}
		resp["custom_domain_status"] = status
		resp["custom_domain_verification"] = nil
		if domain != "" {
			resp["custom_domain_verification"] = map[string]interface{}{
				"cname_record":    map[string]interface{}{"name": domain, "value": "status-pages.fivenines.io"},
				"txt_record":      map[string]interface{}{"name": "_fivenines-challenge." + domain, "value": "fivenines-verify=0123abcd"},
				"verified_at":     nil,
				"grace_until":     nil,
				"last_checked_at": nil,
				"last_error":      nil,
			}
		}
	} else {
		// The API before #1251 has neither key.
		delete(resp, "custom_domain_status")
		delete(resp, "custom_domain_verification")
	}
	delete(resp, "fake_status")

	w.Header().Set("ETag", `"page"`)
	if r.Method == http.MethodPost {
		w.WriteHeader(http.StatusCreated)
	}
	json.NewEncoder(w).Encode(map[string]interface{}{"status_page": resp})
}

const statusPageAddr = "fivenines_status_page.test"

// expectSent checks what the last POST or PATCH said about key: want is the
// value sent, or nil for "the key was omitted".
func expectSent(f *statusPageFake, key string, want interface{}) error {
	body := f.lastWrite()
	got, present := body[key]
	switch {
	case want == nil && present:
		return fmt.Errorf("expected %s to be omitted from the last write, it sent %#v", key, got)
	case want != nil && !present:
		return fmt.Errorf("expected the last write to send %s = %#v, it omitted it", key, want)
	case want != nil && got != want:
		return fmt.Errorf("expected the last write to send %s = %#v, it sent %#v", key, want, got)
	}
	return nil
}

// Case (a) of #56: a page created with only custom_domain. The provider used
// to send its `false` default, so the page was never served nor verified under
// the proof rule. Now the toggle turns on with the domain, the DNS records
// land in state for an output, and nothing drifts afterwards, including when
// the hourly check flips the status to live.
func TestStatusPagePlan_DomainOnlyCreateEnablesTheDomain(t *testing.T) {
	fake := newStatusPageFake(t, true)
	planTest(t, fake.handler)

	cfg := providerConfig + `
resource "fivenines_status_page" "test" {
  name          = "ACME Status"
  custom_domain = "status.acme.com"
}`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectKnownValue(statusPageAddr, tfjsonpath.New("custom_domain_enabled"), knownvalue.Bool(true)),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(statusPageAddr, "custom_domain_enabled", "true"),
					resource.TestCheckResourceAttr(statusPageAddr, "custom_domain_status", "pending"),
					resource.TestCheckResourceAttr(statusPageAddr, "custom_domain_verification.txt_record.name", "_fivenines-challenge.status.acme.com"),
					resource.TestCheckResourceAttr(statusPageAddr, "custom_domain_verification.txt_record.value", "fivenines-verify=0123abcd"),
					resource.TestCheckResourceAttr(statusPageAddr, "custom_domain_verification.cname_record.value", "status-pages.fivenines.io"),
					resource.TestCheckNoResourceAttr(statusPageAddr, "custom_domain_verification.verified_at"),
					resource.TestCheckResourceAttr(statusPageAddr, "badge_visibility", "follow_page"),
					func(_ *terraform.State) error { return expectSent(fake, "custom_domain_enabled", true) },
				),
			},
			{Config: cfg, PlanOnly: true},
			{
				// The hourly verification job: read-only values move, the plan
				// stays empty.
				PreConfig: func() { fake.set("fake_status", "live") },
				Config:    cfg,
				PlanOnly:  true,
			},
		},
	})
}

// Case (b) of #56: the server's deploy migration turned the toggle on for a
// page that was served with it off, while state still says false. The static
// default used to plan `custom_domain_enabled: true -> false`, and the next
// apply, even one that only renamed the page, took the page off its domain.
// Now the refreshed value is kept, and an unrelated update does not send the
// toggle at all.
func TestStatusPagePlan_ServerEnabledToggleIsKept(t *testing.T) {
	fake := newStatusPageFake(t, true)
	planTest(t, fake.handler)

	page := func(name string) string {
		return providerConfig + fmt.Sprintf(`
resource "fivenines_status_page" "test" {
  name          = %q
  custom_domain = "status.acme.com"
}`, name)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				// How such a page came to be: the toggle written off.
				Config: providerConfig + `
resource "fivenines_status_page" "test" {
  name                  = "ACME Status"
  custom_domain         = "status.acme.com"
  custom_domain_enabled = false
}`,
				Check: resource.TestCheckResourceAttr(statusPageAddr, "custom_domain_enabled", "false"),
			},
			{
				// The configuration drops the line, then the migration runs.
				PreConfig: func() { fake.set("custom_domain_enabled", true) },
				Config:    page("ACME Status"),
				PlanOnly:  true,
			},
			{
				Config: page("ACME Corp Status"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectKnownValue(statusPageAddr, tfjsonpath.New("custom_domain_enabled"), knownvalue.Bool(true)),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(statusPageAddr, "name", "ACME Corp Status"),
					resource.TestCheckResourceAttr(statusPageAddr, "custom_domain_enabled", "true"),
					func(_ *terraform.State) error { return expectSent(fake, "custom_domain_enabled", nil) },
				),
			},
			{Config: page("ACME Corp Status"), PlanOnly: true},
		},
	})
}

// The same race after the plan was made (a saved plan, `-refresh=false`, or
// the migration landing between plan and apply): the plan holds false, the
// server holds true by the time the PATCH arrives. The toggle is not sent, so
// the apply cannot turn the domain off; the planned value lands in state, which
// is not an inconsistent result, and the next refresh reports the server's.
func TestStatusPagePlan_ToggleFlippedBeforeTheApplyIsNotTurnedOff(t *testing.T) {
	fake := newStatusPageFake(t, true)
	planTest(t, fake.handler)

	page := func(name string) string {
		return providerConfig + fmt.Sprintf(`
resource "fivenines_status_page" "test" {
  name          = %q
  custom_domain = "status.acme.com"
}`, name)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + `
resource "fivenines_status_page" "test" {
  name                  = "ACME Status"
  custom_domain         = "status.acme.com"
  custom_domain_enabled = false
}`,
			},
			{
				PreConfig: func() {
					fake.mu.Lock()
					fake.beforePatch = map[string]interface{}{"custom_domain_enabled": true}
					fake.mu.Unlock()
				},
				Config: page("ACME Corp Status"),
				Check: func(_ *terraform.State) error {
					if err := expectSent(fake, "custom_domain_enabled", nil); err != nil {
						return err
					}
					fake.mu.Lock()
					defer fake.mu.Unlock()
					if fake.page["custom_domain_enabled"] != true {
						return fmt.Errorf("the apply turned the domain off")
					}
					return nil
				},
			},
			// Refreshed: state follows the server, and nothing is planned.
			{Config: page("ACME Corp Status"), PlanOnly: true},
		},
	})
}

// An explicit `custom_domain_enabled = false` is still honoured: the user
// asked for it, and it is sent on every write.
func TestStatusPagePlan_ConfiguredToggleIsAlwaysSent(t *testing.T) {
	fake := newStatusPageFake(t, true)
	planTest(t, fake.handler)

	cfg := func(name string) string {
		return providerConfig + fmt.Sprintf(`
resource "fivenines_status_page" "test" {
  name                  = %q
  custom_domain         = "status.acme.com"
  custom_domain_enabled = false
}`, name)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg("ACME Status"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(statusPageAddr, "custom_domain_enabled", "false"),
					resource.TestCheckResourceAttr(statusPageAddr, "custom_domain_status", "disabled"),
				),
			},
			{
				Config: cfg("ACME Corp Status"),
				Check:  func(_ *terraform.State) error { return expectSent(fake, "custom_domain_enabled", false) },
			},
			{Config: cfg("ACME Corp Status"), PlanOnly: true},
		},
	})
}

// A domain configured on an existing page that has none turns the toggle on,
// like a create does; setting it to "" turns it off, which the model requires
// ("Custom domain can't be blank" otherwise, and the fake enforces it).
func TestStatusPagePlan_AddingAndClearingTheDomain(t *testing.T) {
	fake := newStatusPageFake(t, true)
	planTest(t, fake.handler)

	cfg := func(domain string) string {
		line := ""
		if domain != "-" {
			line = fmt.Sprintf("custom_domain = %q", domain)
		}
		return providerConfig + fmt.Sprintf(`
resource "fivenines_status_page" "test" {
  name = "ACME Status"
  %s
}`, line)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg("-"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(statusPageAddr, "custom_domain_enabled", "false"),
					resource.TestCheckResourceAttr(statusPageAddr, "custom_domain_status", "disabled"),
					resource.TestCheckNoResourceAttr(statusPageAddr, "custom_domain_verification.txt_record.value"),
				),
			},
			{Config: cfg("-"), PlanOnly: true},
			{
				Config: cfg("status.acme.com"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(statusPageAddr, "custom_domain_enabled", "true"),
					resource.TestCheckResourceAttr(statusPageAddr, "custom_domain_status", "pending"),
					func(_ *terraform.State) error { return expectSent(fake, "custom_domain_enabled", true) },
				),
			},
			{Config: cfg("status.acme.com"), PlanOnly: true},
			{
				Config: cfg(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(statusPageAddr, "custom_domain_enabled", "false"),
					func(_ *terraform.State) error { return expectSent(fake, "custom_domain_enabled", false) },
				),
			},
			{Config: cfg(""), PlanOnly: true},
		},
	})
}

// A custom_domain the server would store in another form fails at plan time,
// naming the form to write, instead of "Provider produced inconsistent result
// after apply" and a diff on every plan after.
func TestStatusPagePlan_NonCanonicalDomainIsRejected(t *testing.T) {
	fake := newStatusPageFake(t, true)
	planTest(t, fake.handler)

	for _, domain := range []string{"Status.Acme.com", "https://status.acme.com", "status.acme.com.", "status.acme.com:443"} {
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{{
				Config: providerConfig + fmt.Sprintf(`
resource "fivenines_status_page" "test" {
  name          = "ACME Status"
  custom_domain = %q
}`, domain),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`(?s)Non-canonical Custom Domain.*Write\s+"status\.acme\.com"`),
			}},
		})
	}
	if len(fake.writes) != 0 {
		t.Errorf("a rejected configuration reached the API: %v", fake.writes)
	}
}

// Against the API from before #1251, which has neither custom_domain_status
// nor custom_domain_verification, the two read as null and nothing drifts:
// the provider can ship before the server does.
func TestStatusPagePlan_ServerWithoutTheProofFields(t *testing.T) {
	fake := newStatusPageFake(t, false)
	planTest(t, fake.handler)

	cfg := func(name string) string {
		return providerConfig + fmt.Sprintf(`
resource "fivenines_status_page" "test" {
  name          = %q
  custom_domain = "status.acme.com"
}`, name)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg("ACME Status"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(statusPageAddr, "custom_domain_enabled", "true"),
					resource.TestCheckNoResourceAttr(statusPageAddr, "custom_domain_status"),
					resource.TestCheckNoResourceAttr(statusPageAddr, "custom_domain_verification.txt_record.value"),
					resource.TestCheckResourceAttr(statusPageAddr, "badge_visibility", "follow_page"),
				),
			},
			{Config: cfg("ACME Status"), PlanOnly: true},
			{Config: cfg("ACME Corp Status")},
			{Config: cfg("ACME Corp Status"), PlanOnly: true},
		},
	})
}

// A custom_domain that is only known at apply time (here derived from
// timestamp(), which a plan cannot resolve) has to leave custom_domain_enabled
// unknown in the plan. Terraform plans the resource again during the apply,
// with the domain known, and the modifier decides then: on create "a domain on
// a new page turns it on", on an update whose domain resolves to "" "clearing
// the domain turns it off". Any known guess at plan time (the stored toggle,
// or false) disagrees with that final plan, and Terraform aborts the apply
// with "Provider produced inconsistent final plan".
//
// Value: protects=a plan with a custom_domain unknown until apply (create turns the toggle on, an update clearing the domain turns it off, no inconsistent final plan); fails_when=customDomainEnabledModifier plans a known value (the stored toggle, or false) while the domain is unknown, verified by mutating the modifier in a scratch copy: both variants fail only this test; why_new=no other plan test has an unknown custom_domain, and the unit rows for customDomainEnabledFor do not drive the modifier itself; seam=none; no_claim=customDomainEnabledInput's unknown branch, which Terraform's apply-time re-plan never reaches, or an unknown domain resolving to a different non-empty domain
func TestStatusPagePlan_DomainKnownOnlyAtApply(t *testing.T) {
	fake := newStatusPageFake(t, true)
	planTest(t, fake.handler)

	// ignore_changes keeps terraform_data's output stable once created, so the
	// domain is unknown only in the step that creates or replaces it.
	cfg := func(generation, domain string) string {
		return providerConfig + fmt.Sprintf(`
resource "terraform_data" "domain" {
  input            = timestamp()
  triggers_replace = %q
  lifecycle {
    ignore_changes = [input]
  }
}

resource "fivenines_status_page" "test" {
  name          = "ACME Status"
  custom_domain = terraform_data.domain.output != "" ? %q : "unreachable"
}`, generation, domain)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg("1", "status.acme.com"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectUnknownValue(statusPageAddr, tfjsonpath.New("custom_domain")),
						plancheck.ExpectUnknownValue(statusPageAddr, tfjsonpath.New("custom_domain_enabled")),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(statusPageAddr, "custom_domain", "status.acme.com"),
					resource.TestCheckResourceAttr(statusPageAddr, "custom_domain_enabled", "true"),
					func(_ *terraform.State) error { return expectSent(fake, "custom_domain_enabled", true) },
				),
			},
			{Config: cfg("1", "status.acme.com"), PlanOnly: true},
			{
				Config: cfg("2", ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectUnknownValue(statusPageAddr, tfjsonpath.New("custom_domain")),
						plancheck.ExpectUnknownValue(statusPageAddr, tfjsonpath.New("custom_domain_enabled")),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(statusPageAddr, "custom_domain", ""),
					resource.TestCheckResourceAttr(statusPageAddr, "custom_domain_enabled", "false"),
					func(_ *terraform.State) error { return expectSent(fake, "custom_domain_enabled", false) },
				),
			},
			{Config: cfg("2", ""), PlanOnly: true},
		},
	})
}

// A domain cleared while state holds a stale `false` (the server's migration
// turned the toggle on after the last refresh): the toggle is sent as false
// anyway. Omitted, the server would keep its `true` beside a blank domain and
// refuse the save with "Custom domain can't be blank".
func TestStatusPagePlan_ClearingTheDomainOverAStaleToggle(t *testing.T) {
	fake := newStatusPageFake(t, true)
	planTest(t, fake.handler)

	cleared := providerConfig + `
resource "fivenines_status_page" "test" {
  name          = "ACME Status"
  custom_domain = ""
}`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + `
resource "fivenines_status_page" "test" {
  name                  = "ACME Status"
  custom_domain         = "status.acme.com"
  custom_domain_enabled = false
}`,
			},
			{
				PreConfig: func() {
					fake.mu.Lock()
					fake.beforePatch = map[string]interface{}{"custom_domain_enabled": true}
					fake.mu.Unlock()
				},
				Config: cleared,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(statusPageAddr, "custom_domain", ""),
					resource.TestCheckResourceAttr(statusPageAddr, "custom_domain_enabled", "false"),
					func(_ *terraform.State) error { return expectSent(fake, "custom_domain_enabled", false) },
				),
			},
			{Config: cleared, PlanOnly: true},
		},
	})
}

// The DNS records are meant to feed a DNS provider's resources, so an update
// that leaves the domain alone (a rename) plans them as stored rather than
// "known after apply", which would plan a DNS change on every edit of the
// page. Changing the domain still plans them unknown: the server issues a new
// TXT value.
func TestStatusPagePlan_UnrelatedUpdateKeepsTheDNSRecordsKnown(t *testing.T) {
	fake := newStatusPageFake(t, true)
	planTest(t, fake.handler)

	cfg := func(name, domain string) string {
		return providerConfig + fmt.Sprintf(`
resource "fivenines_status_page" "test" {
  name          = %q
  custom_domain = %q
}`, name, domain)
	}
	txtValue := tfjsonpath.New("custom_domain_verification").AtMapKey("txt_record").AtMapKey("value")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: cfg("ACME Status", "status.acme.com")},
			{
				Config: cfg("ACME Corp Status", "status.acme.com"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(statusPageAddr, plancheck.ResourceActionUpdate),
						plancheck.ExpectKnownValue(statusPageAddr, txtValue, knownvalue.StringExact("fivenines-verify=0123abcd")),
						plancheck.ExpectKnownValue(statusPageAddr, tfjsonpath.New("custom_domain_status"), knownvalue.StringExact("pending")),
					},
				},
			},
			{
				Config: cfg("ACME Corp Status", "status.acme.org"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectUnknownValue(statusPageAddr, tfjsonpath.New("custom_domain_verification")),
						plancheck.ExpectUnknownValue(statusPageAddr, tfjsonpath.New("custom_domain_status")),
					},
				},
				Check: resource.TestCheckResourceAttr(statusPageAddr, "custom_domain_verification.txt_record.name", "_fivenines-challenge.status.acme.org"),
			},
			{Config: cfg("ACME Corp Status", "status.acme.org"), PlanOnly: true},
		},
	})
}

// A page whose domain is managed outside Terraform (set in the dashboard, the
// configuration names neither custom_domain nor the toggle): a rename sends
// neither, so the domain stays on, and nothing drifts afterwards.
func TestStatusPagePlan_UnmanagedDomainRenameKeepsToggle(t *testing.T) {
	fake := newStatusPageFake(t, true)
	planTest(t, fake.handler)

	cfg := func(name string) string {
		return providerConfig + fmt.Sprintf(`
resource "fivenines_status_page" "test" {
  name = %q
}`, name)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: cfg("ACME Status")},
			{
				PreConfig: func() {
					fake.set("custom_domain", "status.acme.com")
					fake.set("custom_domain_enabled", true)
				},
				Config: cfg("ACME Corp Status"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(statusPageAddr, "custom_domain", "status.acme.com"),
					resource.TestCheckResourceAttr(statusPageAddr, "custom_domain_enabled", "true"),
					func(_ *terraform.State) error { return expectSent(fake, "custom_domain_enabled", nil) },
					func(_ *terraform.State) error { return expectSent(fake, "custom_domain", nil) },
				),
			},
			{Config: cfg("ACME Corp Status"), PlanOnly: true},
		},
	})
}

// `custom_domain = ""` on an organization without white-label: the server saves
// the domain as null, which is the same "no domain". The planned "" is kept
// instead of failing the apply with "Provider produced inconsistent result",
// and the refreshed null does not plan `null -> ""` on every run.
func TestStatusPagePlan_BlankDomainWithoutWhiteLabel(t *testing.T) {
	fake := newStatusPageFake(t, true)
	fake.noWhiteLabel = true
	planTest(t, fake.handler)

	cfg := func(name string) string {
		return providerConfig + fmt.Sprintf(`
resource "fivenines_status_page" "test" {
  name          = %q
  custom_domain = ""
}`, name)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg("ACME Status"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(statusPageAddr, "custom_domain", ""),
					resource.TestCheckResourceAttr(statusPageAddr, "custom_domain_enabled", "false"),
				),
			},
			{Config: cfg("ACME Status"), PlanOnly: true},
			{
				Config: cfg("ACME Corp Status"),
				Check:  resource.TestCheckResourceAttr(statusPageAddr, "custom_domain", ""),
			},
			{Config: cfg("ACME Corp Status"), PlanOnly: true},
		},
	})
}

// A non-blank custom_domain on an organization without white-label: the server
// saves the page without it whenever the request does not turn the toggle on
// (that one is refused). The apply fails naming the reason, instead of
// "Provider produced inconsistent result", both on a page configured with the
// toggle off and on a page whose organization lost white-label since.
func TestStatusPagePlan_DomainDroppedWithoutWhiteLabel(t *testing.T) {
	t.Run("toggle off", func(t *testing.T) {
		fake := newStatusPageFake(t, true)
		fake.noWhiteLabel = true
		planTest(t, fake.handler)
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{{
				Config: providerConfig + `
resource "fivenines_status_page" "test" {
  name                  = "ACME Status"
  custom_domain         = "status.acme.com"
  custom_domain_enabled = false
}`,
				ExpectError: regexp.MustCompile(`Custom Domain Dropped By The Server`),
			}},
		})
	})

	t.Run("white-label lapsed", func(t *testing.T) {
		fake := newStatusPageFake(t, true)
		planTest(t, fake.handler)
		cfg := func(name string) string {
			return providerConfig + fmt.Sprintf(`
resource "fivenines_status_page" "test" {
  name          = %q
  custom_domain = "status.acme.com"
}`, name)
		}
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{Config: cfg("ACME Status")},
				{
					PreConfig:   func() { fake.mu.Lock(); fake.noWhiteLabel = true; fake.mu.Unlock() },
					Config:      cfg("ACME Corp Status"),
					ExpectError: regexp.MustCompile(`Custom Domain Dropped By The Server`),
				},
			},
		})
	})
}
