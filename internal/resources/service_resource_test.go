package resources

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

const (
	testServiceID = "0f2f1e9e-5b3a-4f6e-9a6a-2f0c2b7a1d44"
	testHostA     = "11111111-1111-4111-8111-111111111111"
	testHostB     = "22222222-2222-4222-8222-222222222222"
)

func serviceSchema(t *testing.T) rschema.Schema {
	t.Helper()
	resp := &resource.SchemaResponse{}
	NewServiceResource().Schema(context.Background(), resource.SchemaRequest{}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected schema diagnostics: %v", resp.Diagnostics)
	}
	return resp.Schema
}

func idSet(ids ...string) types.Set {
	elements := make([]attr.Value, len(ids))
	for i, id := range ids {
		elements[i] = types.StringValue(id)
	}
	return types.SetValueMust(types.StringType, elements)
}

// serviceModelWith is a fully typed model: unknown member sets (unset on a
// create) unless overridden.
func serviceModelWith(mutate func(*serviceModel)) serviceModel {
	m := serviceModel{
		ID:               types.StringUnknown(),
		Name:             types.StringValue("Checkout"),
		Description:      types.StringNull(),
		HostIDs:          types.SetUnknown(types.StringType),
		UptimeMonitorIDs: types.SetUnknown(types.StringType),
		TaskIDs:          types.SetUnknown(types.StringType),
		NetworkDeviceIDs: types.SetUnknown(types.StringType),
		HostGroupID:      types.Int64Unknown(),
		CreatedAt:        types.StringUnknown(),
		UpdatedAt:        types.StringUnknown(),
	}
	if mutate != nil {
		mutate(&m)
	}
	return m
}

// configOf is the configuration behind a plan: the unknown Computed values
// are null there.
func configOf(m serviceModel) serviceModel {
	c := m
	nullIfUnknown := func(s types.Set) types.Set {
		if s.IsUnknown() {
			return types.SetNull(types.StringType)
		}
		return s
	}
	c.ID, c.HostGroupID, c.CreatedAt, c.UpdatedAt = types.StringNull(), types.Int64Null(), types.StringNull(), types.StringNull()
	c.HostIDs = nullIfUnknown(c.HostIDs)
	c.UptimeMonitorIDs = nullIfUnknown(c.UptimeMonitorIDs)
	c.TaskIDs = nullIfUnknown(c.TaskIDs)
	c.NetworkDeviceIDs = nullIfUnknown(c.NetworkDeviceIDs)
	return c
}

func apiService(hosts ...string) map[string]interface{} {
	if hosts == nil {
		hosts = []string{}
	}
	return map[string]interface{}{"service": map[string]interface{}{
		"id": testServiceID, "name": "Checkout", "description": nil, "position": 0, "host_group_id": 7,
		"host_ids": hosts, "uptime_monitor_ids": []string{}, "task_ids": []string{}, "network_device_ids": []string{},
		"created_at": "2026-01-01T00:00:00Z", "updated_at": "2026-01-01T00:00:00Z",
	}}
}

// createService runs Create with plan and its configuration, returning the
// body the API received and the response.
func createService(t *testing.T, plan serviceModel, answer map[string]interface{}) (map[string]interface{}, *resource.CreateResponse) {
	t.Helper()
	ctx := context.Background()
	s := serviceSchema(t)
	var sent map[string]map[string]interface{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&sent)
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(answer)
	}))
	t.Cleanup(srv.Close)
	r := &serviceResource{client: client.NewClient(srv.URL, "k")}

	req := resource.CreateRequest{Plan: tfsdk.Plan{Schema: s}, Config: tfsdk.Config{Schema: s}}
	if d := req.Plan.Set(ctx, &plan); d.HasError() {
		t.Fatalf("plan: %v", d)
	}
	cfg := configOf(plan)
	var cfgState tfsdk.State = tfsdk.State{Schema: s}
	if d := cfgState.Set(ctx, &cfg); d.HasError() {
		t.Fatalf("config: %v", d)
	}
	req.Config.Raw = cfgState.Raw
	resp := &resource.CreateResponse{State: tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}}
	r.Create(ctx, req, resp)
	return sent["service"], resp
}

func TestServiceCreate_SendsOnlyConfiguredLists(t *testing.T) {
	plan := serviceModelWith(func(m *serviceModel) {
		m.HostIDs = idSet(testHostA)
		m.TaskIDs = idSet()
	})
	sent, resp := createService(t, plan, apiService(testHostA))
	if resp.Diagnostics.HasError() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}
	if got, ok := sent["host_ids"].([]interface{}); !ok || len(got) != 1 || got[0] != testHostA {
		t.Errorf("host_ids: expected [%s], got %#v", testHostA, sent["host_ids"])
	}
	if got, ok := sent["task_ids"].([]interface{}); !ok || len(got) != 0 {
		t.Errorf("task_ids = [] must be sent as an explicit [], got %#v", sent["task_ids"])
	}
	for _, k := range []string{"uptime_monitor_ids", "network_device_ids", "position"} {
		if _, present := sent[k]; present {
			t.Errorf("%s is not configured and must not be sent", k)
		}
	}
	if d, present := sent["description"]; !present || d != nil {
		t.Errorf("an unset description is sent as null (Optional-only, clears), got %#v present=%t", d, present)
	}

	var state serviceModel
	resp.State.Get(context.Background(), &state)
	if state.ID.ValueString() != testServiceID || state.HostGroupID.ValueInt64() != 7 {
		t.Errorf("state: %+v", state)
	}
	// Unset lists take the API's answer, an empty set rather than null.
	if state.UptimeMonitorIDs.IsNull() || len(state.UptimeMonitorIDs.Elements()) != 0 {
		t.Errorf("an unset list must read back as the API's empty set, got %s", state.UptimeMonitorIDs)
	}
}

// The API drops an id it will not store. The plan's set is recorded (Terraform
// rejects anything else for a known planned value) and a warning names it.
func TestServiceCreate_WarnsWhenTheAPIStoresADifferentSet(t *testing.T) {
	plan := serviceModelWith(func(m *serviceModel) { m.HostIDs = idSet(testHostA, testHostB) })
	_, resp := createService(t, plan, apiService(testHostA))
	if resp.Diagnostics.HasError() {
		t.Fatalf("a dropped id must not fail the apply: %v", resp.Diagnostics)
	}
	warnings := resp.Diagnostics.Warnings()
	if len(warnings) != 1 || !strings.Contains(warnings[0].Detail(), testHostB) {
		t.Fatalf("expected one warning naming %s, got %v", testHostB, warnings)
	}
	var state serviceModel
	resp.State.Get(context.Background(), &state)
	if !state.HostIDs.Equal(idSet(testHostA, testHostB)) {
		t.Errorf("the planned set must be recorded, got %s", state.HostIDs)
	}
}

func TestSettleIDs(t *testing.T) {
	ctx := context.Background()

	got, dropped, kept := settleIDs(ctx, types.SetUnknown(types.StringType), []string{testHostA})
	if !got.Equal(idSet(testHostA)) || dropped != nil || kept != nil {
		t.Errorf("unknown plan: expected the API's set, got %s %v %v", got, dropped, kept)
	}

	got, dropped, kept = settleIDs(ctx, idSet(testHostA), []string{testHostB})
	if !got.Equal(idSet(testHostA)) {
		t.Errorf("known plan: expected the planned set, got %s", got)
	}
	if len(dropped) != 1 || dropped[0] != testHostA || len(kept) != 1 || kept[0] != testHostB {
		t.Errorf("expected dropped [%s] and kept [%s], got %v %v", testHostA, testHostB, dropped, kept)
	}

	if got := idSetValue(nil); !got.IsNull() {
		t.Errorf("a list the API did not send reads as null, got %s", got)
	}
}

func TestServiceSchema_NoPositionAndDeprecatedHostGroupID(t *testing.T) {
	s := serviceSchema(t)
	if _, present := s.Attributes["position"]; present {
		t.Error("position is deprecated by the API and orders nothing: fivenines_service must not expose it")
	}
	hg := s.Attributes["host_group_id"]
	if !hg.IsComputed() || hg.IsOptional() || hg.IsRequired() {
		t.Error("host_group_id must be Computed-only")
	}
	for _, name := range []string{"host_ids", "uptime_monitor_ids", "task_ids", "network_device_ids"} {
		a := s.Attributes[name]
		if !a.IsOptional() || !a.IsComputed() {
			t.Errorf("%s must be Optional+Computed", name)
		}
	}
}

// The move decodes a v0.27.x or v0.28.x host group state with the copy of its
// schema MoveState carries: a renamed or retyped attribute there makes every
// source state undecodable, and every move fails with the import recipe.
func TestServiceMoveState_SourceSchemaIsTheV028HostGroup(t *testing.T) {
	movers := (&serviceResource{}).MoveState(context.Background())
	if len(movers) != 1 || movers[0].SourceSchema == nil {
		t.Fatalf("expected one mover with a source schema, got %+v", movers)
	}
	got := map[string]string{}
	for name, a := range movers[0].SourceSchema.Attributes {
		got[name] = a.GetType().String()
	}
	want := map[string]string{
		"id": "basetypes.Int64Type", "name": "basetypes.StringType", "position": "basetypes.Int64Type",
		"created_at": "basetypes.StringType", "updated_at": "basetypes.StringType",
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("host group source schema = %v, want the v0.28.0 attributes %v", got, want)
	}
}

func TestServiceImport_RefusesAHostGroupID(t *testing.T) {
	ctx := context.Background()
	s := serviceSchema(t)
	resp := &resource.ImportStateResponse{State: tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}}
	(&serviceResource{}).ImportState(ctx, resource.ImportStateRequest{ID: "42"}, resp)
	if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "host group id") {
		t.Errorf("an integer import id must be refused as a host group id, got %v", resp.Diagnostics)
	}
}

// moveRequest builds a MoveState request from a fivenines_host_group state.
func moveRequest(t *testing.T, sourceType string, groupID int64) (resource.MoveStateRequest, *resource.MoveStateResponse) {
	t.Helper()
	ctx := context.Background()
	src := legacyHostGroupSchema()
	srcState := tfsdk.State{Schema: src}
	if d := srcState.Set(ctx, &struct {
		ID        types.Int64  `tfsdk:"id"`
		Name      types.String `tfsdk:"name"`
		Position  types.Int64  `tfsdk:"position"`
		CreatedAt types.String `tfsdk:"created_at"`
		UpdatedAt types.String `tfsdk:"updated_at"`
	}{
		ID: types.Int64Value(groupID), Name: types.StringValue("Checkout"), Position: types.Int64Value(0),
		CreatedAt: types.StringValue("x"), UpdatedAt: types.StringValue("x"),
	}); d.HasError() {
		t.Fatalf("source state: %v", d)
	}
	target := serviceSchema(t)
	return resource.MoveStateRequest{
			SourceTypeName:        sourceType,
			SourceProviderAddress: "registry.terraform.io/five-nines-io/fivenines",
			SourceState:           &srcState,
		}, &resource.MoveStateResponse{TargetState: tfsdk.State{
			Schema: target, Raw: tftypes.NewValue(target.Type().TerraformType(ctx), nil),
		}}
}

func listServicesHandler(rows ...map[string]interface{}) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		services := []interface{}{}
		for _, row := range rows {
			services = append(services, row["service"])
		}
		json.NewEncoder(w).Encode(map[string]interface{}{"services": services, "meta": map[string]int{
			"current_page": 1, "total_pages": 1, "total_count": len(services), "per_page": 100,
		}})
	}
}

// Terraform calls MoveState on a provider it has not configured yet, so the
// move must not need the API: it records the host group id, pending a refresh.
func TestServiceMoveState(t *testing.T) {
	ctx := context.Background()

	t.Run("records the host group as a pending id, without the API", func(t *testing.T) {
		req, resp := moveRequest(t, "fivenines_host_group", 7)
		moveFromHostGroup(ctx, req, resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("move: %v", resp.Diagnostics)
		}
		var moved serviceModel
		resp.TargetState.Get(ctx, &moved)
		if moved.ID.ValueString() != "host_group:7" || moved.Name.ValueString() != "Checkout" ||
			moved.HostGroupID.ValueInt64() != 7 || !moved.HostIDs.IsNull() {
			t.Errorf("moved state: %+v", moved)
		}
	})

	// Value: protects=a moved block whose source state the framework could not
	// decode with the host group schema; fails_when=the nil SourceState guard
	// is removed and GetAttribute dereferences nil, crashing the provider
	// mid-plan instead of printing the import recipe; why_new=every other case
	// builds a decodable source state; seam=none; no_claim=does not show when
	// Terraform sends an undecodable source state.
	t.Run("an undecodable source state fails with the import recipe", func(t *testing.T) {
		req, resp := moveRequest(t, "fivenines_host_group", 7)
		req.SourceState = nil
		moveFromHostGroup(ctx, req, resp)
		if !hasErrorContaining(resp.Diagnostics, "could not be read") ||
			!hasErrorContaining(resp.Diagnostics, "`terraform state rm fivenines_host_group.<name>`") {
			t.Errorf("expected the unreadable-state error with the import recipe, got %v", resp.Diagnostics)
		}
	})

	t.Run("another source type is left to other movers", func(t *testing.T) {
		req, resp := moveRequest(t, "fivenines_host_group", 7)
		req.SourceTypeName = "fivenines_instance"
		moveFromHostGroup(ctx, req, resp)
		if resp.Diagnostics.HasError() || !resp.TargetState.Raw.IsNull() {
			t.Errorf("a non host group source must be ignored, got %v", resp.Diagnostics)
		}
	})
}

// pendingState is the state a move leaves: the host group's id, pending a
// refresh.
func pendingState(t *testing.T, groupID int64) tfsdk.State {
	t.Helper()
	req, resp := moveRequest(t, "fivenines_host_group", groupID)
	moveFromHostGroup(context.Background(), req, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("move: %v", resp.Diagnostics)
	}
	return resp.TargetState
}

// The refresh after a move resolves the pending id to the service, on the
// configured provider; a host group the API no longer reports is an error,
// never a removal (the plan would create a second service).
func TestServiceRead_ResolvesAPendingHostGroupMove(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(listServicesHandler(apiService(testHostA)))
	t.Cleanup(srv.Close)
	r := &serviceResource{client: client.NewClient(srv.URL, "k")}

	read := func(groupID int64) *resource.ReadResponse {
		st := pendingState(t, groupID)
		resp := &resource.ReadResponse{State: st}
		r.Read(ctx, resource.ReadRequest{State: st}, resp)
		return resp
	}

	t.Run("a service reporting the host_group_id is adopted", func(t *testing.T) {
		resp := read(7)
		if resp.Diagnostics.HasError() {
			t.Fatalf("read: %v", resp.Diagnostics)
		}
		var got serviceModel
		resp.State.Get(ctx, &got)
		if got.ID.ValueString() != testServiceID || !got.HostIDs.Equal(idSet(testHostA)) {
			t.Errorf("resolved state: %+v", got)
		}
	})

	t.Run("no service with that host_group_id fails with the import recipe", func(t *testing.T) {
		resp := read(8)
		if !hasErrorContaining(resp.Diagnostics, "`terraform state rm fivenines_host_group.<name>`") {
			t.Errorf("expected the import recipe, got %v", resp.Diagnostics)
		}
		if resp.State.Raw.IsNull() {
			t.Error("an unresolved move must not remove the resource from state")
		}
	})

	t.Run("a destroy before the refresh refuses rather than dropping the service", func(t *testing.T) {
		st := pendingState(t, 7)
		resp := &resource.DeleteResponse{State: st}
		r.Delete(ctx, resource.DeleteRequest{State: st}, resp)
		if !hasErrorContaining(resp.Diagnostics, "refresh") {
			t.Errorf("expected the unresolved-move error, got %v", resp.Diagnostics)
		}
	})
}

func hasErrorContaining(diags diag.Diagnostics, s string) bool {
	for _, d := range diags.Errors() {
		if strings.Contains(d.Detail(), s) {
			return true
		}
	}
	return false
}

// updateService runs Update against handler with a plan whose four member sets
// are known (host_ids configured to testHostA, the rest to []).
func updateService(t *testing.T, handler http.HandlerFunc) *resource.UpdateResponse {
	t.Helper()
	ctx := context.Background()
	s := serviceSchema(t)
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	r := &serviceResource{client: client.NewClient(srv.URL, "k")}

	plan := serviceModelWith(func(m *serviceModel) {
		m.ID = types.StringValue(testServiceID)
		m.HostIDs = idSet(testHostA)
		m.UptimeMonitorIDs, m.TaskIDs, m.NetworkDeviceIDs = idSet(), idSet(), idSet()
		m.HostGroupID = types.Int64Value(7)
		m.CreatedAt = types.StringValue("2026-01-01T00:00:00Z")
	})
	state := plan
	state.UpdatedAt = types.StringValue("2026-01-01T00:00:00Z")
	cfg := configOf(plan)

	set := func(m *serviceModel) tftypes.Value {
		st := tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}
		if d := st.Set(ctx, m); d.HasError() {
			t.Fatalf("building request: %v", d)
		}
		return st.Raw
	}
	req := resource.UpdateRequest{
		Plan:   tfsdk.Plan{Schema: s, Raw: set(&plan)},
		State:  tfsdk.State{Schema: s, Raw: set(&state)},
		Config: tfsdk.Config{Schema: s, Raw: set(&cfg)},
	}
	resp := &resource.UpdateResponse{State: tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}}
	r.Update(ctx, req, resp)
	return resp
}

// Value: protects=service Update's ETag retry loop and its 404/412 diagnostics;
// fails_when=the loop stops retrying a 412, retries forever or a different
// number of times, drops If-Match, or a 404 on the GET or the PATCH loses the
// "no longer exists" explanation; why_new=the plan-test fake never answers 412
// or 404 to an update, so no test reached these branches; seam=none;
// no_claim=does not prove the server's If-Match comparison itself.
func TestServiceUpdate_ETagRetriesAndVanishedService(t *testing.T) {
	cases := []struct {
		name string
		// get and patch return the status for the n-th (1-based) GET or
		// PATCH, or 0 for a normal 200 answer.
		get, patch     func(n int) int
		wantPatches    int
		wantErrSummary string
	}{
		{
			name:        "one 412 is retried with a fresh ETag",
			get:         func(int) int { return 0 },
			patch:       func(n int) int { return map[int]int{1: http.StatusPreconditionFailed}[n] },
			wantPatches: 2,
		},
		{
			name:           "three 412s give up with a concurrency diagnostic",
			get:            func(int) int { return 0 },
			patch:          func(int) int { return http.StatusPreconditionFailed },
			wantPatches:    3,
			wantErrSummary: "modified concurrently",
		},
		{
			name:           "a 404 on the ETag GET says the service is gone",
			get:            func(int) int { return http.StatusNotFound },
			patch:          func(int) int { return 0 },
			wantPatches:    0,
			wantErrSummary: "no longer exists",
		},
		{
			name:           "a 404 on the PATCH says the service is gone",
			get:            func(int) int { return 0 },
			patch:          func(int) int { return http.StatusNotFound },
			wantPatches:    1,
			wantErrSummary: "no longer exists",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Every GET serves a new ETag ("v1", "v2", ...), so a PATCH that
			// reuses an earlier one is caught.
			var gets, patches int
			var staleIfMatch []string
			resp := updateService(t, func(w http.ResponseWriter, r *http.Request) {
				status := 0
				etag := `"patched"`
				switch r.Method {
				case http.MethodGet:
					gets++
					status = tc.get(gets)
					etag = fmt.Sprintf(`"v%d"`, gets)
				case http.MethodPatch:
					patches++
					if h, want := r.Header.Get("If-Match"), fmt.Sprintf(`"v%d"`, gets); h != want {
						staleIfMatch = append(staleIfMatch, fmt.Sprintf("PATCH %d sent If-Match %q, want %q", patches, h, want))
					}
					status = tc.patch(patches)
				}
				if status != 0 {
					w.WriteHeader(status)
					json.NewEncoder(w).Encode(map[string]string{"error": http.StatusText(status)})
					return
				}
				w.Header().Set("ETag", etag)
				json.NewEncoder(w).Encode(apiService(testHostA))
			})

			if patches != tc.wantPatches {
				t.Errorf("expected %d PATCH attempts, got %d", tc.wantPatches, patches)
			}
			if patches > 0 && gets != patches {
				t.Errorf("every PATCH must follow its own GET for a fresh ETag: %d GETs for %d PATCHes", gets, patches)
			}
			for _, msg := range staleIfMatch {
				t.Error(msg)
			}
			if tc.wantErrSummary == "" {
				if resp.Diagnostics.HasError() {
					t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
				}
				var got serviceModel
				resp.State.Get(context.Background(), &got)
				if got.ID.ValueString() != testServiceID || !got.HostIDs.Equal(idSet(testHostA)) {
					t.Errorf("state after the retried update: %+v", got)
				}
				return
			}
			if !resp.Diagnostics.HasError() {
				t.Fatalf("expected an error containing %q", tc.wantErrSummary)
			}
			if s := resp.Diagnostics.Errors()[0].Summary(); !strings.Contains(s, tc.wantErrSummary) {
				t.Errorf("expected a %q diagnostic, got %q", tc.wantErrSummary, s)
			}
		})
	}
}

// Value: protects=an update whose member set the API stores differently (it
// drops an id outside the key's reach, or keeps a member the key cannot see);
// fails_when=Update maps the API's set straight into state instead of settling
// it against the known plan, so Terraform aborts the apply with "Provider
// produced inconsistent result after apply"; why_new=every other update test
// echoes the planned set, and the differing echo was only proven on Create;
// seam=none; no_claim=does not prove which ids the server drops.
func TestServiceUpdate_KeepsThePlannedSetWhenTheAPIStoresADifferentOne(t *testing.T) {
	for name, echo := range map[string][]string{
		"dropped": {},
		"kept":    {testHostA, testHostB},
	} {
		t.Run(name, func(t *testing.T) {
			resp := updateService(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("ETag", `"e"`)
				json.NewEncoder(w).Encode(apiService(echo...))
			})
			if resp.Diagnostics.HasError() {
				t.Fatalf("unexpected error: %v", resp.Diagnostics)
			}
			if n := len(resp.Diagnostics.Warnings()); n != 1 {
				t.Errorf("expected one membership warning, got %d: %v", n, resp.Diagnostics)
			}
			var got serviceModel
			resp.State.Get(context.Background(), &got)
			if !got.HostIDs.Equal(idSet(testHostA)) {
				t.Errorf("state must keep the planned host_ids, got %s", got.HostIDs)
			}
		})
	}
}

// Value: protects=an update applied from a plan saved before the API stopped
// publishing host_group_id; fails_when=settleServiceState maps the API's
// missing host_group_id over the known planned value, and Terraform aborts the
// apply with "Provider produced inconsistent result after apply";
// why_new=every other fixture still answers host_group_id; seam=none;
// no_claim=does not prove when the server drops the field.
func TestServiceUpdate_KeepsAPlannedHostGroupIDTheAPINoLongerSends(t *testing.T) {
	resp := updateService(t, func(w http.ResponseWriter, r *http.Request) {
		body := apiService(testHostA)
		delete(body["service"].(map[string]interface{}), "host_group_id")
		w.Header().Set("ETag", `"e"`)
		json.NewEncoder(w).Encode(body)
	})
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected error: %v", resp.Diagnostics)
	}
	var got serviceModel
	resp.State.Get(context.Background(), &got)
	if got.HostGroupID.ValueInt64() != 7 {
		t.Errorf("the planned host_group_id must be kept, got %s", got.HostGroupID)
	}
}

// Value: protects=a service whose description the dashboard saved as "" (its
// form always submits the field); fails_when=mapServiceToState or the data
// source keeps "" instead of null, so a configuration without a description
// plans `"" -> null` after every dashboard edit, and a moved host group plans
// a change; why_new=every other fixture answers description null; seam=none;
// no_claim=does not prove which writes the server stores as "".
func TestServiceDescription_EmptyReadsAsUnset(t *testing.T) {
	empty := ""
	var state serviceModel
	mapServiceToState(&client.Service{ID: testServiceID, Name: "Checkout", Description: &empty}, &state)
	if !state.Description.IsNull() {
		t.Errorf("an empty description must read as null, got %s", state.Description)
	}

	// A configured "" would plan a known "" that the null read-back
	// contradicts, so plan validation refuses it.
	refused := false
	for _, v := range serviceSchema(t).Attributes["description"].(rschema.StringAttribute).Validators {
		vresp := &validator.StringResponse{}
		v.ValidateString(context.Background(), validator.StringRequest{
			Path: path.Root("description"), ConfigValue: types.StringValue(""),
		}, vresp)
		refused = refused || vresp.Diagnostics.HasError()
	}
	if !refused {
		t.Error(`description = "" must be refused at plan time`)
	}
}

// Value: protects=destroying a fivenines_service deleted out of band, and
// surfacing a real delete failure; fails_when=the IsNotFound branch in Delete
// is removed (the service is stranded in state) or widened to swallow every
// error; why_new=the plan tests only destroy services the fake still holds;
// seam=none; no_claim=does not prove members survive a delete server-side.
func TestServiceDelete_ToleratesAlreadyDeletedAndSurfacesErrors(t *testing.T) {
	ctx := context.Background()
	s := serviceSchema(t)
	for name, tc := range map[string]struct {
		status  int
		wantErr bool
	}{
		"404 is already deleted": {http.StatusNotFound, false},
		"500 is an error":        {http.StatusInternalServerError, true},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				json.NewEncoder(w).Encode(map[string]string{"error": http.StatusText(tc.status)})
			}))
			t.Cleanup(srv.Close)

			m := serviceModelWith(func(m *serviceModel) {
				m.ID = types.StringValue(testServiceID)
				m.HostIDs, m.UptimeMonitorIDs, m.TaskIDs, m.NetworkDeviceIDs = idSet(), idSet(), idSet(), idSet()
				m.HostGroupID, m.CreatedAt, m.UpdatedAt = types.Int64Value(7), types.StringValue("x"), types.StringValue("x")
			})
			state := tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}
			if d := state.Set(ctx, &m); d.HasError() {
				t.Fatalf("seeding state: %v", d)
			}
			resp := &resource.DeleteResponse{State: state}
			(&serviceResource{client: client.NewClient(srv.URL, "k")}).Delete(ctx, resource.DeleteRequest{State: state}, resp)
			if got := resp.Diagnostics.HasError(); got != tc.wantErr {
				t.Errorf("HasError = %t, want %t: %v", got, tc.wantErr, resp.Diagnostics)
			}
		})
	}
}
