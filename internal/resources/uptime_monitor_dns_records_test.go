package resources

import (
	"cmp"
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// #108: dns_expected_records is Optional+Computed, so an omitted value is the
// server's, planned from state except where the server or the probe's first
// check may write it during the apply.
func TestUptimeMonitorSchema_DNSExpectedRecordsIsComputed(t *testing.T) {
	a := uptimeMonitorSchema(t).Attributes["dns_expected_records"].(rschema.ListAttribute)
	if !a.Optional || !a.Computed {
		t.Error("dns_expected_records must be Optional + Computed, or the probe's seed plans a removal")
	}
	if a.Default != nil {
		t.Error("dns_expected_records must not have a default: a default is sent, and clears the seed")
	}
	if len(a.PlanModifiers) != 1 {
		t.Fatalf("expected dnsExpectedRecordsFollowState, got %v", a.PlanModifiers)
	}
	if _, ok := a.PlanModifiers[0].(dnsExpectedRecordsFollowState); !ok {
		t.Errorf("expected dnsExpectedRecordsFollowState, got %T", a.PlanModifiers[0])
	}
}

func TestDNSExpectedRecordsFollowState(t *testing.T) {
	ctx := context.Background()
	s := uptimeMonitorSchema(t)
	objType := s.Type().TerraformType(ctx)

	unknown := types.ListUnknown(types.StringType)
	null := types.ListNull(types.StringType)
	seeded := stringList(t, "198.51.100.14")
	empty := stringList(t)
	str := func(v string) tftypes.Value {
		if v == "?" {
			return tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
		}
		return tftypes.NewValue(tftypes.String, v)
	}

	tests := []struct {
		name          string
		config        types.List
		plan          types.List
		state         types.List
		stateProtocol string // "" for a create (no prior state)
		planProtocol  string // "?" for unknown
		hostname      string // the configuration's; the state's when ""
		recordType    string // the same
		want          types.List
	}{
		{
			// The first check may land inside the apply: the read-back holds
			// the seed or not, and only unknown accepts both.
			name: "a create leaves it unknown", config: null, plan: unknown, state: null,
			planProtocol: "dns", want: unknown,
		},
		{
			name: "seeded records are kept on a dns monitor", config: null, plan: unknown, state: seeded,
			stateProtocol: "dns", planProtocol: "dns", want: seeded,
		},
		{
			// #114: the PATCH that moves the target forgets the records a
			// check filled in, and the provider cannot tell them from written ones.
			name: "records are unknown on a move out of dns", config: null, plan: unknown, state: seeded,
			stateProtocol: "dns", planProtocol: "https", want: unknown,
		},
		{
			name: "records are unknown on a move into dns", config: null, plan: unknown, state: seeded,
			stateProtocol: "https", planProtocol: "dns", want: unknown,
		},
		{
			name: "records are unknown under an unknown protocol", config: null, plan: unknown, state: seeded,
			stateProtocol: "dns", planProtocol: "?", want: unknown,
		},
		{
			name: "records are unknown under a new hostname", config: null, plan: unknown, state: seeded,
			stateProtocol: "dns", planProtocol: "dns", hostname: "new.example.com", want: unknown,
		},
		{
			name: "records are unknown under an unknown hostname", config: null, plan: unknown, state: seeded,
			stateProtocol: "dns", planProtocol: "dns", hostname: "?", want: unknown,
		},
		{
			name: "records are unknown under a new record type", config: null, plan: unknown, state: seeded,
			stateProtocol: "dns", planProtocol: "dns", recordType: "AAAA", want: unknown,
		},
		{
			// The server touches the records of a dns monitor only.
			name: "records are kept under a new hostname on a tcp monitor", config: null, plan: unknown, state: seeded,
			stateProtocol: "tcp", planProtocol: "tcp", hostname: "new.example.com", want: seeded,
		},
		{
			name: "a configured value is left alone under a new hostname", config: seeded, plan: seeded, state: seeded,
			stateProtocol: "dns", planProtocol: "dns", hostname: "new.example.com", want: seeded,
		},
		{
			// Not checked yet, or cleared: the provider cannot tell which, and
			// the first one seeds during the apply.
			name: "empty records on a dns monitor stay unknown", config: null, plan: unknown, state: empty,
			stateProtocol: "dns", planProtocol: "dns", want: unknown,
		},
		{
			name: "empty records on a move into dns stay unknown", config: null, plan: unknown, state: empty,
			stateProtocol: "https", planProtocol: "dns", want: unknown,
		},
		{
			// A dns result processed after the move may still fill them in.
			name: "empty records on a move out of dns stay unknown", config: null, plan: unknown, state: empty,
			stateProtocol: "dns", planProtocol: "https", want: unknown,
		},
		{
			name: "empty records under an unknown protocol stay unknown", config: null, plan: unknown, state: empty,
			stateProtocol: "https", planProtocol: "?", want: unknown,
		},
		{
			name: "empty records on an https monitor are kept", config: null, plan: unknown, state: empty,
			stateProtocol: "https", planProtocol: "https", want: empty,
		},
		{
			// A state written before #108 (Optional-only) is null until the
			// next refresh reads it as a list: the apply reads it back.
			name: "a null prior state stays unknown", config: null, plan: unknown, state: null,
			stateProtocol: "https", planProtocol: "https", want: unknown,
		},
		{
			name: "a configured value is left alone", config: empty, plan: empty, state: seeded,
			stateProtocol: "dns", planProtocol: "dns", want: empty,
		},
		{
			// An unresolved reference may be anything, [] included.
			name: "an unknown configuration is left alone", config: unknown, plan: unknown, state: seeded,
			stateProtocol: "dns", planProtocol: "dns", want: unknown,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stateRaw := tftypes.NewValue(objType, nil)
			if tt.stateProtocol != "" {
				stateRaw = nullObjectValue(t, objType, map[string]tftypes.Value{
					"protocol": str(tt.stateProtocol), "hostname": str("old.example.com"), "dns_record_type": str("A"),
				})
			}
			configRaw := nullObjectValue(t, objType, map[string]tftypes.Value{
				"protocol":        str(tt.planProtocol),
				"hostname":        str(cmp.Or(tt.hostname, "old.example.com")),
				"dns_record_type": str(cmp.Or(tt.recordType, "A")),
			})
			req := planmodifier.ListRequest{
				Path:        path.Root("dns_expected_records"),
				ConfigValue: tt.config,
				PlanValue:   tt.plan,
				StateValue:  tt.state,
				Config:      tfsdk.Config{Schema: s, Raw: configRaw},
				Plan:        tfsdk.Plan{Schema: s, Raw: configRaw},
				State:       tfsdk.State{Schema: s, Raw: stateRaw},
			}
			resp := &planmodifier.ListResponse{PlanValue: tt.plan}
			dnsExpectedRecordsFollowState{}.PlanModifyList(ctx, req, resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
			}
			if !resp.PlanValue.Equal(tt.want) {
				t.Errorf("expected %v, got %v", tt.want, resp.PlanValue)
			}
		})
	}
}
