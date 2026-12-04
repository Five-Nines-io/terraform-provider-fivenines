package provider_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

// Plan tests for the organization surface. They drive REAL Terraform against a
// fake API, which is the only place the provider's plan is compared against the
// configuration — the unit tests drive Create and Update directly and cannot
// see plan validation at all.

func orgJSON() map[string]interface{} {
	return map[string]interface{}{
		"id": 42, "name": "Acme Corp", "slug": "acme-corp", "display_name": "Acme Corp",
		"plan": "pro", "trialing": false, "seats_used": 4, "seats_total": 10,
		"seats_remaining": 6, "members_count": 3, "pending_invitations_count": 1,
		"created_at": "2026-01-01T00:00:00Z", "updated_at": "2026-01-02T00:00:00Z",
		"restriction_reason": nil,
		"monitors_used":      48, "monitors_limit": 50, "monitors_remaining": 2,
		"monitors_by_type": map[string]int{
			"servers": 20, "tasks": 5, "uptime": 10, "network_devices": 3,
			"mqtt_topic_monitors": 8, "odoo_databases": 2,
		},
		"status_pages_used": 1, "status_pages_limit": 5, "status_pages_remaining": 4,
		"uptime_min_interval_seconds": 60, "data_retention_months": 24,
		"features": map[string]bool{"email_alerts": true, "security_details": true, "saml_sso": false},
	}
}

func memberJSON(role string) map[string]interface{} {
	return map[string]interface{}{
		"id": 7, "user_id": 91, "email": "engineer@acme.com", "role": role,
		"two_factor_enabled": true,
		"joined_at":          "2026-01-01T00:00:00Z", "updated_at": "2026-01-02T00:00:00Z",
	}
}

func membersPage(role string) map[string]interface{} {
	return map[string]interface{}{
		"members": []map[string]interface{}{memberJSON(role)},
		"meta":    map[string]int{"current_page": 1, "total_pages": 1, "total_count": 1, "per_page": 100},
	}
}

// The singleton has no create endpoint, so an apply is a PATCH onto whatever
// organization the key already resolves to.
func TestOrganizationPlan_SingletonAdoptsAndRenames(t *testing.T) {
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"org"`)
		json.NewEncoder(w).Encode(map[string]interface{}{"organization": orgJSON()})
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerConfig + `
resource "fivenines_organization" "this" {
  name = "Acme Corp"
}`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("fivenines_organization.this", "name", "Acme Corp"),
				resource.TestCheckResourceAttr("fivenines_organization.this", "slug", "acme-corp"),
				resource.TestCheckResourceAttr("fivenines_organization.this", "seats_remaining", "6"),
			),
		}},
	})
}

// Create adopts an existing membership rather than creating one, because the
// API has no endpoint that creates a member.
func TestOrganizationMemberPlan_AdoptsExistingMembership(t *testing.T) {
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		json.NewEncoder(w).Encode(membersPage("member"))
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerConfig + `
resource "fivenines_organization_member" "engineer" {
  email = "engineer@acme.com"
  role  = "member"
}`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("fivenines_organization_member.engineer", "id", "7"),
				resource.TestCheckResourceAttr("fivenines_organization_member.engineer", "user_id", "91"),
				resource.TestCheckResourceAttr("fivenines_organization_member.engineer", "two_factor_enabled", "true"),
			),
		}},
	})
}

// Re-casing the configured address is not a different person, and must not plan
// the replacement whose destroy half deletes their account.
func TestOrganizationMemberPlan_RecasingDoesNotReplace(t *testing.T) {
	// The test case's own teardown destroys the resource, so the assertion is
	// that nothing was deleted BEFORE that — checked inside step 2.
	var deletes int
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deletes++
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method == http.MethodPatch {
			json.NewEncoder(w).Encode(map[string]interface{}{"member": memberJSON("member")})
			return
		}
		json.NewEncoder(w).Encode(membersPage("member"))
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + `
resource "fivenines_organization_member" "engineer" {
  email = "Engineer@Acme.com"
  role  = "member"
}`,
			},
			{
				Config: providerConfig + `
resource "fivenines_organization_member" "engineer" {
  email = "engineer@acme.com"
  role  = "member"
}`,
				Check: resource.ComposeAggregateTestCheckFunc(
					// Same membership id across the re-casing: a replacement
					// would have destroyed and re-adopted it.
					resource.TestCheckResourceAttr("fivenines_organization_member.engineer", "id", "7"),
					func(*terraform.State) error {
						if deletes != 0 {
							return fmt.Errorf("re-casing an address issued %d DELETE(s) — that offboards the person and destroys their API tokens", deletes)
						}
						return nil
					},
				),
			},
		},
	})
}

// The headline guard: a role change the API would refuse is caught by the
// X-Dry-Run pre-flight during plan, before any apply starts.
func TestOrganizationMemberPlan_DryRunRefusalFailsThePlan(t *testing.T) {
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			if r.Header.Get("X-Dry-Run") == "true" {
				w.WriteHeader(http.StatusForbidden)
				json.NewEncoder(w).Encode(map[string]interface{}{
					"error": "You cannot change your own role", "code": "forbidden",
				})
				return
			}
			json.NewEncoder(w).Encode(map[string]interface{}{"member": memberJSON("admin")})
			return
		}
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		json.NewEncoder(w).Encode(membersPage("member"))
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + `
resource "fivenines_organization_member" "engineer" {
  email = "engineer@acme.com"
  role  = "member"
}`,
			},
			{
				Config: providerConfig + `
resource "fivenines_organization_member" "engineer" {
  email = "engineer@acme.com"
  role  = "admin"
}`,
				ExpectError: regexp.MustCompile(`role change would be refused`),
			},
		},
	})
}

// skip_plan_validation turns the pre-flight off, for the setup where the key
// that plans is not the key that applies. The same refusal must then reach the
// apply instead of failing the plan.
func TestOrganizationMemberPlan_SkipPlanValidationSuppressesTheDryRun(t *testing.T) {
	// Stateful, like the real API: once the role is patched, the roster reads
	// back the new one. A stub frozen at "member" reports drift on every
	// refresh and hides whatever the provider actually did.
	role := "member"
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			if r.Header.Get("X-Dry-Run") == "true" {
				t.Error("skip_plan_validation is set — no dry-run request may be sent")
			}
			var body struct {
				Membership struct {
					Role string `json:"role"`
				} `json:"membership"`
			}
			json.NewDecoder(r.Body).Decode(&body)
			role = body.Membership.Role
			json.NewEncoder(w).Encode(map[string]interface{}{"member": memberJSON(role)})
			return
		}
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		json.NewEncoder(w).Encode(membersPage(role))
	})

	const skipConfig = `
provider "fivenines" {
  skip_plan_validation = true
}
`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: skipConfig + `
resource "fivenines_organization_member" "engineer" {
  email = "engineer@acme.com"
  role  = "member"
}`,
			},
			{
				Config: skipConfig + `
resource "fivenines_organization_member" "engineer" {
  email = "engineer@acme.com"
  role  = "admin"
}`,
				Check: resource.TestCheckResourceAttr("fivenines_organization_member.engineer", "role", "admin"),
			},
		},
	})
}

// Applying the member resource for an address nobody has accepted yet has to
// name the invitation resource, not surface a bare 404.
func TestOrganizationMemberPlan_UnknownAddressPointsAtTheInvitation(t *testing.T) {
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"members": []map[string]interface{}{},
			"meta":    map[string]int{"current_page": 1, "total_pages": 1, "total_count": 0, "per_page": 100},
		})
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerConfig + `
resource "fivenines_organization_member" "ghost" {
  email = "nobody@acme.com"
  role  = "member"
}`,
			ExpectError: regexp.MustCompile(`fivenines_organization_invitation`),
		}},
	})
}

func TestOrganizationInvitationPlan_CreateDefaultsToMember(t *testing.T) {
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			json.NewEncoder(w).Encode(map[string]interface{}{"invitation": map[string]interface{}{
				"id": 12, "email": "newhire@acme.com", "role": "member", "status": "pending",
				"invited_by": "admin@acme.com", "expires_at": "2026-09-08T00:00:00Z",
				"accepted_at": nil, "created_at": "2026-09-01T00:00:00Z",
				"updated_at": "2026-09-01T00:00:00Z",
			}})
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			json.NewEncoder(w).Encode(map[string]interface{}{
				"invitations": []map[string]interface{}{{
					"id": 12, "email": "newhire@acme.com", "role": "member", "status": "pending",
					"invited_by": "admin@acme.com", "expires_at": "2026-09-08T00:00:00Z",
					"accepted_at": nil, "created_at": "2026-09-01T00:00:00Z",
					"updated_at": "2026-09-01T00:00:00Z",
				}},
				"meta": map[string]int{"current_page": 1, "total_pages": 1, "total_count": 1, "per_page": 100},
			})
		}
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerConfig + `
resource "fivenines_organization_invitation" "new_hire" {
  email = "newhire@acme.com"
}`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("fivenines_organization_invitation.new_hire", "role", "member"),
				resource.TestCheckResourceAttr("fivenines_organization_invitation.new_hire", "status", "pending"),
				resource.TestCheckResourceAttr("fivenines_organization_invitation.new_hire", "id", "12"),
			),
		}},
	})
}

// An invalid role has to fail at plan time, not on the API's 422.
func TestOrganizationInvitationPlan_RejectsOwnerRole(t *testing.T) {
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("plan-time validation must reject the role before any request")
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerConfig + `
resource "fivenines_organization_invitation" "boss" {
  email = "boss@acme.com"
  role  = "owner"
}`,
			ExpectError: regexp.MustCompile(`(?s)Invalid Attribute Value Match`),
		}},
	})
}

func TestOrganizationDataSourcesPlan_Read(t *testing.T) {
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/organization/members":
			json.NewEncoder(w).Encode(membersPage("admin"))
		case "/api/v1/organization/security":
			json.NewEncoder(w).Encode(map[string]interface{}{"security": map[string]interface{}{
				"require_two_factor": true, "two_factor_enforced_at": "2026-08-01T00:00:00Z",
				"members_count": 8, "members_with_two_factor": 5,
				"members_pending_two_factor": 3, "sso_enforced": false,
			}})
		case "/api/v1/organization/saml":
			json.NewEncoder(w).Encode(map[string]interface{}{"saml": map[string]interface{}{
				"configured": true, "enabled": true, "enforce_sso": true,
				"idp_sso_url": "https://idp.acme.com/sso", "idp_certificate_present": true,
				"idp_certificate_expires_at": "2027-01-01T00:00:00Z",
				"session_duration_hours":     24, "domains": []string{"acme.com", "acme.io"},
			}})
		default:
			json.NewEncoder(w).Encode(map[string]interface{}{"organization": orgJSON()})
		}
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerConfig + `
data "fivenines_organization" "this" {}
data "fivenines_organization_members" "all" {}
data "fivenines_organization_security" "this" {}
data "fivenines_organization_saml" "this" {}`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.fivenines_organization.this", "plan", "pro"),
				resource.TestCheckResourceAttr("data.fivenines_organization.this", "seats_remaining", "6"),
				resource.TestCheckNoResourceAttr("data.fivenines_organization.this", "restriction_reason"),
				resource.TestCheckResourceAttr("data.fivenines_organization.this", "monitors_used", "48"),
				resource.TestCheckResourceAttr("data.fivenines_organization.this", "monitors_limit", "50"),
				resource.TestCheckResourceAttr("data.fivenines_organization.this", "monitors_remaining", "2"),
				resource.TestCheckResourceAttr("data.fivenines_organization.this", "monitors_by_type.servers", "20"),
				resource.TestCheckResourceAttr("data.fivenines_organization.this", "monitors_by_type.mqtt_topic_monitors", "8"),
				resource.TestCheckResourceAttr("data.fivenines_organization.this", "monitors_by_type.odoo_databases", "2"),
				resource.TestCheckResourceAttr("data.fivenines_organization.this", "status_pages_used", "1"),
				resource.TestCheckResourceAttr("data.fivenines_organization.this", "status_pages_limit", "5"),
				resource.TestCheckResourceAttr("data.fivenines_organization.this", "status_pages_remaining", "4"),
				resource.TestCheckResourceAttr("data.fivenines_organization.this", "uptime_min_interval_seconds", "60"),
				resource.TestCheckResourceAttr("data.fivenines_organization.this", "data_retention_months", "24"),
				resource.TestCheckResourceAttr("data.fivenines_organization.this", "features.%", "3"),
				resource.TestCheckResourceAttr("data.fivenines_organization.this", "features.security_details", "true"),
				resource.TestCheckResourceAttr("data.fivenines_organization.this", "features.saml_sso", "false"),
				resource.TestCheckResourceAttr("data.fivenines_organization_members.all", "members.#", "1"),
				resource.TestCheckResourceAttr("data.fivenines_organization_members.all", "members.0.role", "admin"),
				resource.TestCheckResourceAttr("data.fivenines_organization_security.this", "members_pending_two_factor", "3"),
				// The date surfaced nowhere else: when it passes, everyone is locked out.
				resource.TestCheckResourceAttr("data.fivenines_organization_saml.this", "idp_certificate_expires_at", "2027-01-01T00:00:00Z"),
				resource.TestCheckResourceAttr("data.fivenines_organization_saml.this", "domains.#", "2"),
			),
		}},
	})
}

// A plan that enforces no monitor or status page limit reports null limits and
// null remainders, which mean "no limit", never zero; and a locked
// organization says why. The counters move on their own as monitors come and
// go, which is fine on a data source: it re-reads on every plan and plans no
// change of its own.
func TestOrganizationDataSourcePlan_UnlimitedAndLocked(t *testing.T) {
	var monitorsUsed atomic.Int64
	monitorsUsed.Store(7)
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		org := orgJSON()
		org["restriction_reason"] = "trial_expired"
		org["monitors_used"] = monitorsUsed.Load()
		org["monitors_limit"], org["monitors_remaining"] = nil, nil
		org["status_pages_limit"], org["status_pages_remaining"] = nil, nil
		org["uptime_min_interval_seconds"] = nil
		// A server that leaves the two objects out: null, never {} (which
		// would read as "this plan grants nothing").
		delete(org, "features")
		delete(org, "monitors_by_type")
		json.NewEncoder(w).Encode(map[string]interface{}{"organization": org})
	})

	const ds = "data.fivenines_organization.this"
	cfg := providerConfig + `
data "fivenines_organization" "this" {}`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ds, "restriction_reason", "trial_expired"),
					resource.TestCheckResourceAttr(ds, "monitors_used", "7"),
					resource.TestCheckNoResourceAttr(ds, "monitors_limit"),
					resource.TestCheckNoResourceAttr(ds, "monitors_remaining"),
					resource.TestCheckNoResourceAttr(ds, "status_pages_limit"),
					resource.TestCheckNoResourceAttr(ds, "status_pages_remaining"),
					resource.TestCheckNoResourceAttr(ds, "uptime_min_interval_seconds"),
				),
				// TestCheckNoResourceAttr cannot tell null from an empty object.
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(ds, tfjsonpath.New("features"), knownvalue.Null()),
					statecheck.ExpectKnownValue(ds, tfjsonpath.New("monitors_by_type"), knownvalue.Null()),
				},
			},
			{
				PreConfig: func() { monitorsUsed.Store(9) },
				Config:    cfg,
				PlanOnly:  true,
			},
		},
	})
}

// An organization that never configured SAML answers with every key null or
// false, so a sweep across tenants never branches on key presence.
func TestOrganizationSamlDataSourcePlan_NeverConfigured(t *testing.T) {
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]interface{}{"saml": map[string]interface{}{
			"configured": false, "enabled": false, "enforce_sso": false,
			"idp_entity_id": nil, "idp_sso_url": nil, "idp_certificate_expires_at": nil,
			"session_duration_hours": nil, "domains": []string{}, "updated_at": nil,
		}})
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerConfig + `
data "fivenines_organization_saml" "this" {}`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.fivenines_organization_saml.this", "configured", "false"),
				resource.TestCheckNoResourceAttr("data.fivenines_organization_saml.this", "idp_sso_url"),
				resource.TestCheckResourceAttr("data.fivenines_organization_saml.this", "domains.#", "0"),
			),
		}},
	})
}

// An empty roster has to render as an empty list, not null: a `for` expression
// over a null list fails at plan time, so the "nobody yet" case would break
// every configuration that iterates the members.
func TestOrganizationMembersDataSourcePlan_EmptyRoster(t *testing.T) {
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"members": []map[string]interface{}{},
			"meta":    map[string]int{"current_page": 1, "total_pages": 1, "total_count": 0, "per_page": 100},
		})
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerConfig + `
data "fivenines_organization_members" "all" {}

# The iteration that a null list breaks.
output "emails" {
  value = [for m in data.fivenines_organization_members.all.members : m.email]
}`,
			Check: resource.TestCheckResourceAttr("data.fivenines_organization_members.all", "members.#", "0"),
		}},
	})
}

// Fix 4 returns from Update having written state assembled from PRIOR state plus
// the planned email, rather than from an API response. That is exactly the shape
// that trips "Provider produced inconsistent result after apply" — every
// attribute Terraform planned as KNOWN must come back identical. A direct-call
// unit test cannot see that check; only real Terraform can.
func TestOrganizationInvitationPlan_RecasingAppliesConsistently(t *testing.T) {
	var posts int
	invitation := map[string]interface{}{
		"id": 12, "email": "newhire@acme.com", "role": "member", "status": "pending",
		"invited_by": "admin@acme.com", "expires_at": "2026-09-08T00:00:00Z",
		"accepted_at": nil, "created_at": "2026-09-01T00:00:00Z",
		"updated_at": "2026-09-01T00:00:00Z",
	}
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			posts++
			w.WriteHeader(http.StatusCreated)
			json.NewEncoder(w).Encode(map[string]interface{}{"invitation": invitation})
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			json.NewEncoder(w).Encode(map[string]interface{}{
				"invitations": []map[string]interface{}{invitation},
				"meta":        map[string]int{"current_page": 1, "total_pages": 1, "total_count": 1, "per_page": 100},
			})
		}
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + `
resource "fivenines_organization_invitation" "new_hire" {
  email = "newhire@acme.com"
  role  = "member"
}`,
			},
			{
				// Only the casing moves. The apply must COMPLETE (no consistency
				// error), converge (no perpetual diff), and send no second email.
				Config: providerConfig + `
resource "fivenines_organization_invitation" "new_hire" {
  email = "NewHire@Acme.com"
  role  = "member"
}`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_organization_invitation.new_hire", "email", "NewHire@Acme.com"),
					resource.TestCheckResourceAttr("fivenines_organization_invitation.new_hire", "id", "12"),
					resource.TestCheckResourceAttr("fivenines_organization_invitation.new_hire", "status", "pending"),
					// The computed fields must survive the state-only write.
					resource.TestCheckResourceAttr("fivenines_organization_invitation.new_hire", "created_at", "2026-09-01T00:00:00Z"),
					resource.TestCheckResourceAttr("fivenines_organization_invitation.new_hire", "invited_by", "admin@acme.com"),
					func(*terraform.State) error {
						// One POST for the create, none for the re-casing.
						if posts != 1 {
							return fmt.Errorf("re-casing sent %d extra invitation email(s), invalidating the live link", posts-1)
						}
						return nil
					},
				),
			},
			{
				// Third step, same config: proves the state written by fix 4
				// converges instead of showing a perpetual diff.
				Config: providerConfig + `
resource "fivenines_organization_invitation" "new_hire" {
  email = "NewHire@Acme.com"
  role  = "member"
}`,
				PlanOnly: true,
			},
		},
	})
}

// The member half of the same shape (fix 8), through real Terraform.
func TestOrganizationMemberPlan_RecasingAppliesConsistently(t *testing.T) {
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method == http.MethodPatch {
			json.NewEncoder(w).Encode(map[string]interface{}{"member": memberJSON("member")})
			return
		}
		json.NewEncoder(w).Encode(membersPage("member"))
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + `
resource "fivenines_organization_member" "engineer" {
  email = "engineer@acme.com"
  role  = "member"
}`,
			},
			{
				Config: providerConfig + `
resource "fivenines_organization_member" "engineer" {
  email = "Engineer@Acme.com"
  role  = "member"
}`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_organization_member.engineer", "email", "Engineer@Acme.com"),
					resource.TestCheckResourceAttr("fivenines_organization_member.engineer", "id", "7"),
					resource.TestCheckResourceAttr("fivenines_organization_member.engineer", "user_id", "91"),
					resource.TestCheckResourceAttr("fivenines_organization_member.engineer", "joined_at", "2026-01-01T00:00:00Z"),
				),
			},
			{
				Config: providerConfig + `
resource "fivenines_organization_member" "engineer" {
  email = "Engineer@Acme.com"
  role  = "member"
}`,
				PlanOnly: true,
			},
		},
	})
}
