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
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

const (
	planMattermostURL    = "https://chat.example.com/hooks/abcdefghij0123456789klmnop"
	planMattermostURLAlt = "https://chat.example.com/hooks/qrstuvwxyz0123456789abcdef"
)

// integrationPlanHandler is the integrations API as the server behaves for a
// Mattermost channel: the create answers 201 with the channel already verified
// (the connect message was the proof) and no webhook block; the URL is never
// serialized again; the same URL cannot be connected twice in an organisation
// ("already connected", a 422), which is what makes the order of a replacement
// matter. It also serves the index, filtered on the backing class name.
func integrationPlanHandler(t *testing.T) func(http.ResponseWriter, *http.Request) {
	var mu sync.Mutex
	type stored struct {
		id   int64
		typ  string
		name string
		url  string
	}
	rows := map[int64]*stored{}
	var nextID int64

	render := func(s *stored) map[string]interface{} {
		return map[string]interface{}{
			"id": s.id, "type": s.typ, "name": s.name, "provider": "Mattermost",
			"enabled": true, "verified": true,
			"created_at": "2026-12-04T00:00:00Z", "updated_at": "2026-12-04T00:00:00Z",
		}
	}

	return func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")

		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/integrations":
			var body struct {
				Integration map[string]string `json:"integration"`
			}
			json.NewDecoder(r.Body).Decode(&body)
			in := body.Integration
			if in["type"] != "mattermost" {
				t.Errorf("unexpected create of type %q", in["type"])
			}
			for k := range in {
				if k != "type" && k != "name" && k != "url" {
					t.Errorf("unexpected %q in a mattermost create body", k)
				}
			}
			for _, s := range rows {
				if s.url == in["url"] {
					w.WriteHeader(http.StatusUnprocessableEntity)
					json.NewEncoder(w).Encode(map[string]string{"error": "This Mattermost webhook is already connected"})
					return
				}
			}
			nextID++
			s := &stored{id: nextID, typ: "MattermostIntegration", name: in["name"], url: in["url"]}
			rows[s.id] = s
			w.WriteHeader(http.StatusCreated)
			json.NewEncoder(w).Encode(map[string]interface{}{"integration": render(s)})

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/integrations":
			list := []map[string]interface{}{}
			for _, s := range rows {
				if f := r.URL.Query().Get("type"); f == "" || f == s.typ {
					list = append(list, render(s))
				}
			}
			json.NewEncoder(w).Encode(map[string]interface{}{
				"integrations": list,
				"meta":         map[string]int{"current_page": 1, "total_pages": 1, "total_count": len(list), "per_page": 100},
			})

		case strings.HasPrefix(r.URL.Path, "/api/v1/integrations/"):
			id := pathID(r.URL.Path)
			s, ok := rows[id]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				json.NewEncoder(w).Encode(map[string]string{"error": "not found"})
				return
			}
			if r.Method == http.MethodDelete {
				delete(rows, id)
				w.WriteHeader(http.StatusNoContent)
				return
			}
			json.NewEncoder(w).Encode(map[string]interface{}{"integration": render(s)})

		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusTeapot)
		}
	}
}

func mattermostConfig(name, url string) string {
	return fmt.Sprintf(providerConfig+`
resource "fivenines_integration" "test" {
  type = "mattermost"
  name = %[1]q
  url  = %[2]q
}
`, name, url)
}

// The create round trip, then the second plan that has to be empty: the name
// comes back as sent, and the URL, which no read returns, stays as configured.
// A rename replaces the channel, and has to destroy the old one first, since
// the server refuses to connect a URL that is still connected.
func TestIntegrationPlan_MattermostRoundTrip(t *testing.T) {
	planTest(t, integrationPlanHandler(t))

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: mattermostConfig("#ops-alerts", planMattermostURL),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						// The URL is the credential: the plan must not print it.
						plancheck.ExpectSensitiveValue("fivenines_integration.test", tfjsonpath.New("url")),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_integration.test", "id", "1"),
					resource.TestCheckResourceAttr("fivenines_integration.test", "type", "mattermost"),
					resource.TestCheckResourceAttr("fivenines_integration.test", "name", "#ops-alerts"),
					resource.TestCheckResourceAttr("fivenines_integration.test", "url", planMattermostURL),
					resource.TestCheckResourceAttr("fivenines_integration.test", "verified", "true"),
					resource.TestCheckResourceAttr("fivenines_integration.test", "enabled", "true"),
					resource.TestCheckNoResourceAttr("fivenines_integration.test", "webhook_signing_secret"),
					resource.TestCheckNoResourceAttr("fivenines_integration.test", "webhook_verification_token"),
				),
			},
			{
				Config: mattermostConfig("#ops-alerts", planMattermostURL),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				RefreshState: true,
				Check:        resource.TestCheckResourceAttr("fivenines_integration.test", "url", planMattermostURL),
			},
			{
				Config: mattermostConfig("#platform-alerts", planMattermostURL),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("fivenines_integration.test", plancheck.ResourceActionDestroyBeforeCreate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_integration.test", "id", "2"),
					resource.TestCheckResourceAttr("fivenines_integration.test", "name", "#platform-alerts"),
				),
			},
			{
				Config: mattermostConfig("#platform-alerts", planMattermostURLAlt),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("fivenines_integration.test", plancheck.ResourceActionDestroyBeforeCreate),
					},
				},
				Check: resource.TestCheckResourceAttr("fivenines_integration.test", "url", planMattermostURLAlt),
			},
			{Config: mattermostConfig("#platform-alerts", planMattermostURLAlt), PlanOnly: true},
		},
	})
}

// The data source's type filter accepts the Mattermost class name, which the
// API's own enum has carried since Mattermost became a channel.
func TestIntegrationPlan_DataSourceFiltersMattermost(t *testing.T) {
	planTest(t, integrationPlanHandler(t))

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: mattermostConfig("#ops-alerts", planMattermostURL) + `
data "fivenines_integrations" "mattermost" {
  type       = "MattermostIntegration"
  depends_on = [fivenines_integration.test]
}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.fivenines_integrations.mattermost", "integrations.#", "1"),
				resource.TestCheckResourceAttr("data.fivenines_integrations.mattermost", "integrations.0.type", "MattermostIntegration"),
				resource.TestCheckResourceAttr("data.fivenines_integrations.mattermost", "integrations.0.name", "#ops-alerts"),
			),
		}},
	})
}

// Every one of these is refused before Terraform asks for an apply, so the API
// is never called: nothing is posted to a channel, and no mailbox gets a code.
func TestIntegrationPlan_RefusedAtPlanTime(t *testing.T) {
	for name, tc := range map[string]struct {
		body    string
		wantErr *regexp.Regexp
	}{
		"email": {
			body:    `type = "email"`,
			wantErr: regexp.MustCompile(`(?s)6-digit\s+code.*fivenines_integrations`),
		},
		"mattermost without name": {
			body:    `type = "mattermost"` + "\n  url = \"" + planMattermostURL + "\"",
			wantErr: regexp.MustCompile(`"mattermost" integrations require "name"`),
		},
		"mattermost without url": {
			body:    `type = "mattermost"` + "\n  name = \"Ops\"",
			wantErr: regexp.MustCompile(`"mattermost" integrations require "url"`),
		},
		"mattermost with the server's address": {
			body:    `type = "mattermost"` + "\n  name = \"Ops\"\n  url = \"https://chat.example.com\"",
			wantErr: regexp.MustCompile(`Not a Mattermost incoming webhook URL`),
		},
		"mattermost with the hook id in the name": {
			body:    `type = "mattermost"` + "\n  name = \"ops abcdefghij0123456789klmnop\"\n  url = \"" + planMattermostURL + "\"",
			wantErr: regexp.MustCompile(`contains the webhook URL's hook id`),
		},
		"mattermost with a secret": {
			body:    `type = "mattermost"` + "\n  name = \"Ops\"\n  url = \"" + planMattermostURL + "\"\n  secret = \"s\"",
			wantErr: regexp.MustCompile(`"mattermost" integrations do not use "secret"`),
		},
		"webhook with a padded name": {
			body:    `type = "webhook"` + "\n  name = \"Ops \"\n  url = \"https://example.com/h\"",
			wantErr: regexp.MustCompile(`starts or ends with whitespace`),
		},
	} {
		t.Run(name, func(t *testing.T) {
			planTest(t, func(w http.ResponseWriter, r *http.Request) {
				t.Errorf("the API must not be called for a config that fails validation: %s %s", r.Method, r.URL.Path)
			})
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config: fmt.Sprintf(providerConfig+`
resource "fivenines_integration" "test" {
  %s
}
`, tc.body),
					ExpectError: tc.wantErr,
				}},
			})
		})
	}
}

// Mattermost's refusal and a server that does not answer fail the apply with
// the API's words and what to do about them, and leave nothing in state.
// Terraform wraps diagnostics, so the patterns match any whitespace between
// words.
func TestIntegrationPlan_MattermostApplyErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		status  int
		message string
		wantErr *regexp.Regexp
	}{
		"refused": {
			status:  http.StatusUnprocessableEntity,
			message: "Mattermost refused the webhook (HTTP 400: Invalid webhook). Check the URL, and that incoming webhooks are enabled on the server.",
			wantErr: regexp.MustCompile(`(?s)Mattermost\s+refused\s+the\s+webhook.*No\s+channel\s+was\s+created`),
		},
		"unreachable": {
			status:  http.StatusBadGateway,
			message: "Could not reach chat.example.com: connection refused. Check the URL: the server must be reachable from the internet.",
			wantErr: regexp.MustCompile(`(?s)Could\s+not\s+reach\s+chat\.example\.com.*not\s+a\s+verdict\s+on\s+the\s+URL`),
		},
		"plan gate": {
			status:  http.StatusForbidden,
			message: "Mattermost alerts are not available on your plan",
			wantErr: regexp.MustCompile(`(?s)not\s+available\s+on\s+your\s+plan.*plan\s+has\s+to\s+include\s+mattermost\s+alerts`),
		},
	} {
		t.Run(name, func(t *testing.T) {
			planTest(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost {
					t.Errorf("unexpected request %s %s: nothing was created", r.Method, r.URL.Path)
				}
				w.WriteHeader(tc.status)
				json.NewEncoder(w).Encode(map[string]string{"error": tc.message})
			})
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config:      mattermostConfig("#ops-alerts", planMattermostURL),
					ExpectError: tc.wantErr,
				}},
			})
		})
	}
}
