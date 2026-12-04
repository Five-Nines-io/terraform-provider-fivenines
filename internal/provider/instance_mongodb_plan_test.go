package provider_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// mongodbNormalizingHandler is instanceHandler behind the server's
// HostMongodbSetting#apply_defaults: a blank host or auth source is stored as
// its default, the mechanism is upcased, and a blank username, mechanism or
// TLS file is stored as null. It records every MongoDB key the provider sent,
// so a test can tell an omitted key from a "" one.
func mongodbNormalizingHandler(t *testing.T, sent *[]map[string]interface{}, mu *sync.Mutex) func(http.ResponseWriter, *http.Request) {
	inner := instanceHandler(t)
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost || r.Method == http.MethodPatch {
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatalf("reading body: %v", err)
			}
			var body map[string]map[string]interface{}
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Fatalf("undecodable %s body: %v", r.Method, err)
			}
			inst := body["instance"]
			wire := map[string]interface{}{}
			for key, value := range inst {
				if strings.HasPrefix(key, "mongodb_") || key == "openvpn_enabled" {
					wire[key] = value
				}
			}
			mu.Lock()
			*sent = append(*sent, wire)
			mu.Unlock()

			blankToDefault := map[string]interface{}{"mongodb_host": "127.0.0.1", "mongodb_auth_source": "admin"}
			for key, value := range inst {
				s, isString := value.(string)
				if !isString {
					continue
				}
				s = strings.TrimSpace(s)
				switch key {
				case "mongodb_host", "mongodb_auth_source":
					if s == "" {
						inst[key] = blankToDefault[key]
					} else {
						inst[key] = s
					}
				case "mongodb_auth_mechanism":
					s = strings.ToUpper(s)
					fallthrough
				case "mongodb_username", "mongodb_tls_ca_file", "mongodb_tls_certificate_key_file":
					if s == "" {
						inst[key] = nil
					} else {
						inst[key] = s
					}
				}
			}
			raw, _ = json.Marshal(body)
			r.Body = io.NopCloser(bytes.NewReader(raw))
		}
		inner(w, r)
	}
}

// The MongoDB settings and OpenVPN toggle land, the password pairs with
// mongodb_password_set like the ten credentials before it, an import reads the
// rest back, and "" clears the username, the mechanism and a TLS file: sent on
// the wire, stored as null by the server, kept as "" in state, and planned
// clean afterwards.
func TestInstancePlan_MongoDBSettingsAndPasswordAreStable(t *testing.T) {
	var mu sync.Mutex
	var sent []map[string]interface{}
	planTest(t, mongodbNormalizingHandler(t, &sent, &mu))

	full := providerConfig + `
resource "fivenines_instance" "test" {
  display_name = "db-01"

  mongodb_enabled                        = true
  mongodb_host                           = "/var/run/mongodb/mongod.sock"
  mongodb_port                           = 27018
  mongodb_username                       = "fivenines"
  mongodb_password                       = "s3cret"
  mongodb_auth_source                    = "monitoring"
  mongodb_auth_mechanism                 = "SCRAM-SHA-256"
  mongodb_tls                            = true
  mongodb_tls_ca_file                    = "/etc/ssl/mongodb-ca.pem"
  mongodb_tls_allow_invalid_certificates = false
  openvpn_enabled                        = true
}`
	cleared := providerConfig + `
resource "fivenines_instance" "test" {
  display_name = "db-01"

  mongodb_enabled        = true
  mongodb_host           = "/var/run/mongodb/mongod.sock"
  mongodb_port           = 27018
  mongodb_username       = ""
  mongodb_auth_source    = "monitoring"
  mongodb_auth_mechanism = ""
  mongodb_tls            = true
  mongodb_tls_ca_file    = ""
  openvpn_enabled        = true
}`
	const addr = "fivenines_instance.test"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: full,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "mongodb_enabled", "true"),
					resource.TestCheckResourceAttr(addr, "mongodb_host", "/var/run/mongodb/mongod.sock"),
					resource.TestCheckResourceAttr(addr, "mongodb_port", "27018"),
					resource.TestCheckResourceAttr(addr, "mongodb_username", "fivenines"),
					resource.TestCheckResourceAttr(addr, "mongodb_password", "s3cret"),
					resource.TestCheckResourceAttr(addr, "mongodb_password_set", "true"),
					resource.TestCheckResourceAttr(addr, "mongodb_auth_mechanism", "SCRAM-SHA-256"),
					resource.TestCheckResourceAttr(addr, "mongodb_tls_ca_file", "/etc/ssl/mongodb-ca.pem"),
					resource.TestCheckNoResourceAttr(addr, "mongodb_tls_certificate_key_file"),
					resource.TestCheckResourceAttr(addr, "openvpn_enabled", "true"),
				),
			},
			{Config: full, PlanOnly: true},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateVerify: true,
				// Write-only: an import cannot know the credential.
				ImportStateVerifyIgnore: []string{"mongodb_password"},
			},
			{
				// The password leaves the configuration too: omitted on the
				// wire, so the stored one survives.
				Config: cleared,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "mongodb_username", ""),
					resource.TestCheckResourceAttr(addr, "mongodb_auth_mechanism", ""),
					resource.TestCheckResourceAttr(addr, "mongodb_tls_ca_file", ""),
					resource.TestCheckNoResourceAttr(addr, "mongodb_password"),
					resource.TestCheckResourceAttr(addr, "mongodb_password_set", "true"),
					func(*terraform.State) error {
						mu.Lock()
						defer mu.Unlock()
						last := sent[len(sent)-1]
						for _, key := range []string{"mongodb_username", "mongodb_auth_mechanism", "mongodb_tls_ca_file"} {
							if value, ok := last[key]; !ok || value != "" {
								t.Errorf("%s: expected \"\" on the wire to clear it, got %#v (present: %t)", key, value, ok)
							}
						}
						if _, ok := last["mongodb_password"]; ok {
							t.Error("a password dropped from the configuration must be omitted, not sent")
						}
						return nil
					},
				),
			},
			{Config: cleared, PlanOnly: true},
		},
	})
}

// What the server would rewrite on write (a blank host or auth source, a
// lowercase mechanism, a padded path) or refuse (a .sock host name, X.509
// without TLS) fails the plan, before anything reaches the wire.
func TestInstancePlan_MongoDBRefusesWhatTheServerWouldRewrite(t *testing.T) {
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("the API must not be called for a config that fails validation (%s %s)", r.Method, r.URL.Path)
	})

	cfg := func(settings string) string {
		return providerConfig + `
resource "fivenines_instance" "test" {
  display_name = "db-01"
  ` + settings + `
}`
	}
	steps := []resource.TestStep{}
	for _, tc := range []struct{ settings, want string }{
		{`mongodb_auth_mechanism = "scram-sha-256"`, `value must be one of`},
		{`mongodb_auth_mechanism = "PLAIN"`, `value must be one of`},
		{`mongodb_host = ""`, `stores a blank host as 127.0.0.1`},
		{`mongodb_host = "mongod.sock"`, `Invalid MongoDB Host`},
		{`mongodb_host = "/var/run/mongod"`, `must end in .sock`},
		{`mongodb_host = "fe80::1%eth0"`, `Invalid MongoDB Host`},
		{`mongodb_auth_source = ""`, `stores a blank value as admin`},
		{`mongodb_username = " fivenines"`, `must not start or end with whitespace`},
		{`mongodb_password = " "`, `must contain a non-whitespace character`},
		{`mongodb_port = 70000`, `must be between 1 and 65535`},
		{"mongodb_auth_mechanism = \"MONGODB-X509\"\n  mongodb_tls = false", `MONGODB-X509 Needs TLS`},
		{"mongodb_auth_mechanism = \"MONGODB-X509\"\n  mongodb_tls_certificate_key_file = \"\"", `MONGODB-X509 Needs a Client`},
	} {
		steps = append(steps, resource.TestStep{
			Config:      cfg(tc.settings),
			ExpectError: regexp.MustCompile(tc.want),
		})
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps:                    steps,
	})
}

// The server strips ASCII whitespace only, then reads what is left with Rails'
// `presence`, which counts Unicode spaces as blank (#82). A value of only such
// spaces is stored as the default (host, auth source) or as null (username,
// TLS files) and would read back different from the plan; a password made of
// them is read as "keep the stored one". Each is refused at plan time, the
// error naming the attribute, before anything reaches the wire.
func TestInstancePlan_MongoDBRefusesUnicodeBlankValues(t *testing.T) {
	planTest(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("the API must not be called for a config that fails validation (%s %s)", r.Method, r.URL.Path)
	})

	cfg := func(setting string) string {
		return providerConfig + `
resource "fivenines_instance" "test" {
  display_name = "db-01"
  ` + setting + `
}`
	}
	steps := []resource.TestStep{}
	for _, tc := range []struct{ attribute, value, want string }{
		{"mongodb_host", ` `, `stores a blank host as 127.0.0.1`},
		{"mongodb_auth_source", ` `, `stores a\s+blank value as admin`},
		{"mongodb_auth_source", ` 　`, `stores a\s+blank value as admin`},
		{"mongodb_username", ` `, `stores a value of only\s+whitespace`},
		{"mongodb_tls_ca_file", `　`, `stores a value of only\s+whitespace`},
		{"mongodb_tls_certificate_key_file", `\u0085`, `stores a value of only\s+whitespace`},
		{"mongodb_password", ` `, `must contain a non-whitespace character`},
	} {
		steps = append(steps, resource.TestStep{
			Config: cfg(tc.attribute + ` = "` + tc.value + `"`),
			// The source line Terraform quotes above the detail is the one
			// that sets the attribute.
			ExpectError: regexp.MustCompile(`(?s)\d+:\s+` + tc.attribute + ` = ".*` + tc.want),
		})
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps:                    steps,
	})
}
