package provider_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// The error branches of fivenines_dashboard_share (#69), against
// fakeDashboardAPI with a thin override in front of it: the fake itself only
// answers success, and these branches are reached when the API does not.

// shareFault is a switchable override of the share endpoints and the
// dashboard read. The zero value forwards everything to the fake.
type shareFault struct {
	mu sync.Mutex
	// shareStatus answers POST /share with this status (0: forward).
	shareStatus int
	// shareReportsUnshared answers POST /share with a 200 whose dashboard
	// reads shared = false.
	shareReportsUnshared bool
	// unshareStatus answers DELETE /share with this status (0: forward).
	unshareStatus int
	// unshareReportsShared answers DELETE /share with a 200 whose dashboard
	// still reads shared = true.
	unshareReportsShared bool
	// dashboardGone answers GET /api/v1/dashboards/12 and its /share with 404.
	dashboardGone bool
}

func (s *shareFault) set(apply func(*shareFault)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	apply(s)
}

func (s *shareFault) wrap(next func(http.ResponseWriter, *http.Request)) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		shareStatus, unshared, unshareStatus, gone := s.shareStatus, s.shareReportsUnshared, s.unshareStatus, s.dashboardGone
		stillShared := s.unshareReportsShared
		s.mu.Unlock()

		apiError := func(status int, msg string) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			json.NewEncoder(w).Encode(map[string]interface{}{"error": msg})
		}
		isShare := strings.HasSuffix(r.URL.Path, "/share")
		switch {
		case gone && (r.URL.Path == "/api/v1/dashboards/12" || isShare):
			apiError(http.StatusNotFound, "Not found")
			return
		case isShare && r.Method == http.MethodPost && shareStatus != 0:
			apiError(shareStatus, "You may not share this dashboard")
			return
		case isShare && r.Method == http.MethodPost && unshared:
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]interface{}{
				"dashboard": map[string]interface{}{"id": 12, "name": "Fleet health", "shared": false, "share_url": nil},
			})
			return
		case isShare && r.Method == http.MethodDelete && unshareStatus != 0:
			apiError(unshareStatus, "Unshare failed")
			return
		case isShare && r.Method == http.MethodDelete && stillShared:
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]interface{}{
				"dashboard": map[string]interface{}{"id": 12, "name": "Fleet health", "shared": true, "share_url": nil},
			})
			return
		}
		next(w, r)
	}
}

// Value: protects=a refused or unconfirmed share fails the apply and records no share in state; fails_when=Create drops the `!dashboard.Shared` guard (state then claims a link that does not exist, and every refresh plans a re-share) or swallows the ShareDashboard error; why_new=no existing test makes POST /share fail or answer shared=false, the client test only proves a 403 is an error at the client layer; seam=none; no_claim=does not prove the real API ever answers 200 with shared=false.
func TestDashboardSharePlan_CreateFailuresStoreNoShare(t *testing.T) {
	api := newFakeDashboardAPI()
	fault := &shareFault{}
	planTest(t, fault.wrap(api.handler()))

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			PreConfig:   func() { fault.set(func(s *shareFault) { s.shareStatus = http.StatusForbidden }) },
			Config:      shareDashboardShared,
			ExpectError: regexp.MustCompile(`Error sharing dashboard`),
		}, {
			PreConfig: func() {
				fault.set(func(s *shareFault) { s.shareStatus, s.shareReportsUnshared = 0, true })
			},
			Config:      shareDashboardShared,
			ExpectError: regexp.MustCompile(`(?s)reports it as not\s+shared`),
		}, {
			// Neither failed create left a share in state (tainted or not):
			// a configuration without the resource plans nothing, and no
			// revoke was ever sent.
			PreConfig: func() { fault.set(func(s *shareFault) { s.shareReportsUnshared = false }) },
			Config:    shareDashboardOnly,
			PlanOnly:  true,
		}, {
			Config: shareDashboardOnly,
			Check: func(_ *terraform.State) error {
				api.mu.Lock()
				defer api.mu.Unlock()
				if api.unshares != 0 {
					return fmt.Errorf("a share that never existed was revoked %d times", api.unshares)
				}
				return nil
			},
		}},
	})
}

// Value: protects=a dashboard deleted outside Terraform drops its share from state on refresh instead of failing every plan; fails_when=Read's IsNotFound branch is removed or narrowed, so the 404 becomes "Error reading dashboard share"; why_new=the existing out-of-band test revokes the link (shared=false) but never deletes the dashboard, so the 404 branch is unexercised; seam=none; no_claim=does not cover a non-404 read error.
func TestDashboardSharePlan_DashboardDeletedOutsideTerraformLeavesState(t *testing.T) {
	api := newFakeDashboardAPI()
	fault := &shareFault{}
	planTest(t, fault.wrap(api.handler()))

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: shareDashboardShared,
		}, {
			// Both the dashboard and its share leave state on refresh, so the
			// plan recreates them rather than erroring.
			PreConfig:          func() { fault.set(func(s *shareFault) { s.dashboardGone = true }) },
			Config:             shareDashboardShared,
			PlanOnly:           true,
			ExpectNonEmptyPlan: true,
		}},
	})
}

// Value: protects=a refused or unconfirmed revoke fails the destroy and keeps the share in state, while a revoke of a dashboard that is already gone succeeds; fails_when=Delete swallows every UnshareDashboard error (a live link silently leaves state) or drops the IsNotFound branch (a destroy after the dashboard vanished can never finish); why_new=the existing tests only ever revoke successfully; seam=none; no_claim=does not prove which status the real API answers for a missing dashboard beyond 404.
func TestDashboardSharePlan_RevokeFailures(t *testing.T) {
	api := newFakeDashboardAPI()
	fault := &shareFault{}
	planTest(t, fault.wrap(api.handler()))

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: shareDashboardShared,
		}, {
			PreConfig:   func() { fault.set(func(s *shareFault) { s.unshareStatus = http.StatusForbidden }) },
			Config:      shareDashboardOnly,
			ExpectError: regexp.MustCompile(`Error revoking dashboard share`),
		}, {
			// The refused revoke kept the share in state: it is still planned
			// for destruction.
			PreConfig:          func() { fault.set(func(s *shareFault) { s.unshareStatus = 0 }) },
			Config:             shareDashboardOnly,
			PlanOnly:           true,
			ExpectNonEmptyPlan: true,
		}, {
			// A revoke the API accepts but answers with the dashboard still
			// shared fails too, and keeps the share in state.
			PreConfig:   func() { fault.set(func(s *shareFault) { s.unshareReportsShared = true }) },
			Config:      shareDashboardOnly,
			ExpectError: regexp.MustCompile(`(?s)still reports it as\s+shared`),
		}, {
			PreConfig:          func() { fault.set(func(s *shareFault) { s.unshareReportsShared = false }) },
			Config:             shareDashboardOnly,
			PlanOnly:           true,
			ExpectNonEmptyPlan: true,
		}, {
			// The dashboard vanished between refresh and revoke: the 404 means
			// the link is gone with it, and the destroy completes.
			PreConfig: func() { fault.set(func(s *shareFault) { s.unshareStatus = http.StatusNotFound }) },
			Config:    shareDashboardOnly,
		}, {
			PreConfig: func() { fault.set(func(s *shareFault) { s.unshareStatus = 0 }) },
			Config:    shareDashboardOnly,
			PlanOnly:  true,
		}},
	})
}
