package resources

import (
	"context"
	"strings"
	"testing"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// The host rules mirror HostMongodbSetting#address_format, which mirrors the
// agent's own validators. Each row is a value the server stores as written
// (accepted) or refuses or rewrites (rejected).
func TestMongodbHostProblem(t *testing.T) {
	accepted := []string{
		"127.0.0.1", "localhost", "db1.internal", "db1.internal.", "mongo_1", "my-db",
		"::1", "[::1]", "2001:db8::10", "[2001:db8::10]", "::ffff:10.0.0.1",
		"/var/run/mongodb/mongod.sock", "/tmp/mongodb-27017.sock",
		"/" + strings.Repeat("a", 101) + ".sock", // exactly 107 bytes
		strings.Repeat("a", 63) + "." + strings.Repeat("b", 63),
	}
	rejected := map[string]string{
		"":                                       "blank is stored as 127.0.0.1",
		" 127.0.0.1":                             "stripped by the server",
		"localhost ":                             "stripped by the server",
		"mongod.sock":                            "a host name ending in .sock reads as a socket",
		"DB.SOCK":                                "the .sock rule is case-insensitive",
		"/var/run/mongod":                        "a socket path must end in .sock",
		"/" + strings.Repeat("a", 102) + ".sock": "108 bytes, over the socket limit",
		"/tmp/mon\tgo.sock":                      "a control character",
		"fe80::1%eth0":                           "a scoped IPv6 address",
		"10.0.0.0/24":                            "a CIDR",
		"[127.0.0.1":                             "an unbalanced bracket",
		"db..internal":                           "an empty label",
		"-db":                                    "a label starting with a hyphen",
		strings.Repeat("a", 64):                  "a label over 63 characters",
		"db1:27017":                              "the port goes in mongodb_port",
		"mongodb://db1":                          "a URI is not a host",
	}
	for _, value := range accepted {
		if problem := mongodbHostProblem(value); problem != "" {
			t.Errorf("%q: expected the server to store it as written, got %q", value, problem)
		}
	}
	for value, why := range rejected {
		if mongodbHostProblem(value) == "" {
			t.Errorf("%q must be refused at plan time (%s)", value, why)
		}
	}

	long := strings.Repeat("a.", 126) + "ab" // 254 characters
	if mongodbHostProblem(long) == "" {
		t.Errorf("a host name over 253 characters must be refused")
	}
}

func mongodbAttrAccepts(t *testing.T, a rschema.StringAttribute, value string) bool {
	t.Helper()
	resp := &validator.StringResponse{}
	for _, v := range a.Validators {
		v.ValidateString(context.Background(), validator.StringRequest{
			Path:        path.Root("attr"),
			ConfigValue: types.StringValue(value),
		}, resp)
	}
	return !resp.Diagnostics.HasError()
}

// What the server normalizes on write must be refused at plan time, or the
// apply reads back something other than the plan: the auth mechanism is
// upcased, the auth source and the host default when blank, every string is
// stripped. What it stores as null when blank ("") is allowed: that is how a
// configuration clears it.
func TestInstanceSchema_MongoDBNormalizationIsRefusedAtPlan(t *testing.T) {
	s := instanceSchemaForTest(t)
	attr := func(name string) rschema.StringAttribute {
		a, ok := s.Attributes[name].(rschema.StringAttribute)
		if !ok {
			t.Fatalf("%s: expected a StringAttribute, got %T", name, s.Attributes[name])
		}
		if !a.Optional || !a.Computed {
			t.Errorf("%s must be Optional+Computed, following the server's stored value", name)
		}
		return a
	}

	for _, tc := range []struct {
		name     string
		accepted []string
		rejected []string
	}{
		{"mongodb_auth_mechanism", []string{"", "SCRAM-SHA-256", "SCRAM-SHA-1", "MONGODB-X509"},
			[]string{"scram-sha-256", "PLAIN", "GSSAPI", " SCRAM-SHA-1"}},
		// A value of only Unicode spaces survives the server's ASCII strip
		// and then reads as blank to its `presence` (#82): stored as the
		// default or as null, so refused like "". A Unicode space beside
		// anything else is not blank and is stored as written.
		{"mongodb_auth_source", []string{"admin", "monitoring", "\u00a0admin"},
			[]string{"", " admin", "admin\n", "\u00a0", "\u2028\u3000"}},
		{"mongodb_host", []string{"127.0.0.1", "/run/mongod.sock"}, []string{"", " db1", "\u00a0"}},
		{"mongodb_username", []string{"", "fivenines", "five\u00a0nines"},
			[]string{" fivenines", "fivenines\t", "\u00a0", "\u0085"}},
		{"mongodb_tls_ca_file", []string{"", "/etc/ssl/ca.pem"}, []string{"/etc/ssl/ca.pem ", "\u00a0\u00a0"}},
		{"mongodb_tls_certificate_key_file", []string{"", "/etc/ssl/client.pem"},
			[]string{" /etc/ssl/client.pem", "\u2028"}},
	} {
		a := attr(tc.name)
		for _, v := range tc.accepted {
			if !mongodbAttrAccepts(t, a, v) {
				t.Errorf("%s: %q must be accepted", tc.name, v)
			}
		}
		for _, v := range tc.rejected {
			if mongodbAttrAccepts(t, a, v) {
				t.Errorf("%s: %q must be refused at plan time", tc.name, v)
			}
		}
	}

	for _, name := range []string{"mongodb_enabled", "mongodb_tls", "mongodb_tls_allow_invalid_certificates", "openvpn_enabled"} {
		b, ok := s.Attributes[name].(rschema.BoolAttribute)
		if !ok || !b.Optional || !b.Computed || b.Default != nil {
			t.Errorf("%s must be an Optional+Computed bool with no provider default", name)
		}
	}
	if p, ok := s.Attributes["mongodb_port"].(rschema.Int64Attribute); !ok || !p.Optional || !p.Computed || len(p.Validators) == 0 {
		t.Error("mongodb_port must be an Optional+Computed, range-checked port")
	}
}

// A read keeps whichever empty the configuration holds when the server reports
// null, so `mongodb_username = ""` (the way to clear it) plans clean, and
// reports a real value set out of band.
func TestMapInstanceToState_MongoDBClearedStringsKeepTheConfiguredEmpty(t *testing.T) {
	stored := "fivenines"
	state := &instanceModel{
		ServiceIDs:                   types.SetNull(types.StringType),
		MongoDBUsername:              types.StringValue(""),
		MongoDBAuthMechanism:         types.StringValue(""),
		MongoDBTLSCAFile:             types.StringNull(),
		MongoDBTLSCertificateKeyFile: types.StringValue(""),
	}
	mapInstanceToState(&client.Instance{}, state)
	for name, got := range map[string]types.String{
		"mongodb_username":                 state.MongoDBUsername,
		"mongodb_auth_mechanism":           state.MongoDBAuthMechanism,
		"mongodb_tls_certificate_key_file": state.MongoDBTLSCertificateKeyFile,
	} {
		if got.IsNull() || got.ValueString() != "" {
			t.Errorf("%s: a configured \"\" must survive a null read, got %v", name, got)
		}
	}
	if !state.MongoDBTLSCAFile.IsNull() {
		t.Errorf("an unset attribute must stay null, got %v", state.MongoDBTLSCAFile)
	}

	unknown := &instanceModel{
		ServiceIDs:       types.SetNull(types.StringType),
		MongoDBTLSCAFile: types.StringUnknown(),
	}
	mapInstanceToState(&client.Instance{}, unknown)
	if !unknown.MongoDBTLSCAFile.IsNull() {
		t.Errorf("an unknown planned value must resolve to null, got %v", unknown.MongoDBTLSCAFile)
	}

	mapInstanceToState(&client.Instance{MongoDBUsername: &stored}, state)
	if state.MongoDBUsername.ValueString() != stored {
		t.Errorf("a username set in the dashboard must reach state, got %v", state.MongoDBUsername)
	}
}

func validateInstanceConfig(t *testing.T, values map[string]tftypes.Value) resource.ValidateConfigResponse {
	t.Helper()
	ctx := context.Background()
	s := instanceSchemaForTest(t)
	objectType := s.Type().TerraformType(ctx).(tftypes.Object)
	all := make(map[string]tftypes.Value, len(objectType.AttributeTypes))
	for name, typ := range objectType.AttributeTypes {
		if v, ok := values[name]; ok {
			all[name] = v
			continue
		}
		all[name] = tftypes.NewValue(typ, nil)
	}
	req := resource.ValidateConfigRequest{
		Config: tfsdk.Config{Schema: s, Raw: tftypes.NewValue(objectType, all)},
	}
	var resp resource.ValidateConfigResponse
	NewInstanceResource().(*instanceResource).ValidateConfig(ctx, req, &resp)
	return resp
}

// HostMongodbSetting#x509_needs_tls: MONGODB-X509 needs TLS on and a client
// certificate. A contradiction the configuration itself spells out fails the
// plan; a value left unset is the instance's to decide, so the API judges it.
func TestInstanceValidateConfig_X509Pairing(t *testing.T) {
	x509 := tftypes.NewValue(tftypes.String, "MONGODB-X509")
	for name, tc := range map[string]struct {
		values  map[string]tftypes.Value
		wantErr []string
	}{
		"x509 with tls off": {
			values:  map[string]tftypes.Value{"mongodb_auth_mechanism": x509, "mongodb_tls": tftypes.NewValue(tftypes.Bool, false)},
			wantErr: []string{"mongodb_tls"},
		},
		"x509 with a cleared certificate": {
			values: map[string]tftypes.Value{
				"mongodb_auth_mechanism":           x509,
				"mongodb_tls":                      tftypes.NewValue(tftypes.Bool, true),
				"mongodb_tls_certificate_key_file": tftypes.NewValue(tftypes.String, ""),
			},
			wantErr: []string{"mongodb_tls_certificate_key_file"},
		},
		"x509 complete": {
			values: map[string]tftypes.Value{
				"mongodb_auth_mechanism":           x509,
				"mongodb_tls":                      tftypes.NewValue(tftypes.Bool, true),
				"mongodb_tls_certificate_key_file": tftypes.NewValue(tftypes.String, "/etc/ssl/client.pem"),
			},
		},
		"x509 with the rest unset": {
			values: map[string]tftypes.Value{"mongodb_auth_mechanism": x509},
		},
		"x509 with an unknown tls": {
			values: map[string]tftypes.Value{"mongodb_auth_mechanism": x509, "mongodb_tls": tftypes.NewValue(tftypes.Bool, tftypes.UnknownValue)},
		},
		"scram with tls off": {
			values: map[string]tftypes.Value{
				"mongodb_auth_mechanism": tftypes.NewValue(tftypes.String, "SCRAM-SHA-256"),
				"mongodb_tls":            tftypes.NewValue(tftypes.Bool, false),
			},
		},
	} {
		resp := validateInstanceConfig(t, tc.values)
		var got []string
		for _, d := range resp.Diagnostics.Errors() {
			if withPath, ok := d.(interface{ Path() path.Path }); ok {
				got = append(got, withPath.Path().String())
			}
		}
		if strings.Join(got, ",") != strings.Join(tc.wantErr, ",") {
			t.Errorf("%s: expected errors on %v, got %v (%v)", name, tc.wantErr, got, resp.Diagnostics)
		}
	}
}
