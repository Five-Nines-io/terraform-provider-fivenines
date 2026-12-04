package provider_test

import (
	"net/http"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// The single-item data sources append their identifier to the show path, so
// an empty one reads GET /api/v1/<kind>/, the INDEX route, whose answer has no
// single-item key and decodes into an empty object (#82). It is refused at
// plan time, before anything reaches the wire.
var singleItemDataSources = []struct{ dataSource, argument string }{
	{"fivenines_mongodb_deployment", "id"},
	{"fivenines_ceph_cluster", "fsid"},
	{"fivenines_proxmox_cluster", "id"},
}

func TestSingleItemDataSourcesPlan_RefuseAnEmptyID(t *testing.T) {
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("the API must not be called for a config that fails validation (%s %s)", r.Method, r.URL.Path)
	})

	steps := []resource.TestStep{}
	for _, ds := range singleItemDataSources {
		steps = append(steps, resource.TestStep{
			Config: providerConfig + `
data "` + ds.dataSource + `" "test" {
  ` + ds.argument + ` = ""
}`,
			ExpectError: regexp.MustCompile(`(?s)data\.` + ds.dataSource + `\.test.*Attribute ` + ds.argument +
				` string length must be at least 1, got: 0`),
		})
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps:                    steps,
	})
}

// An identifier taken from another resource is unknown until that resource is
// created, and the validator skips an unknown value: the plan defers the read
// to the apply instead of refusing it. terraform_data's id is generated at
// apply, so it is a genuine unknown here (its `output` over a literal input
// would be known at plan and test nothing).
func TestSingleItemDataSourcesPlan_UnknownIDIsNotRefused(t *testing.T) {
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("a read deferred to the apply must not reach the API during the plan (%s %s)", r.Method, r.URL.Path)
	})

	steps := []resource.TestStep{}
	for _, ds := range singleItemDataSources {
		steps = append(steps, resource.TestStep{
			Config: providerConfig + `
resource "terraform_data" "source" {}

data "` + ds.dataSource + `" "test" {
  ` + ds.argument + ` = terraform_data.source.id
}`,
			PlanOnly:           true,
			ExpectNonEmptyPlan: true,
		})
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps:                    steps,
	})
}
