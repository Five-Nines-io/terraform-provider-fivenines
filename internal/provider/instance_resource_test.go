package provider_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func testAccCheckInstanceDestroyed() resource.TestCheckFunc {
	return checkDestroyed("fivenines_instance", func(ctx context.Context, id string) error {
		_, _, err := testAccClient().GetInstance(ctx, id)
		return err
	})
}

func testAccInstanceConfig(displayName string, maintenance bool) string {
	return fmt.Sprintf(providerConfig+`
resource "fivenines_instance" "test" {
  display_name     = %[1]q
  maintenance_mode = %[2]t
}
`, displayName, maintenance)
}

// The writable host-settings surface against the real API: configured
// settings and a credential land and read back, the credential drops without
// wiping the stored value, and no write carries the read-only host_group_id
// (the API answers 422 deprecated_parameter to one that does). The PlanOnly steps are the live half of what the plan tests assert
// against a fake — no setting may plan a permanent diff.
func TestAccInstance_settings(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-instance")

	full := fmt.Sprintf(providerConfig+`
resource "fivenines_instance" "test" {
  display_name   = %[1]q
  description    = "managed by terraform"
  cluster_name   = "tf-acc"
  docker_enabled = true
  redis_enabled  = true
  redis_port     = 6390
  redis_password = "s3cret"

  mongodb_enabled        = true
  mongodb_host           = "/var/run/mongodb/mongod.sock"
  mongodb_port           = 27018
  mongodb_username       = "tf-acc"
  mongodb_password       = "s3cret"
  mongodb_auth_mechanism = "SCRAM-SHA-256"
  mongodb_tls            = true
  mongodb_tls_ca_file    = "/etc/ssl/mongodb-ca.pem"
  openvpn_enabled        = true
}
`, name)

	// The credentials are gone; docker_enabled and the MongoDB address are no
	// longer managed. On the wire: redis_enabled and mongodb_enabled flip, the
	// MongoDB username and mechanism are cleared with "" (the server stores
	// null), and the rest is simply omitted.
	trimmed := fmt.Sprintf(providerConfig+`
resource "fivenines_instance" "test" {
  display_name  = %[1]q
  description   = "managed by terraform"
  cluster_name  = "tf-acc"
  redis_enabled = false

  mongodb_enabled        = false
  mongodb_username       = ""
  mongodb_auth_mechanism = ""
}
`, name)

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckInstanceDestroyed(),
		Steps: []resource.TestStep{
			{
				Config: full,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_instance.test", "description", "managed by terraform"),
					resource.TestCheckResourceAttr("fivenines_instance.test", "cluster_name", "tf-acc"),
					resource.TestCheckResourceAttr("fivenines_instance.test", "docker_enabled", "true"),
					resource.TestCheckResourceAttr("fivenines_instance.test", "redis_port", "6390"),
					resource.TestCheckResourceAttr("fivenines_instance.test", "redis_password_set", "true"),
					resource.TestCheckResourceAttr("fivenines_instance.test", "mysql_password_set", "false"),
					resource.TestCheckResourceAttr("fivenines_instance.test", "mongodb_enabled", "true"),
					resource.TestCheckResourceAttr("fivenines_instance.test", "mongodb_host", "/var/run/mongodb/mongod.sock"),
					resource.TestCheckResourceAttr("fivenines_instance.test", "mongodb_port", "27018"),
					resource.TestCheckResourceAttr("fivenines_instance.test", "mongodb_username", "tf-acc"),
					resource.TestCheckResourceAttr("fivenines_instance.test", "mongodb_auth_source", "admin"),
					resource.TestCheckResourceAttr("fivenines_instance.test", "mongodb_auth_mechanism", "SCRAM-SHA-256"),
					resource.TestCheckResourceAttr("fivenines_instance.test", "mongodb_tls", "true"),
					resource.TestCheckResourceAttr("fivenines_instance.test", "mongodb_tls_ca_file", "/etc/ssl/mongodb-ca.pem"),
					resource.TestCheckResourceAttr("fivenines_instance.test", "mongodb_password_set", "true"),
					resource.TestCheckResourceAttr("fivenines_instance.test", "openvpn_enabled", "true"),
				),
			},
			{Config: full, PlanOnly: true},
			{
				ResourceName:      "fivenines_instance.test",
				ImportState:       true,
				ImportStateVerify: true,
				// Write-only: an import cannot know the credentials.
				ImportStateVerifyIgnore: []string{"redis_password", "mongodb_password"},
			},
			{
				Config: trimmed,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_instance.test", "redis_enabled", "false"),
					// Dropped from the configuration, kept by the server: the
					// credential survives as blank-means-keep promises, and an
					// unmanaged toggle keeps its last value.
					resource.TestCheckNoResourceAttr("fivenines_instance.test", "redis_password"),
					resource.TestCheckResourceAttr("fivenines_instance.test", "redis_password_set", "true"),
					resource.TestCheckResourceAttr("fivenines_instance.test", "docker_enabled", "true"),
					resource.TestCheckResourceAttr("fivenines_instance.test", "mongodb_enabled", "false"),
					resource.TestCheckResourceAttr("fivenines_instance.test", "mongodb_username", ""),
					resource.TestCheckResourceAttr("fivenines_instance.test", "mongodb_auth_mechanism", ""),
					resource.TestCheckNoResourceAttr("fivenines_instance.test", "mongodb_password"),
					resource.TestCheckResourceAttr("fivenines_instance.test", "mongodb_password_set", "true"),
					resource.TestCheckResourceAttr("fivenines_instance.test", "mongodb_host", "/var/run/mongodb/mongod.sock"),
					resource.TestCheckResourceAttr("fivenines_instance.test", "openvpn_enabled", "true"),
				),
			},
			{Config: trimmed, PlanOnly: true},
		},
	})
}

func TestAccInstance_lifecycle(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-instance")

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		// The instance DELETE is a 202: this fails if the provider stops
		// waiting for the asynchronous teardown.
		CheckDestroy: testAccCheckInstanceDestroyed(),
		Steps: []resource.TestStep{
			{
				Config: testAccInstanceConfig(name, false),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_instance.test", "display_name", name),
					resource.TestCheckResourceAttr("fivenines_instance.test", "enabled", "true"),
					resource.TestCheckResourceAttr("fivenines_instance.test", "maintenance_mode", "false"),
					resource.TestCheckResourceAttrSet("fivenines_instance.test", "id"),
					resource.TestCheckResourceAttrSet("fivenines_instance.test", "created_at"),
					// A host that has never reported stays null here. Mapping
					// the API's null to "" made every plan drift.
					resource.TestCheckNoResourceAttr("fivenines_instance.test", "last_sync_at"),
				),
			},
			{
				ResourceName:      "fivenines_instance.test",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config: testAccInstanceConfig(name+"-renamed", true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fivenines_instance.test", "display_name", name+"-renamed"),
					resource.TestCheckResourceAttr("fivenines_instance.test", "maintenance_mode", "true"),
				),
			},
		},
	})
}

// The #68 data sources against the live API, over what a fresh instance and
// the empty CI organisation hold: the OpenVPN inventories of an instance with
// the toggle on (no agent, so no rows, and the collector block says the
// operator asked for it), and the organisation's MongoDB deployments. The
// PlanOnly step proves a data source reads the same way twice.
func TestAccInstance_mongodbAndOpenvpnDataSources(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-instance")

	config := fmt.Sprintf(providerConfig+`
resource "fivenines_instance" "test" {
  display_name    = %[1]q
  openvpn_enabled = true
}

data "fivenines_openvpn_instances" "test" {
  instance_id = fivenines_instance.test.id
  reachable   = false
}

data "fivenines_openvpn_clients" "test" {
  instance_id = fivenines_instance.test.id
  connected   = true
}

data "fivenines_mongodb_deployments" "test" {
  kind  = "replica_set"
  stale = false
}
`, name)

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckInstanceDestroyed(),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.fivenines_openvpn_instances.test", "openvpn_instances.#", "0"),
					resource.TestCheckResourceAttr("data.fivenines_openvpn_instances.test", "collector.enabled", "true"),
					resource.TestCheckResourceAttr("data.fivenines_openvpn_clients.test", "openvpn_clients.#", "0"),
					resource.TestCheckResourceAttr("data.fivenines_openvpn_clients.test", "connected", "true"),
					resource.TestCheckResourceAttrSet("data.fivenines_mongodb_deployments.test", "mongodb_deployments.#"),
				),
			},
			{Config: config, PlanOnly: true},
		},
	})
}
