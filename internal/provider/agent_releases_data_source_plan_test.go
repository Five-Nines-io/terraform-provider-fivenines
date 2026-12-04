package provider_test

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

// fivenines_agent_releases reads a capped catalogue, not a paginated index, so
// it is one request with at most two parameters. These cases pin what reaches
// the API, how a partial answer reads in state, and the two plan-time refusals:
// a `limit` outside 1..200 (above 200 the server clamps silently, so the answer
// would be shorter than the one asked for) and an empty `since`.

func agentReleasesHandler(gotQuery *atomic.Value) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		gotQuery.Store(r.URL.Query())
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{
			"agent_releases": [
				{"version": "1.18.0", "tag": "v1.18.0", "published_at": "2026-09-13T10:13:05Z",
				 "url": "https://github.com/Five-Nines-io/fivenines_agent/releases/tag/v1.18.0",
				 "notes": "* feat: OpenVPN collector"},
				{"version": "1.17.2", "tag": "v1.17.2", "published_at": "2026-09-01T08:00:00Z",
				 "url": "https://github.com/Five-Nines-io/fivenines_agent/releases/tag/v1.17.2",
				 "notes": null}
			],
			"meta": {"returned_count": 2, "matching_count": 5, "fetched_at": "2026-09-14T09:00:00Z", "stale": false}
		}`))
	}
}

func TestAgentReleasesDataSourcePlan_ReadsTheCappedList(t *testing.T) {
	var gotQuery atomic.Value
	planTest(t, agentReleasesHandler(&gotQuery))

	cfg := providerConfig + `
data "fivenines_agent_releases" "missing" {
  since = "v1.16.0"
  limit = 2
}

output "partial" {
  value = data.fivenines_agent_releases.missing.returned_count < data.fivenines_agent_releases.missing.matching_count
}`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.fivenines_agent_releases.missing", "since", "v1.16.0"),
					resource.TestCheckResourceAttr("data.fivenines_agent_releases.missing", "limit", "2"),
					resource.TestCheckResourceAttr("data.fivenines_agent_releases.missing", "agent_releases.#", "2"),
					resource.TestCheckResourceAttr("data.fivenines_agent_releases.missing", "agent_releases.0.version", "1.18.0"),
					resource.TestCheckResourceAttr("data.fivenines_agent_releases.missing", "agent_releases.0.tag", "v1.18.0"),
					resource.TestCheckResourceAttr("data.fivenines_agent_releases.missing", "agent_releases.0.notes", "* feat: OpenVPN collector"),
					// A release published without notes reads as null, not "".
					resource.TestCheckNoResourceAttr("data.fivenines_agent_releases.missing", "agent_releases.1.notes"),
					resource.TestCheckResourceAttr("data.fivenines_agent_releases.missing", "returned_count", "2"),
					resource.TestCheckResourceAttr("data.fivenines_agent_releases.missing", "matching_count", "5"),
					resource.TestCheckResourceAttr("data.fivenines_agent_releases.missing", "fetched_at", "2026-09-14T09:00:00Z"),
					resource.TestCheckResourceAttr("data.fivenines_agent_releases.missing", "stale", "false"),
					resource.TestCheckOutput("partial", "true"),
					func(*terraform.State) error {
						q, _ := gotQuery.Load().(url.Values)
						if q.Get("since") != "v1.16.0" || q.Get("limit") != "2" || len(q) != 2 {
							return fmt.Errorf("expected exactly since=v1.16.0 and limit=2 on the request, got %v", q)
						}
						return nil
					},
				),
			},
			{Config: cfg, PlanOnly: true},
		},
	})
}

func TestAgentReleasesDataSourcePlan_RejectsLimitOutsideTheServerRange(t *testing.T) {
	var gotQuery atomic.Value
	planTest(t, agentReleasesHandler(&gotQuery))

	for _, limit := range []string{"0", "201"} {
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{{
				Config: providerConfig + `
data "fivenines_agent_releases" "test" {
  limit = ` + limit + `
}`,
				ExpectError: regexp.MustCompile(`(?s)limit.*between 1 and 200`),
			}},
		})
	}
	if gotQuery.Load() != nil {
		t.Error("a refused limit must not reach the API")
	}
}

func TestAgentReleasesDataSourcePlan_RejectsEmptySince(t *testing.T) {
	var gotQuery atomic.Value
	planTest(t, agentReleasesHandler(&gotQuery))

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerConfig + `
data "fivenines_agent_releases" "test" {
  since = ""
}`,
			ExpectError: regexp.MustCompile(`(?s)since.*at least 1`),
		}},
	})
}

// A response without its meta block leaves the four meta attributes null: 0/0
// would read as "nothing matched".
func TestAgentReleasesDataSourcePlan_MissingMetaStaysNull(t *testing.T) {
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"agent_releases": [{"version": "1.18.0", "tag": "v1.18.0",
			"published_at": "2026-09-13T10:13:05Z", "url": "https://example.com/v1.18.0", "notes": null}]}`))
	})

	const ds = "data.fivenines_agent_releases.all"
	cfg := providerConfig + `
data "fivenines_agent_releases" "all" {}`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check:  resource.TestCheckResourceAttr(ds, "agent_releases.#", "1"),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(ds, tfjsonpath.New("returned_count"), knownvalue.Null()),
					statecheck.ExpectKnownValue(ds, tfjsonpath.New("matching_count"), knownvalue.Null()),
					statecheck.ExpectKnownValue(ds, tfjsonpath.New("fetched_at"), knownvalue.Null()),
					statecheck.ExpectKnownValue(ds, tfjsonpath.New("stale"), knownvalue.Null()),
				},
			},
			{Config: cfg, PlanOnly: true},
		},
	})
}
