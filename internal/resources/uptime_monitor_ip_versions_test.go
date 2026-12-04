package resources

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// #57 and #60: the three attributes whose static defaults the provider sent on
// every create (ip_version on every update too) carry none now, so an omitted
// value is the server's.
func TestUptimeMonitorSchema_NoStaticDefaultsForServerOwnedSettings(t *testing.T) {
	s := uptimeMonitorSchema(t)

	ipVersion := s.Attributes["ip_version"].(rschema.StringAttribute)
	if ipVersion.Default != nil {
		t.Error("ip_version must not have a default: sending it turns back on a version switched off in the dashboard")
	}
	if ipVersion.DeprecationMessage == "" {
		t.Error("ip_version must be deprecated in favour of ip_families")
	}
	for _, name := range []string{"confirmation_count", "recovery_count"} {
		a := s.Attributes[name].(rschema.Int64Attribute)
		if a.Default != nil {
			t.Errorf("%s must not have a default (#60, option A)", name)
		}
		if len(a.PlanModifiers) == 0 {
			t.Errorf("%s needs UseStateForUnknown, or every update plans it as unknown", name)
		}
	}
	for _, name := range []string{"ip_families", "host_ids"} {
		a := s.Attributes[name].(rschema.SetAttribute)
		if !a.Optional || !a.Computed || len(a.PlanModifiers) == 0 {
			t.Errorf("%s must be Optional + Computed with a state-following plan modifier", name)
		}
	}
	// Values the server moves by itself: Computed, refreshed by Read, and no
	// plan modifier that would plan a stale value.
	for _, name := range []string{"families", "ssl_issued_at", "ssl_certificate"} {
		a := s.Attributes[name]
		if !a.IsComputed() || a.IsOptional() || a.IsRequired() {
			t.Errorf("%s must be read-only", name)
		}
	}
}

func validateSet(t *testing.T, name string, value types.Set) bool {
	t.Helper()
	a := uptimeMonitorSchema(t).Attributes[name].(rschema.SetAttribute)
	var failed bool
	for _, v := range a.Validators {
		resp := &validator.SetResponse{}
		v.ValidateSet(context.Background(), validator.SetRequest{ConfigValue: value}, resp)
		failed = failed || resp.Diagnostics.HasError()
	}
	return failed
}

func stringSetOf(values ...string) types.Set {
	return stringSet(values)
}

func TestUptimeMonitorSchema_IPFamiliesValidators(t *testing.T) {
	tests := []struct {
		name    string
		value   types.Set
		wantErr bool
	}{
		{"both", stringSetOf("ipv4", "ipv6"), false},
		{"one", stringSetOf("ipv6"), false},
		// The API answers 422 to an empty list: it is not "let the server decide".
		{"empty", stringSetOf(), true},
		{"unknown version", stringSetOf("ipv5"), true},
		{"the alias's word", stringSetOf("auto"), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := validateSet(t, "ip_families", tt.value); got != tt.wantErr {
				t.Errorf("expected error=%v, got %v", tt.wantErr, got)
			}
		})
	}
}

func TestUptimeMonitorSchema_HostIDsValidators(t *testing.T) {
	many := make([]string, 0, 1001)
	for i := 0; i < 1001; i++ {
		many = append(many, "3cac0e44-0000-4000-8000-"+leftPad(i))
	}
	tests := []struct {
		name    string
		value   types.Set
		wantErr bool
	}{
		{"empty unlinks everything", stringSetOf(), false},
		{"lowercase uuid", stringSetOf("3cac0e44-0000-4000-8000-00000000000a"), false},
		// The API downcases it, which would read back different from the plan.
		{"uppercase uuid", stringSetOf("3CAC0E44-0000-4000-8000-00000000000A"), true},
		{"not a uuid", stringSetOf("web-1"), true},
		{"above the API's 1000", stringSetOf(many...), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := validateSet(t, "host_ids", tt.value); got != tt.wantErr {
				t.Errorf("expected error=%v, got %v", tt.wantErr, got)
			}
		})
	}
}

func leftPad(i int) string {
	const digits = "000000000000"
	s := []byte(digits)
	for pos := len(s) - 1; i > 0; pos-- {
		s[pos] = "0123456789"[i%10]
		i /= 10
	}
	return string(s)
}

func setStrings(t *testing.T, s types.Set) []string {
	t.Helper()
	values, ok := knownStrings(s)
	if !ok {
		t.Fatalf("expected a known set, got %v", s)
	}
	slices.Sort(values)
	return values
}

func TestUptimeMonitorMapToState_NewAttributes(t *testing.T) {
	ctx := context.Background()
	status, reason, address := "up", "no_record", "203.0.113.7"
	issued, expires := "2026-12-01T00:00:00Z", "2027-03-01T00:00:00Z"
	bits := int64(256)

	t.Run("a monitor checked per version, with a certificate and links", func(t *testing.T) {
		m := &client.UptimeMonitor{
			ID: "mon-uuid", IPVersion: "ipv4", IPFamilies: []string{"ipv4"},
			Families: []client.UptimeMonitorFamily{
				{Family: "ipv4", Enabled: true, Status: &status, Address: &address,
					Certificate: &client.UptimeMonitorCertificate{ExpiresAt: &expires}},
				{Family: "ipv6", Enabled: false, DisabledReason: &reason},
			},
			HostIDs:     []string{"b-host", "a-host"},
			SSLIssuedAt: &issued,
			SSLCertificate: &client.UptimeMonitorCertificate{
				IssuedAt: &issued, ExpiresAt: &expires,
				DNSNames:  []string{"example.com"},
				PublicKey: &client.UptimeMonitorPublicKey{Bits: &bits},
				Chain:     []client.UptimeMonitorCertificateChain{{Subject: &address}},
			},
		}
		var state uptimeMonitorModel
		var diags diag.Diagnostics
		(&uptimeMonitorResource{}).mapToState(ctx, m, &state, &diags)
		if diags.HasError() {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}

		if got := setStrings(t, state.IPFamilies); !slices.Equal(got, []string{"ipv4"}) {
			t.Errorf("unexpected ip_families %v", got)
		}
		if got := setStrings(t, state.HostIDs); !slices.Equal(got, []string{"a-host", "b-host"}) {
			t.Errorf("unexpected host_ids %v", got)
		}
		if n := len(state.Families.Elements()); n != 2 {
			t.Fatalf("expected two families, got %d", n)
		}
		v6 := state.Families.Elements()[1].(types.Object).Attributes()
		if !v6["status"].IsNull() || v6["disabled_reason"].(types.String).ValueString() != "no_record" || !v6["certificate"].IsNull() {
			t.Errorf("unexpected ipv6 entry: %v", v6)
		}
		v4cert := state.Families.Elements()[0].(types.Object).Attributes()["certificate"].(types.Object).Attributes()
		if v4cert["expires_at"].(types.String).ValueString() != expires || !v4cert["dns_names"].IsNull() {
			t.Errorf("unexpected ipv4 certificate: %v", v4cert)
		}
		if state.SSLIssuedAt.ValueString() != issued {
			t.Errorf("unexpected ssl_issued_at %v", state.SSLIssuedAt)
		}
		cert := state.SSLCertificate.Attributes()
		if cert["public_key"].(types.Object).Attributes()["bits"].(types.Int64).ValueInt64() != 256 {
			t.Errorf("unexpected public key: %v", cert["public_key"])
		}
		if !cert["ip_addresses"].IsNull() || len(cert["dns_names"].(types.List).Elements()) != 1 {
			t.Errorf("null and empty name lists must stay apart: %v", cert)
		}
		if len(cert["chain"].(types.List).Elements()) != 1 {
			t.Errorf("unexpected chain: %v", cert["chain"])
		}
	})

	t.Run("a monitor running one check, with nothing read yet", func(t *testing.T) {
		m := &client.UptimeMonitor{ID: "mon-uuid", IPVersion: "auto", IPFamilies: []string{"ipv4", "ipv6"}}
		var state uptimeMonitorModel
		var diags diag.Diagnostics
		(&uptimeMonitorResource{}).mapToState(ctx, m, &state, &diags)
		if diags.HasError() {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}
		// [] and not null: `length(families) == 0` is the documented test for
		// a monitor not checked separately yet, and host_ids = [] must read
		// back as [].
		if state.Families.IsNull() || len(state.Families.Elements()) != 0 {
			t.Errorf("expected families = [], got %v", state.Families)
		}
		if state.HostIDs.IsNull() || len(state.HostIDs.Elements()) != 0 {
			t.Errorf("expected host_ids = [], got %v", state.HostIDs)
		}
		if !state.SSLCertificate.IsNull() || !state.SSLIssuedAt.IsNull() {
			t.Errorf("expected a null certificate, got %v / %v", state.SSLCertificate, state.SSLIssuedAt)
		}
	})
}

// The bodies Create and Update send for the new attributes: each only when
// the plan sets or changes it, and host_ids = [] as an explicit [].
func TestUptimeMonitorResource_IPVersionsAndLinksBodies(t *testing.T) {
	ctx := context.Background()
	s := uptimeMonitorSchema(t)
	objType := s.Type().TerraformType(ctx)
	setType := tftypes.Set{ElementType: tftypes.String}
	strSet := func(values ...string) tftypes.Value {
		elems := make([]tftypes.Value, 0, len(values))
		for _, v := range values {
			elems = append(elems, tftypes.NewValue(tftypes.String, v))
		}
		return tftypes.NewValue(setType, elems)
	}
	unknownSet := tftypes.NewValue(setType, tftypes.UnknownValue)
	str := func(v string) tftypes.Value { return tftypes.NewValue(tftypes.String, v) }

	base := map[string]tftypes.Value{
		"id": str("mon-uuid"), "name": str("API Health"), "protocol": str("https"),
		"url": str("https://example.com/health"),
	}
	with := func(overrides map[string]tftypes.Value) tftypes.Value {
		merged := map[string]tftypes.Value{}
		for k, v := range base {
			merged[k] = v
		}
		for k, v := range overrides {
			merged[k] = v
		}
		return nullObjectValue(t, objType, merged)
	}

	capture := func(t *testing.T) (*uptimeMonitorResource, *map[string]interface{}) {
		var body map[string]interface{}
		r := newMonitorResource(t, func(w http.ResponseWriter, req *http.Request) {
			switch req.Method {
			case http.MethodPost, http.MethodPatch:
				var decoded map[string]map[string]interface{}
				json.NewDecoder(req.Body).Decode(&decoded)
				body = decoded["uptime_monitor"]
				if req.Method == http.MethodPost {
					w.WriteHeader(http.StatusCreated)
				}
			}
			json.NewEncoder(w).Encode(monitorJSON(map[string]interface{}{
				"ip_version": "ipv4", "ip_families": []string{"ipv4"}, "host_ids": []string{},
			}))
		})
		return r, &body
	}

	t.Run("create sends the configured list and links, never the unknown alias", func(t *testing.T) {
		r, body := capture(t)
		plan := with(map[string]tftypes.Value{
			"id":          tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
			"ip_version":  tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
			"ip_families": strSet("ipv4"),
			"host_ids":    strSet("3cac0e44-0000-4000-8000-00000000000a"),
		})
		resp := &resource.CreateResponse{State: tfsdk.State{Schema: s, Raw: tftypes.NewValue(objType, nil)}}
		r.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan{Schema: s, Raw: plan}}, resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if _, sent := (*body)["ip_version"]; sent {
			t.Errorf("ip_version must not be sent when unset, got %v", (*body)["ip_version"])
		}
		if got, _ := (*body)["ip_families"].([]interface{}); len(got) != 1 || got[0] != "ipv4" {
			t.Errorf("expected ip_families [ipv4], got %v", (*body)["ip_families"])
		}
		if got, _ := (*body)["host_ids"].([]interface{}); len(got) != 1 {
			t.Errorf("expected one host id, got %v", (*body)["host_ids"])
		}
		for _, key := range []string{"confirmation_count", "recovery_count"} {
			if _, sent := (*body)[key]; sent {
				t.Errorf("%s must not be sent when unset (#60), got %v", key, (*body)[key])
			}
		}
	})

	tests := []struct {
		name  string
		plan  map[string]tftypes.Value
		state map[string]tftypes.Value
		// config defaults to plan: what the configuration sets, the plan holds.
		config map[string]tftypes.Value
		// want: key -> expected JSON (as fmt would print it), or "" for omitted.
		want map[string]string
	}{
		{
			name:  "unchanged values from state are not sent",
			plan:  map[string]tftypes.Value{"ip_version": str("ipv4"), "ip_families": strSet("ipv4"), "host_ids": strSet("x")},
			state: map[string]tftypes.Value{"ip_version": str("ipv4"), "ip_families": strSet("ipv4"), "host_ids": strSet("x")},
			want:  map[string]string{"ip_version": "", "ip_families": "", "host_ids": ""},
		},
		{
			name:  "a changed list goes alone",
			plan:  map[string]tftypes.Value{"ip_version": tftypes.NewValue(tftypes.String, tftypes.UnknownValue), "ip_families": strSet("ipv4")},
			state: map[string]tftypes.Value{"ip_version": str("auto"), "ip_families": strSet("ipv4", "ipv6")},
			want:  map[string]string{"ip_version": "", "ip_families": "[ipv4]"},
		},
		{
			name:  "a changed alias goes alone",
			plan:  map[string]tftypes.Value{"ip_version": str("auto"), "ip_families": unknownSet},
			state: map[string]tftypes.Value{"ip_version": str("ipv4"), "ip_families": strSet("ipv4")},
			want:  map[string]string{"ip_version": "auto", "ip_families": ""},
		},
		{
			// On a monitor that checks each version separately the move turns
			// the other version off: the list goes, for the API to refuse a
			// pair the address cannot have, rather than read back shorter.
			name:   "a configured list goes with a target move, unchanged or not",
			plan:   map[string]tftypes.Value{"url": str("https://192.0.2.10/health"), "ip_version": tftypes.NewValue(tftypes.String, tftypes.UnknownValue), "ip_families": strSet("ipv4", "ipv6")},
			state:  map[string]tftypes.Value{"url": str("https://example.com/health"), "ip_version": str("auto"), "ip_families": strSet("ipv4", "ipv6")},
			config: map[string]tftypes.Value{"url": str("https://192.0.2.10/health"), "ip_version": tftypes.NewValue(tftypes.String, nil), "ip_families": strSet("ipv4", "ipv6")},
			want:   map[string]string{"ip_version": "", "ip_families": "[ipv4 ipv6]"},
		},
		{
			// The API refuses any list in the request that takes a monitor out
			// of dns ("in two requests").
			name:   "an unchanged list stays home on a move out of dns",
			plan:   map[string]tftypes.Value{"protocol": str("https"), "url": str("https://example.com/health"), "hostname": tftypes.NewValue(tftypes.String, tftypes.UnknownValue), "ip_version": tftypes.NewValue(tftypes.String, tftypes.UnknownValue), "ip_families": strSet("ipv4", "ipv6")},
			state:  map[string]tftypes.Value{"protocol": str("dns"), "hostname": str("example.com"), "ip_version": str("auto"), "ip_families": strSet("ipv4", "ipv6")},
			config: map[string]tftypes.Value{"protocol": str("https"), "url": str("https://example.com/health"), "ip_version": tftypes.NewValue(tftypes.String, nil), "ip_families": strSet("ipv4", "ipv6")},
			want:   map[string]string{"ip_version": "", "ip_families": ""},
		},
		{
			// Once in dns the monitor reads its versions from the ip_version
			// column, which may not name the switches state was read from.
			name:   "an unchanged list goes with a move into dns",
			plan:   map[string]tftypes.Value{"protocol": str("dns"), "url": tftypes.NewValue(tftypes.String, nil), "hostname": str("example.com"), "ip_version": tftypes.NewValue(tftypes.String, tftypes.UnknownValue), "ip_families": strSet("ipv4")},
			state:  map[string]tftypes.Value{"protocol": str("https"), "url": str("https://example.com/health"), "ip_version": str("auto"), "ip_families": strSet("ipv4")},
			config: map[string]tftypes.Value{"protocol": str("dns"), "url": tftypes.NewValue(tftypes.String, nil), "hostname": str("example.com"), "ip_version": tftypes.NewValue(tftypes.String, nil), "ip_families": strSet("ipv4")},
			want:   map[string]string{"ip_version": "", "ip_families": "[ipv4]"},
		},
		{
			// #80: the deprecated alias needs the same resend. A dns monitor
			// reads the column, which the dashboard's switches leave stale
			// (here "auto" while only IPv4 is on, so state reads "ipv4").
			name:   "a configured ip_version goes with a move into dns, unchanged or not",
			plan:   map[string]tftypes.Value{"protocol": str("dns"), "url": tftypes.NewValue(tftypes.String, nil), "hostname": str("example.com"), "ip_version": str("ipv4"), "ip_families": unknownSet},
			state:  map[string]tftypes.Value{"protocol": str("https"), "url": str("https://example.com/health"), "ip_version": str("ipv4"), "ip_families": strSet("ipv4")},
			config: map[string]tftypes.Value{"protocol": str("dns"), "url": tftypes.NewValue(tftypes.String, nil), "hostname": str("example.com"), "ip_version": str("ipv4"), "ip_families": tftypes.NewValue(tftypes.Set{ElementType: tftypes.String}, nil)},
			want:   map[string]string{"ip_version": "ipv4", "ip_families": ""},
		},
		{
			// Leaving dns, the API refuses any IP version in the request.
			name:   "an unchanged ip_version stays home on a move out of dns",
			plan:   map[string]tftypes.Value{"protocol": str("https"), "url": str("https://example.com/health"), "hostname": tftypes.NewValue(tftypes.String, tftypes.UnknownValue), "ip_version": str("ipv4"), "ip_families": unknownSet},
			state:  map[string]tftypes.Value{"protocol": str("dns"), "hostname": str("example.com"), "ip_version": str("ipv4"), "ip_families": strSet("ipv4")},
			config: map[string]tftypes.Value{"protocol": str("https"), "url": str("https://example.com/health"), "ip_version": str("ipv4"), "ip_families": tftypes.NewValue(tftypes.Set{ElementType: tftypes.String}, nil)},
			want:   map[string]string{"ip_version": "", "ip_families": ""},
		},
		{
			name:   "an unchanged ip_version stays home on a dns monitor that stays dns",
			plan:   map[string]tftypes.Value{"protocol": str("dns"), "name": str("Renamed"), "hostname": str("example.com"), "ip_version": str("ipv4"), "ip_families": strSet("ipv4")},
			state:  map[string]tftypes.Value{"protocol": str("dns"), "hostname": str("example.com"), "ip_version": str("ipv4"), "ip_families": strSet("ipv4")},
			config: map[string]tftypes.Value{"protocol": str("dns"), "name": str("Renamed"), "hostname": str("example.com"), "ip_version": str("ipv4"), "ip_families": tftypes.NewValue(tftypes.Set{ElementType: tftypes.String}, nil)},
			want:   map[string]string{"ip_version": "", "ip_families": ""},
		},
		{
			name:  "an emptied host_ids is sent as []",
			plan:  map[string]tftypes.Value{"host_ids": strSet()},
			state: map[string]tftypes.Value{"host_ids": strSet("x", "y")},
			want:  map[string]string{"host_ids": "[]"},
		},
		{
			name:  "an unknown host_ids is not sent",
			plan:  map[string]tftypes.Value{"host_ids": unknownSet},
			state: map[string]tftypes.Value{"host_ids": strSet("x")},
			want:  map[string]string{"host_ids": ""},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, body := capture(t)
			config := tt.config
			if config == nil {
				config = tt.plan
			}
			resp := &resource.UpdateResponse{State: tfsdk.State{Schema: s, Raw: tftypes.NewValue(objType, nil)}}
			r.Update(ctx, resource.UpdateRequest{
				Config: tfsdk.Config{Schema: s, Raw: with(config)},
				Plan:   tfsdk.Plan{Schema: s, Raw: with(tt.plan)},
				State:  tfsdk.State{Schema: s, Raw: with(tt.state)},
			}, resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
			}
			for key, want := range tt.want {
				got, sent := (*body)[key]
				switch {
				case want == "" && sent:
					t.Errorf("expected %s to be omitted, it sent %v", key, got)
				case want != "" && !sent:
					t.Errorf("expected %s = %s, it was omitted", key, want)
				case want != "" && fmtJSON(got) != want:
					t.Errorf("expected %s = %s, got %s", key, want, fmtJSON(got))
				}
			}
		})
	}
}

func fmtJSON(v interface{}) string {
	switch x := v.(type) {
	case []interface{}:
		out := "["
		for i, e := range x {
			if i > 0 {
				out += " "
			}
			out += e.(string)
		}
		return out + "]"
	case string:
		return x
	default:
		b, _ := json.Marshal(v)
		return string(b)
	}
}
