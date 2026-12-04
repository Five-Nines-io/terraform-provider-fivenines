package resources

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// These drive ModifyPlan directly, for the cases a real plan cannot reach
// cheaply: an unknown trigger or secret, and the per-secret table of the
// network device. The plan tests in internal/provider prove the refusal
// reaches a real `terraform plan`.

func resourceSchemaForTest(t *testing.T, r resource.Resource) rschema.Schema {
	t.Helper()
	resp := &resource.SchemaResponse{}
	r.Schema(context.Background(), resource.SchemaRequest{}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema returned diagnostics: %v", resp.Diagnostics)
	}
	return resp.Schema
}

// modifyPlan runs r.ModifyPlan for an update from state to plan, with config
// the configuration behind the plan. A nil state is a create.
func modifyPlan(t *testing.T, r resource.ResourceWithModifyPlan, plan, state, config interface{}) diag.Diagnostics {
	t.Helper()
	s := resourceSchemaForTest(t, r)
	p := seededState(t, s, plan)
	c := seededState(t, s, config)
	st := emptyState(t, s)
	if state != nil {
		st = seededState(t, s, state)
	}
	resp := &resource.ModifyPlanResponse{Plan: tfsdk.Plan{Schema: s, Raw: p.Raw}}
	r.ModifyPlan(context.Background(), resource.ModifyPlanRequest{
		Plan:   tfsdk.Plan{Schema: s, Raw: p.Raw},
		State:  st,
		Config: tfsdk.Config{Schema: s, Raw: c.Raw},
	}, resp)
	return resp.Diagnostics
}

func storedBroker() mqttBrokerModel {
	return mqttBrokerModel{
		ID: types.StringValue("broker-uuid"), Name: types.StringValue("floor"),
		Host: types.StringValue("mqtt.internal"), Port: types.Int64Value(1883), TLS: types.BoolValue(false),
		Username: types.StringValue("factory"), Password: types.StringValue("s3cret-value"),
		UsernameSet: types.BoolValue(true), PasswordSet: types.BoolValue(true),
	}
}

// brokerConfig is the configuration behind a broker plan: the same model
// with the Computed-only attributes null, as Terraform hands it over.
func brokerConfig(m mqttBrokerModel) mqttBrokerModel {
	m.ID, m.UsernameSet, m.PasswordSet = types.StringNull(), types.BoolNull(), types.BoolNull()
	return m
}

func TestMQTTBrokerModifyPlan_CredentialReentry(t *testing.T) {
	r := &mqttBrokerResource{}
	state := storedBroker()

	cases := []struct {
		name   string
		edit   func(*mqttBrokerModel)
		stored func(*mqttBrokerModel)
		want   []string // substrings of the refusal; nil means no refusal
	}{
		{name: "rename, credentials dropped", edit: func(m *mqttBrokerModel) {
			m.Name = types.StringValue("renamed")
			m.Username, m.Password = types.StringNull(), types.StringNull()
		}},
		{name: "port moved, credentials kept", edit: func(m *mqttBrokerModel) {
			m.Port = types.Int64Value(8883)
		}},
		{name: "port moved, credentials dropped", edit: func(m *mqttBrokerModel) {
			m.Port = types.Int64Value(8883)
			m.Username, m.Password = types.StringNull(), types.StringNull()
		}, want: []string{"changes `port`,", "no longer sets `username` and `password`", "`host`, `port` or `tls`", "neither Terraform nor the dashboard"}},
		{name: "host and tls moved, password dropped", edit: func(m *mqttBrokerModel) {
			m.Host = types.StringValue("mqtt2.internal")
			m.TLS = types.BoolValue(true)
			m.Password = types.StringNull()
		}, want: []string{"changes `host` and `tls`,", "no longer sets `password`,"}},
		{name: "port moved, username dropped but never stored", edit: func(m *mqttBrokerModel) {
			m.Port = types.Int64Value(8883)
			m.Username = types.StringNull()
		}, stored: func(m *mqttBrokerModel) {
			m.Username, m.UsernameSet = types.StringNull(), types.BoolValue(false)
		}},
		{name: "unknown port, credentials dropped", edit: func(m *mqttBrokerModel) {
			m.Port = types.Int64Unknown()
			m.Username, m.Password = types.StringNull(), types.StringNull()
		}},
		{name: "unknown host, credentials dropped", edit: func(m *mqttBrokerModel) {
			m.Host = types.StringUnknown()
			m.Username, m.Password = types.StringNull(), types.StringNull()
		}},
		{name: "port moved, credentials unknown", edit: func(m *mqttBrokerModel) {
			m.Port = types.Int64Value(8883)
			m.Username, m.Password = types.StringUnknown(), types.StringUnknown()
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prior := state
			if tc.stored != nil {
				tc.stored(&prior)
			}
			plan := prior
			tc.edit(&plan)
			diags := modifyPlan(t, r, plan, prior, brokerConfig(plan))
			assertReentryRefusal(t, diags, tc.want)
		})
	}

	t.Run("create", func(t *testing.T) {
		plan := state
		plan.Username, plan.Password = types.StringNull(), types.StringNull()
		if diags := modifyPlan(t, r, plan, nil, brokerConfig(plan)); diags.HasError() {
			t.Fatalf("a create has nothing stored: %v", diags)
		}
	})
}

func storedV2CDevice() networkDeviceModel {
	return networkDeviceModel{
		ID: types.StringValue("device-uuid"), Name: types.StringValue("core"),
		IPAddress: types.StringValue("sw1.lan"), SNMPVersion: types.StringValue("v2c"),
		SNMPCommunity: types.StringValue("community-value"), SNMPSecurityLevel: types.StringValue("no_auth_no_priv"),
	}
}

func storedV3Device() networkDeviceModel {
	return networkDeviceModel{
		ID: types.StringValue("device-uuid"), Name: types.StringValue("core"),
		IPAddress: types.StringValue("10.0.0.2"), SNMPVersion: types.StringValue("v3"),
		SNMPUsername: types.StringValue("monitor"), SNMPSecurityLevel: types.StringValue("auth_priv"),
		SNMPAuthPassword: types.StringValue("auth-value"), SNMPPrivPassword: types.StringValue("priv-value"),
	}
}

func deviceConfig(m networkDeviceModel) networkDeviceModel {
	m.ID = types.StringNull()
	return m
}

func TestNetworkDeviceModifyPlan_CredentialReentry(t *testing.T) {
	r := &networkDeviceResource{}

	cases := []struct {
		name  string
		prior networkDeviceModel
		edit  func(*networkDeviceModel)
		want  []string
	}{
		{name: "v2c: rename, community dropped", prior: storedV2CDevice(), edit: func(m *networkDeviceModel) {
			m.Name = types.StringValue("renamed")
			m.SNMPCommunity = types.StringNull()
		}},
		{name: "v2c: address moved, community kept", prior: storedV2CDevice(), edit: func(m *networkDeviceModel) {
			m.IPAddress = types.StringValue("sw2.lan")
		}},
		{name: "v2c: address moved, community dropped", prior: storedV2CDevice(), edit: func(m *networkDeviceModel) {
			m.IPAddress = types.StringValue("sw2.lan")
			m.SNMPCommunity = types.StringNull()
		}, want: []string{"changes `ip_address`,", "no longer sets `snmp_community`,", "`ip_address` or `snmp_version` must"}},
		{name: "v2c: new spelling of the address, community dropped", prior: storedV2CDevice(), edit: func(m *networkDeviceModel) {
			m.IPAddress = types.StringValue(" SW1.LAN:161 ")
			m.SNMPCommunity = types.StringNull()
		}},
		{name: "v2c: level changed, community dropped", prior: storedV2CDevice(), edit: func(m *networkDeviceModel) {
			// v2c presents no level: the server reads this as no change.
			m.SNMPSecurityLevel = types.StringValue("auth_priv")
			m.SNMPCommunity = types.StringNull()
		}},
		{name: "v2c: address moved, community never held", prior: func() networkDeviceModel {
			m := storedV2CDevice()
			m.SNMPCommunity = types.StringValue("")
			return m
		}(), edit: func(m *networkDeviceModel) {
			m.IPAddress = types.StringValue("sw2.lan")
			m.SNMPCommunity = types.StringNull()
		}},
		{name: "v2c: address moved, stored community whitespace only", prior: func() networkDeviceModel {
			// The server reads a blank stored value as nothing stored.
			m := storedV2CDevice()
			m.SNMPCommunity = types.StringValue("\t ")
			return m
		}(), edit: func(m *networkDeviceModel) {
			m.IPAddress = types.StringValue("sw2.lan")
			m.SNMPCommunity = types.StringNull()
		}},
		{name: "v2c to v3, community dropped", prior: storedV2CDevice(), edit: func(m *networkDeviceModel) {
			// The community is not in use on v3, so it is not asked for.
			m.SNMPVersion = types.StringValue("v3")
			m.SNMPUsername = types.StringValue("monitor")
			m.SNMPSecurityLevel = types.StringValue("auth_priv")
			m.SNMPAuthPassword, m.SNMPPrivPassword = types.StringValue("auth-value"), types.StringValue("priv-value")
			m.SNMPCommunity = types.StringNull()
		}},
		{name: "v2c: unknown address, community dropped", prior: storedV2CDevice(), edit: func(m *networkDeviceModel) {
			m.IPAddress = types.StringUnknown()
			m.SNMPCommunity = types.StringNull()
		}},
		{name: "v2c: address moved, community unknown", prior: storedV2CDevice(), edit: func(m *networkDeviceModel) {
			m.IPAddress = types.StringValue("sw2.lan")
			m.SNMPCommunity = types.StringUnknown()
		}},
		{name: "unknown version, address moved, community dropped", prior: storedV2CDevice(), edit: func(m *networkDeviceModel) {
			m.SNMPVersion = types.StringUnknown()
			m.IPAddress = types.StringValue("sw2.lan")
			m.SNMPCommunity = types.StringNull()
		}},
		{name: "v3 to v2c, community held from before, dropped", prior: func() networkDeviceModel {
			m := storedV3Device()
			m.SNMPCommunity = types.StringValue("community-value")
			return m
		}(), edit: func(m *networkDeviceModel) {
			m.SNMPVersion = types.StringValue("v2c")
			m.SNMPSecurityLevel = types.StringValue("no_auth_no_priv")
			m.SNMPCommunity = types.StringNull()
		}, want: []string{"changes `snmp_version`,", "no longer sets `snmp_community`,"}},
		{name: "v3: level lowered to auth_no_priv, both passwords dropped", prior: storedV3Device(), edit: func(m *networkDeviceModel) {
			m.SNMPSecurityLevel = types.StringValue("auth_no_priv")
			m.SNMPAuthPassword, m.SNMPPrivPassword = types.StringNull(), types.StringNull()
		}, want: []string{"changes `snmp_security_level`,", "no longer sets `snmp_auth_password`,",
			"`ip_address`, `snmp_version` or `snmp_security_level` must"}},
		{name: "v3: address moved, both passwords dropped", prior: storedV3Device(), edit: func(m *networkDeviceModel) {
			m.IPAddress = types.StringValue("10.0.0.3")
			m.SNMPAuthPassword, m.SNMPPrivPassword = types.StringNull(), types.StringNull()
		}, want: []string{"changes `ip_address`,", "no longer sets `snmp_auth_password` and `snmp_priv_password`,"}},
		{name: "v3: address moved, priv password dropped", prior: storedV3Device(), edit: func(m *networkDeviceModel) {
			m.IPAddress = types.StringValue("10.0.0.3")
			m.SNMPPrivPassword = types.StringNull()
		}, want: []string{"no longer sets `snmp_priv_password`,"}},
		{name: "v3: level lowered to no_auth_no_priv, both passwords dropped", prior: storedV3Device(), edit: func(m *networkDeviceModel) {
			m.SNMPSecurityLevel = types.StringValue("no_auth_no_priv")
			m.SNMPAuthPassword, m.SNMPPrivPassword = types.StringNull(), types.StringNull()
		}},
		{name: "v3: rename, both passwords dropped", prior: storedV3Device(), edit: func(m *networkDeviceModel) {
			m.Name = types.StringValue("renamed")
			m.SNMPAuthPassword, m.SNMPPrivPassword = types.StringNull(), types.StringNull()
		}},
		{name: "v3: unknown level, address moved, passwords dropped", prior: storedV3Device(), edit: func(m *networkDeviceModel) {
			m.SNMPSecurityLevel = types.StringUnknown()
			m.IPAddress = types.StringValue("10.0.0.3")
			m.SNMPAuthPassword, m.SNMPPrivPassword = types.StringNull(), types.StringNull()
		}},
		{name: "v3: IPv6 respelled, passwords dropped", prior: func() networkDeviceModel {
			m := storedV3Device()
			m.IPAddress = types.StringValue("2001:db8::1")
			return m
		}(), edit: func(m *networkDeviceModel) {
			m.IPAddress = types.StringValue("[2001:DB8:0:0:0:0:0:1]:161")
			m.SNMPAuthPassword, m.SNMPPrivPassword = types.StringNull(), types.StringNull()
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan := tc.prior
			tc.edit(&plan)
			diags := modifyPlan(t, r, plan, tc.prior, deviceConfig(plan))
			assertReentryRefusal(t, diags, tc.want)
		})
	}
}

// assertReentryRefusal checks for exactly one refusal holding every want
// substring, or for none when want is nil. The refusal must never carry a
// secret's value.
func assertReentryRefusal(t *testing.T, diags diag.Diagnostics, want []string) {
	t.Helper()
	if want == nil {
		if diags.HasError() {
			t.Fatalf("expected no refusal, got %v", diags)
		}
		return
	}
	if diags.ErrorsCount() != 1 {
		t.Fatalf("expected one refusal, got %v", diags)
	}
	d := diags.Errors()[0]
	if d.Summary() != credentialReentrySummary {
		t.Errorf("summary = %q", d.Summary())
	}
	for _, w := range want {
		if !strings.Contains(d.Detail(), w) {
			t.Errorf("detail lacks %q:\n%s", w, d.Detail())
		}
	}
	for _, secret := range []string{"factory", "s3cret-value", "community-value", "auth-value", "priv-value"} {
		if strings.Contains(d.Detail(), secret) {
			t.Errorf("detail echoes a secret value %q:\n%s", secret, d.Detail())
		}
	}
}

func TestCanonicalPollAddress(t *testing.T) {
	same := [][2]string{
		{"sw1.lan", "SW1.LAN"},
		{"sw1.lan", "sw1.lan:161"},
		{"sw1.lan", " sw1.lan "},
		{"10.0.0.1", "10.0.0.1:161"},
		{"2001:db8::1", "2001:DB8:0:0:0:0:0:1"},
		{"2001:db8::1", "[2001:db8::1]:161"},
		{"[2001:db8::1]:1161", "[2001:DB8::1]:1161"},
		{"sw1.lan:1161", "SW1.lan:1161"},
	}
	for _, pair := range same {
		if a, b := canonicalPollAddress(pair[0]), canonicalPollAddress(pair[1]); a != b {
			t.Errorf("%q and %q name one target, got %q and %q", pair[0], pair[1], a, b)
		}
	}
	different := [][2]string{
		{"sw1.lan", "sw2.lan"},
		{"sw1.lan", "sw1.lan:1161"},
		{"10.0.0.1", "10.0.0.2"},
		{"10.0.0.1:1161", "10.0.0.1:1162"},
		{"2001:db8::1", "[2001:db8::1]:1161"},
		// A bare IPv6 address keeps no port: this is another address.
		{"2001:db8::1", "2001:db8::1:1161"},
		// The brackets keep the port apart from the address.
		{"[2001:db8::1]:1161", "2001:db8::1:1161"},
	}
	for _, pair := range different {
		if a, b := canonicalPollAddress(pair[0]), canonicalPollAddress(pair[1]); a == b {
			t.Errorf("%q and %q are two targets, both read %q", pair[0], pair[1], a)
		}
	}
}

func TestNameList(t *testing.T) {
	for names, want := range map[string]string{
		"":      "",
		"a":     "`a`",
		"a,b":   "`a` or `b`",
		"a,b,c": "`a`, `b` or `c`",
	} {
		var list []string
		if names != "" {
			list = strings.Split(names, ",")
		}
		if got := nameList(list, "or"); got != want {
			t.Errorf("nameList(%q) = %q, want %q", names, got, want)
		}
	}
}
