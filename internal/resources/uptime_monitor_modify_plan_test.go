package resources

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// #80: the two plan-time checks that need the prior state. Real Terraform
// drives them in internal/provider/uptime_monitor_guards_plan_test.go; these
// pin the exact cases, including the warning, which a plan test cannot read.
func TestUptimeMonitorModifyPlan(t *testing.T) {
	ctx := context.Background()
	s := uptimeMonitorSchema(t)
	objType := s.Type().TerraformType(ctx)

	str := func(v string) tftypes.Value { return tftypes.NewValue(tftypes.String, v) }
	num := func(v int64) tftypes.Value { return tftypes.NewValue(tftypes.Number, v) }
	nullNum := tftypes.NewValue(tftypes.Number, nil)
	unknownNum := tftypes.NewValue(tftypes.Number, tftypes.UnknownValue)
	regions := func(ids ...int64) tftypes.Value {
		elems := make([]tftypes.Value, 0, len(ids))
		for _, id := range ids {
			elems = append(elems, num(id))
		}
		return tftypes.NewValue(tftypes.List{ElementType: tftypes.Number}, elems)
	}
	nullRegions := tftypes.NewValue(tftypes.List{ElementType: tftypes.Number}, nil)
	unknownRegions := tftypes.NewValue(tftypes.List{ElementType: tftypes.Number}, tftypes.UnknownValue)
	families := func(values ...string) tftypes.Value {
		elems := make([]tftypes.Value, 0, len(values))
		for _, v := range values {
			elems = append(elems, str(v))
		}
		return tftypes.NewValue(tftypes.Set{ElementType: tftypes.String}, elems)
	}
	unknownFamilies := tftypes.NewValue(tftypes.Set{ElementType: tftypes.String}, tftypes.UnknownValue)

	https := map[string]tftypes.Value{
		"id": str("mon-uuid"), "name": str("API"), "protocol": str("https"),
		"url": str("https://example.com/health"),
	}
	dns := map[string]tftypes.Value{
		"id": str("mon-uuid"), "name": str("DNS"), "protocol": str("dns"),
		"hostname": str("example.com"), "dns_record_type": str("A"),
	}
	with := func(base map[string]tftypes.Value, overrides map[string]tftypes.Value) map[string]tftypes.Value {
		merged := map[string]tftypes.Value{}
		for k, v := range base {
			merged[k] = v
		}
		for k, v := range overrides {
			merged[k] = v
		}
		return merged
	}

	tests := []struct {
		name string
		// state nil is a create. config defaults to plan.
		plan, config, state map[string]tftypes.Value
		wantError           string // substring of the error detail, "" for none
		wantWarning         string // substring of the warning detail, "" for none
		warnAttribute       string // the warning's attribute, ip_families when empty
	}{
		{
			name:      "a configured count above configured regions is refused on create",
			plan:      with(https, map[string]tftypes.Value{"id": tftypes.NewValue(tftypes.String, tftypes.UnknownValue), "confirmation_count": num(3), "probe_region_ids": regions(1, 2)}),
			wantError: "confirmation_count is 3, but probe_region_ids names 2 region(s)",
		},
		{
			name: "a count at the region count is accepted",
			plan: with(https, map[string]tftypes.Value{"id": tftypes.NewValue(tftypes.String, tftypes.UnknownValue), "confirmation_count": num(2), "probe_region_ids": regions(1, 2)}),
		},
		{
			name: "a create omitting the regions is left to the server",
			plan: with(https, map[string]tftypes.Value{"id": tftypes.NewValue(tftypes.String, tftypes.UnknownValue), "confirmation_count": num(9), "probe_region_ids": unknownRegions}),
			config: with(https, map[string]tftypes.Value{
				"id": tftypes.NewValue(tftypes.String, nil), "confirmation_count": num(9), "probe_region_ids": nullRegions,
			}),
		},
		{
			// #60: the omitted count keeps the stored 3, and the narrowed
			// region list is what makes it too large.
			name:   "a stored count above narrowed regions is refused, naming the stored value",
			plan:   with(https, map[string]tftypes.Value{"confirmation_count": num(3), "probe_region_ids": regions(1)}),
			config: with(https, map[string]tftypes.Value{"id": tftypes.NewValue(tftypes.String, nil), "confirmation_count": nullNum, "probe_region_ids": regions(1)}),
			state:  with(https, map[string]tftypes.Value{"confirmation_count": num(3), "probe_region_ids": regions(1, 2, 3)}),
			wantError: "confirmation_count is not in the configuration, so the monitor keeps its stored 3. " +
				"Set confirmation_count to 1 or less",
		},
		{
			// Update does not send an omitted list, so the stored regions stay
			// and are the ones the count is checked against.
			name:      "a raised count is checked against the stored regions when the configuration omits them",
			plan:      with(https, map[string]tftypes.Value{"confirmation_count": num(4), "probe_region_ids": unknownRegions}),
			config:    with(https, map[string]tftypes.Value{"id": tftypes.NewValue(tftypes.String, nil), "confirmation_count": num(4), "probe_region_ids": nullRegions}),
			state:     with(https, map[string]tftypes.Value{"confirmation_count": num(2), "probe_region_ids": regions(1, 2, 3)}),
			wantError: "confirmation_count is 4, but probe_region_ids names 3 region(s)",
		},
		{
			name:   "regions from another resource are not checked until the apply knows them",
			plan:   with(https, map[string]tftypes.Value{"confirmation_count": num(3), "probe_region_ids": unknownRegions}),
			config: with(https, map[string]tftypes.Value{"id": tftypes.NewValue(tftypes.String, nil), "confirmation_count": nullNum, "probe_region_ids": unknownRegions}),
			state:  with(https, map[string]tftypes.Value{"confirmation_count": num(3), "probe_region_ids": regions(1, 2, 3)}),
		},
		{
			name:   "a count from another resource is not checked until the apply knows it",
			plan:   with(https, map[string]tftypes.Value{"confirmation_count": unknownNum, "probe_region_ids": regions(1)}),
			config: with(https, map[string]tftypes.Value{"id": tftypes.NewValue(tftypes.String, nil), "confirmation_count": unknownNum, "probe_region_ids": regions(1)}),
			state:  with(https, map[string]tftypes.Value{"confirmation_count": num(1), "probe_region_ids": regions(1)}),
		},
		{
			// Value: protects=a region list with an element known only at
			// apply is left to the server; fails_when=an unknown element is
			// counted as region 0, so [1, x, y] reads as 2 regions and a count
			// of 3 is falsely refused; why_new=the other unknown rows make the
			// whole list unknown; seam=none; no_claim=that the server accepts it.
			name: "a region list with elements from another resource is not checked until the apply knows them",
			plan: with(https, map[string]tftypes.Value{"id": tftypes.NewValue(tftypes.String, tftypes.UnknownValue), "confirmation_count": num(3), "probe_region_ids": tftypes.NewValue(tftypes.List{ElementType: tftypes.Number}, []tftypes.Value{num(1), unknownNum, unknownNum})}),
		},
		{
			// A null element is no region id: read as id 0 it would be
			// counted, and the refusal would name a region that is not there.
			name: "a region list with a null element is left to the server",
			plan: with(https, map[string]tftypes.Value{"id": tftypes.NewValue(tftypes.String, tftypes.UnknownValue), "confirmation_count": num(3), "probe_region_ids": tftypes.NewValue(tftypes.List{ElementType: tftypes.Number}, []tftypes.Value{num(1), tftypes.NewValue(tftypes.Number, nil)})}),
		},
		{
			// An empty list sets no limit on an update (the server's
			// validation skips it) and means every region on a create.
			name:   "an empty region list is left to the server",
			plan:   with(https, map[string]tftypes.Value{"confirmation_count": num(3), "probe_region_ids": regions()}),
			config: with(https, map[string]tftypes.Value{"id": tftypes.NewValue(tftypes.String, nil), "probe_region_ids": regions()}),
			state:  with(https, map[string]tftypes.Value{"confirmation_count": num(3), "probe_region_ids": regions(1, 2, 3)}),
		},
		{
			// The server stores a region once, so a repeated id counts once.
			name:      "a repeated region counts once",
			plan:      with(https, map[string]tftypes.Value{"id": tftypes.NewValue(tftypes.String, tftypes.UnknownValue), "confirmation_count": num(2), "probe_region_ids": regions(1, 1)}),
			wantError: "probe_region_ids names 1 region(s)",
		},
		{
			// Nothing is sent, so nothing can be refused: a monitor the server
			// already holds that way must not block every plan.
			name:   "a plan that changes nothing is never refused",
			plan:   with(https, map[string]tftypes.Value{"confirmation_count": num(3), "probe_region_ids": regions(1)}),
			config: with(https, map[string]tftypes.Value{"id": tftypes.NewValue(tftypes.String, nil), "confirmation_count": nullNum, "probe_region_ids": nullRegions}),
			state:  with(https, map[string]tftypes.Value{"confirmation_count": num(3), "probe_region_ids": regions(1)}),
		},
		{
			name: "a move out of dns with ip_families set warns",
			plan: with(https, map[string]tftypes.Value{"ip_families": families("ipv4")}),
			config: with(https, map[string]tftypes.Value{
				"id": tftypes.NewValue(tftypes.String, nil), "ip_families": families("ipv4"),
			}),
			state:       with(dns, map[string]tftypes.Value{"ip_families": families("ipv4")}),
			wantWarning: `changes the protocol from "dns" to "https" with ip_families set`,
		},
		{
			name: "a list from another resource warns too",
			plan: with(https, map[string]tftypes.Value{"ip_families": unknownFamilies}),
			config: with(https, map[string]tftypes.Value{
				"id": tftypes.NewValue(tftypes.String, nil), "ip_families": unknownFamilies,
			}),
			state:       with(dns, map[string]tftypes.Value{"ip_families": families("ipv4")}),
			wantWarning: "remove ip_families from the configuration for this apply",
		},
		{
			// Value: protects=no warning when the planned protocol is known
			// only at apply; fails_when=the unknown check is dropped and the
			// plan warns of a move from "dns" to ""; why_new=every other row
			// has a known protocol; seam=none; no_claim=what the apply sends.
			name: "a protocol known only at apply does not warn",
			plan: with(https, map[string]tftypes.Value{"protocol": tftypes.NewValue(tftypes.String, tftypes.UnknownValue), "ip_families": families("ipv4")}),
			config: with(https, map[string]tftypes.Value{
				"id": tftypes.NewValue(tftypes.String, nil), "protocol": tftypes.NewValue(tftypes.String, tftypes.UnknownValue), "ip_families": families("ipv4"),
			}),
			state: with(dns, map[string]tftypes.Value{"ip_families": families("ipv4")}),
		},
		{
			// The alias meets the same two-request rule.
			name: "a move out of dns with ip_version set warns about ip_version",
			plan: with(https, map[string]tftypes.Value{"ip_version": str("ipv4"), "ip_families": unknownFamilies}),
			config: with(https, map[string]tftypes.Value{
				"id": tftypes.NewValue(tftypes.String, nil), "ip_version": str("ipv4"),
			}),
			state:         with(dns, map[string]tftypes.Value{"ip_version": str("ipv4"), "ip_families": families("ipv4")}),
			wantWarning:   `changes the protocol from "dns" to "https" with ip_version set`,
			warnAttribute: "ip_version",
		},
		{
			name:   "a move out of dns without ip_families does not warn",
			plan:   with(https, map[string]tftypes.Value{"ip_families": unknownFamilies}),
			config: with(https, map[string]tftypes.Value{"id": tftypes.NewValue(tftypes.String, nil)}),
			state:  with(dns, map[string]tftypes.Value{"ip_families": families("ipv4")}),
		},
		{
			name: "a dns monitor that stays dns does not warn",
			plan: with(dns, map[string]tftypes.Value{"name": str("Renamed"), "ip_families": families("ipv4")}),
			config: with(dns, map[string]tftypes.Value{
				"id": tftypes.NewValue(tftypes.String, nil), "name": str("Renamed"), "ip_families": families("ipv4"),
			}),
			state: with(dns, map[string]tftypes.Value{"ip_families": families("ipv4")}),
		},
		{
			name: "a move into dns does not warn",
			plan: with(dns, map[string]tftypes.Value{"ip_families": families("ipv4")}),
			config: with(dns, map[string]tftypes.Value{
				"id": tftypes.NewValue(tftypes.String, nil), "ip_families": families("ipv4"),
			}),
			state: with(https, map[string]tftypes.Value{"ip_families": families("ipv4")}),
		},
		{
			name: "a create does not warn",
			plan: with(https, map[string]tftypes.Value{"id": tftypes.NewValue(tftypes.String, tftypes.UnknownValue), "ip_families": families("ipv4")}),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := tt.config
			if config == nil {
				config = with(tt.plan, map[string]tftypes.Value{"id": tftypes.NewValue(tftypes.String, nil)})
			}
			state := tftypes.NewValue(objType, nil)
			if tt.state != nil {
				state = nullObjectValue(t, objType, tt.state)
			}
			planRaw := nullObjectValue(t, objType, tt.plan)
			resp := &resource.ModifyPlanResponse{Plan: tfsdk.Plan{Schema: s, Raw: planRaw}}
			(&uptimeMonitorResource{}).ModifyPlan(ctx, resource.ModifyPlanRequest{
				Config: tfsdk.Config{Schema: s, Raw: nullObjectValue(t, objType, config)},
				Plan:   tfsdk.Plan{Schema: s, Raw: planRaw},
				State:  tfsdk.State{Schema: s, Raw: state},
			}, resp)

			checkDiag(t, "error", resp.Diagnostics.Errors(), tt.wantError, "confirmation_count")
			warnAttribute := tt.warnAttribute
			if warnAttribute == "" {
				warnAttribute = "ip_families"
			}
			checkDiag(t, "warning", resp.Diagnostics.Warnings(), tt.wantWarning, warnAttribute)
			if !resp.Plan.Raw.Equal(planRaw) {
				t.Errorf("ModifyPlan must not change the plan")
			}
		})
	}

	t.Run("destroy", func(t *testing.T) {
		resp := &resource.ModifyPlanResponse{Plan: tfsdk.Plan{Schema: s, Raw: tftypes.NewValue(objType, nil)}}
		(&uptimeMonitorResource{}).ModifyPlan(ctx, resource.ModifyPlanRequest{
			Config: tfsdk.Config{Schema: s, Raw: tftypes.NewValue(objType, nil)},
			Plan:   tfsdk.Plan{Schema: s, Raw: tftypes.NewValue(objType, nil)},
			State:  tfsdk.State{Schema: s, Raw: nullObjectValue(t, objType, with(dns, map[string]tftypes.Value{"confirmation_count": num(5), "probe_region_ids": regions(1)}))},
		}, resp)
		if len(resp.Diagnostics) != 0 {
			t.Errorf("a destroy must plan without diagnostics, got %v", resp.Diagnostics)
		}
	})
}

// checkDiag asserts there is exactly one diagnostic of a kind, on the given
// attribute, whose detail contains want; or none when want is "".
func checkDiag(t *testing.T, kind string, diags diag.Diagnostics, want, attribute string) {
	t.Helper()
	if want == "" {
		if len(diags) != 0 {
			t.Errorf("expected no %s, got %v", kind, diags)
		}
		return
	}
	if len(diags) != 1 {
		t.Fatalf("expected one %s, got %v", kind, diags)
	}
	if detail := strings.Join(strings.Fields(diags[0].Detail()), " "); !strings.Contains(detail, want) {
		t.Errorf("expected the %s to contain %q, got %q", kind, want, detail)
	}
	if withPath, ok := diags[0].(diag.DiagnosticWithPath); !ok || withPath.Path().String() != attribute {
		t.Errorf("expected the %s on %s", kind, attribute)
	}
}
