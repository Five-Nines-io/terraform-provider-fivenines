package provider_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// expires_in_hours (server #2530) is the invitation link's lifetime. It is
// Optional + Computed: unset, the server uses 168 and an existing
// configuration plans nothing; set, a new value re-sends the pending invitation
// IN PLACE, the way a new role does (not a replace: a replace would revoke the
// live link first, then often hit the per-recipient send budget). These cases
// run against a fake that keeps the server's rules: POST is an upsert keyed on
// the address, 168 when the field is absent, a refused POST writes nothing, and
// the field is echoed on every read. Never against production: an invitation
// emails a real address.

type invitationFake struct {
	mu sync.Mutex
	// posts is every POST body's invitation object, in order.
	posts []map[string]interface{}
	// rows is the pending invitations by address.
	rows   map[string]map[string]interface{}
	nextID int64
	// omitExpires serves rows without expires_in_hours, as a server from before
	// the field did.
	omitExpires bool
	// accepted moves every invitation to the member roster.
	accepted atomic.Bool
	// refuse answers every POST with the send budget's 429 and writes nothing.
	refuse atomic.Bool
	// deletes counts revokes, refused the POSTs refused by the send budget.
	deletes atomic.Int32
	refused atomic.Int32
}

func newInvitationFake() *invitationFake {
	return &invitationFake{rows: map[string]map[string]interface{}{}, nextID: 11}
}

func (f *invitationFake) render(row map[string]interface{}) map[string]interface{} {
	out := map[string]interface{}{}
	for k, v := range row {
		if k == "expires_in_hours" && f.omitExpires {
			continue
		}
		out[k] = v
	}
	return out
}

func (f *invitationFake) lastPost() map[string]interface{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.posts) == 0 {
		return nil
	}
	return f.posts[len(f.posts)-1]
}

func (f *invitationFake) postCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.posts)
}

func (f *invitationFake) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")

	switch {
	case r.URL.Path == "/api/v1/organization/members":
		members := []map[string]interface{}{}
		if f.accepted.Load() {
			members = append(members, map[string]interface{}{
				"id": 7, "user_id": 91, "email": "newhire@acme.com", "role": "member",
				"two_factor_enabled": false, "joined_at": "2026-09-02T00:00:00Z", "updated_at": "2026-09-02T00:00:00Z",
			})
		}
		json.NewEncoder(w).Encode(map[string]interface{}{
			"members": members,
			"meta":    map[string]int{"current_page": 1, "total_pages": 1, "total_count": len(members), "per_page": 100},
		})

	case r.Method == http.MethodPost && f.refuse.Load():
		// The server's send-budget refusal, scope included. Retry-After is 0
		// so a client that retried would show up in `refused` rather than
		// hang the test; TestClient_RateLimit_ScopedBudgetIsNotRetried covers
		// the real wait.
		f.refused.Add(1)
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusTooManyRequests)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"error": "Too many invitations to this address today.",
			"scope": "invitation_send_budget", "retry_after": 0,
		})

	case r.Method == http.MethodPost:
		var body struct {
			Invitation map[string]interface{} `json:"invitation"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		f.posts = append(f.posts, body.Invitation)

		email := strings.ToLower(fmt.Sprint(body.Invitation["email"]))
		hours := int64(168)
		if v, ok := body.Invitation["expires_in_hours"].(float64); ok {
			hours = int64(v)
		}
		role := "member"
		if v, ok := body.Invitation["role"].(string); ok && v != "" {
			role = v
		}
		row, ok := f.rows[email]
		if !ok {
			f.nextID++
			row = map[string]interface{}{"id": f.nextID, "email": email, "created_at": "2026-09-01T00:00:00Z"}
			f.rows[email] = row
		}
		row["role"], row["status"], row["invited_by"] = role, "pending", "admin@acme.com"
		row["expires_in_hours"], row["expires_at"] = hours, "2026-09-08T00:00:00Z"
		row["accepted_at"], row["updated_at"] = nil, "2026-09-01T00:00:00Z"
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]interface{}{"invitation": f.render(row)})

	case r.Method == http.MethodDelete:
		f.deletes.Add(1)
		for email, row := range f.rows {
			if strings.HasSuffix(r.URL.Path, fmt.Sprintf("/%d", row["id"])) {
				delete(f.rows, email)
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
		json.NewEncoder(w).Encode(map[string]string{"error": "not found"})

	default: // the invitation index
		list := []map[string]interface{}{}
		if !f.accepted.Load() {
			for _, row := range f.rows {
				list = append(list, f.render(row))
			}
		}
		json.NewEncoder(w).Encode(map[string]interface{}{
			"invitations": list,
			"meta":        map[string]int{"current_page": 1, "total_pages": 1, "total_count": len(list), "per_page": 100},
		})
	}
}

const invitationAddr = "fivenines_organization_invitation.new_hire"

func invitationConfig(extra string) string {
	return providerConfig + `
resource "fivenines_organization_invitation" "new_hire" {
  email = "newhire@acme.com"
` + extra + `}`
}

// Unset, nothing reaches the API and the server's 168 lands in state, with no
// change planned afterwards.
func TestOrganizationInvitationPlan_ExpiresInHoursDefaultsServerSide(t *testing.T) {
	fake := newInvitationFake()
	planTest(t, fake.handle)

	cfg := invitationConfig("")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(invitationAddr, "expires_in_hours", "168"),
					func(*terraform.State) error {
						if _, sent := fake.lastPost()["expires_in_hours"]; sent {
							return fmt.Errorf("an unset expires_in_hours must stay off the request, got %v", fake.lastPost())
						}
						return nil
					},
				),
			},
			{Config: cfg, PlanOnly: true},
		},
	})
}

// Set, the value is sent and kept; a new value re-sends the same invitation in
// place (same id, no revoke); and removing it from the configuration afterwards
// plans nothing. A role change after that re-sends with the lifetime the
// invitation already has (24), because the upsert would otherwise reset it to
// 168.
func TestOrganizationInvitationPlan_ExpiresInHoursIsSentAndUpdatesInPlace(t *testing.T) {
	fake := newInvitationFake()
	planTest(t, fake.handle)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: invitationConfig("  expires_in_hours = 72\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(invitationAddr, "expires_in_hours", "72"),
					func(*terraform.State) error {
						if got := fake.lastPost()["expires_in_hours"]; got != float64(72) {
							return fmt.Errorf("expected expires_in_hours 72 on the request, got %v", got)
						}
						return nil
					},
				),
			},
			{Config: invitationConfig("  expires_in_hours = 72\n"), PlanOnly: true},
			{
				Config: invitationConfig("  expires_in_hours = 24\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(invitationAddr, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(invitationAddr, "expires_in_hours", "24"),
					resource.TestCheckResourceAttr(invitationAddr, "id", "12"),
					func(*terraform.State) error {
						if got := fake.lastPost()["expires_in_hours"]; got != float64(24) {
							return fmt.Errorf("expected expires_in_hours 24 on the re-send, got %v", got)
						}
						if n := fake.deletes.Load(); n != 0 {
							return fmt.Errorf("a new lifetime must re-send in place, not revoke: got %d DELETE(s)", n)
						}
						return nil
					},
				),
			},
			// Unset now: the 24 the invitation was sent with stays, and no plan.
			{Config: invitationConfig(""), PlanOnly: true},
			{
				Config: invitationConfig("  role = \"admin\"\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(invitationAddr, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(invitationAddr, "role", "admin"),
					resource.TestCheckResourceAttr(invitationAddr, "expires_in_hours", "24"),
					func(*terraform.State) error {
						if got := fake.lastPost()["expires_in_hours"]; got != float64(24) {
							return fmt.Errorf("the role re-send must carry the current lifetime (24), got %v", got)
						}
						return nil
					},
				),
			},
			{Config: invitationConfig("  role = \"admin\"\n"), PlanOnly: true},
		},
	})
}

// The server accepts 1 to 336 whole hours; anything else fails the plan, before
// an email could go out.
func TestOrganizationInvitationPlan_ExpiresInHoursOutOfRangeIsRejected(t *testing.T) {
	fake := newInvitationFake()
	planTest(t, fake.handle)

	for _, hours := range []string{"0", "337"} {
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{{
				Config:      invitationConfig("  expires_in_hours = " + hours + "\n"),
				ExpectError: regexp.MustCompile(`(?s)expires_in_hours.*between 1 and 336`),
			}},
		})
	}
	if n := fake.postCount(); n != 0 {
		t.Errorf("a refused value must not send an invitation, got %d POST(s)", n)
	}
}

// State with no value for the attribute (a server that does not send it, or
// state written before the provider knew it, as an accepted invitation keeps:
// its Read makes no API call) plans nothing either.
func TestOrganizationInvitationPlan_ExpiresInHoursAbsentFromStateStaysQuiet(t *testing.T) {
	fake := newInvitationFake()
	fake.omitExpires = true
	planTest(t, fake.handle)

	cfg := invitationConfig("")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check:  resource.TestCheckNoResourceAttr(invitationAddr, "expires_in_hours"),
			},
			{Config: cfg, PlanOnly: true},
		},
	})
}

// An accepted invitation is spent: re-sending it with a new lifetime would
// invite somebody who is already a member. The plan says so, as it does for a
// role change, instead of replacing it.
func TestOrganizationInvitationPlan_ExpiresInHoursOnAcceptedInvitationIsRefused(t *testing.T) {
	fake := newInvitationFake()
	planTest(t, fake.handle)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: invitationConfig("")},
			{
				PreConfig: func() { fake.accepted.Store(true) },
				Config:    invitationConfig(""),
				Check:     resource.TestCheckResourceAttr(invitationAddr, "status", "accepted"),
			},
			{
				Config:      invitationConfig("  expires_in_hours = 72\n"),
				ExpectError: regexp.MustCompile(`(?s)already been accepted.*new\s+link\s+lifetime`),
			},
			{Config: invitationConfig(""), PlanOnly: true},
		},
	})
}

// The send budget refuses the re-send (429): the upsert writes nothing, so the
// invitation already sent keeps its link and its lifetime, the apply fails, and
// the state still records the invitation as it is. A replace would have revoked
// the live link before the refused POST.
func TestOrganizationInvitationPlan_RefusedResendKeepsTheInvitation(t *testing.T) {
	fake := newInvitationFake()
	planTest(t, fake.handle)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: invitationConfig("  expires_in_hours = 72\n")},
			{
				PreConfig:   func() { fake.refuse.Store(true) },
				Config:      invitationConfig("  expires_in_hours = 24\n"),
				ExpectError: regexp.MustCompile(`(?s)Error updating organization invitation.*Too many invitations`),
			},
			// The budget frees up: state and API still hold the 72-hour
			// invitation, so going back to 72 plans nothing.
			{
				PreConfig: func() { fake.refuse.Store(false) },
				Config:    invitationConfig("  expires_in_hours = 72\n"),
				PlanOnly:  true,
			},
			{
				Config: invitationConfig("  expires_in_hours = 72\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(invitationAddr, "id", "12"),
					resource.TestCheckResourceAttr(invitationAddr, "expires_in_hours", "72"),
					func(*terraform.State) error {
						if n := fake.deletes.Load(); n != 0 {
							return fmt.Errorf("a refused re-send must not revoke the invitation: got %d DELETE(s)", n)
						}
						if n := fake.postCount(); n != 1 {
							return fmt.Errorf("expected only the original send to have landed, got %d POST(s)", n)
						}
						if n := fake.refused.Load(); n != 1 {
							return fmt.Errorf("a send-budget 429 must not be retried: got %d refused POST(s)", n)
						}
						return nil
					},
				),
			},
		},
	})
}
