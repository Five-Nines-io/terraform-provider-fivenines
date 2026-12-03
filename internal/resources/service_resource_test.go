package resources

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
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

func TestHostGroupSchemas_AreDeprecated(t *testing.T) {
	if s := hostGroupSchema(t); !strings.Contains(s.DeprecationMessage, "fivenines_service") {
		t.Errorf("fivenines_host_group must be deprecated in favour of fivenines_service, got %q", s.DeprecationMessage)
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
	src := hostGroupSchema(t)
	srcState := tfsdk.State{Schema: src}
	if d := srcState.Set(ctx, &hostGroupModel{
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

func TestServiceMoveState(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(listServicesHandler(apiService(testHostA)))
	t.Cleanup(srv.Close)
	c := client.NewClient(srv.URL, "k")
	viaProvider := &serviceResource{providerClient: func() *client.Client { return c }}

	t.Run("resolves the service by host_group_id through the provider's client", func(t *testing.T) {
		req, resp := moveRequest(t, "fivenines_host_group", 7)
		viaProvider.moveFromHostGroup(ctx, req, resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("move: %v", resp.Diagnostics)
		}
		var moved serviceModel
		resp.TargetState.Get(ctx, &moved)
		if moved.ID.ValueString() != testServiceID || !moved.HostIDs.Equal(idSet(testHostA)) {
			t.Errorf("moved state: %+v", moved)
		}
	})

	t.Run("no service with that host_group_id fails with the import recipe", func(t *testing.T) {
		req, resp := moveRequest(t, "fivenines_host_group", 8)
		viaProvider.moveFromHostGroup(ctx, req, resp)
		if !hasErrorContaining(resp.Diagnostics, "removed { from = fivenines_host_group") {
			t.Errorf("expected the import recipe, got %v", resp.Diagnostics)
		}
	})

	t.Run("an unconfigured provider fails with the import recipe", func(t *testing.T) {
		req, resp := moveRequest(t, "fivenines_host_group", 7)
		(&serviceResource{providerClient: func() *client.Client { return nil }}).moveFromHostGroup(ctx, req, resp)
		if !hasErrorContaining(resp.Diagnostics, "not configured") {
			t.Errorf("expected a not-configured error, got %v", resp.Diagnostics)
		}
	})

	t.Run("another source type is left to other movers", func(t *testing.T) {
		req, resp := moveRequest(t, "fivenines_host_group", 7)
		req.SourceTypeName = "fivenines_instance"
		viaProvider.moveFromHostGroup(ctx, req, resp)
		if resp.Diagnostics.HasError() || !resp.TargetState.Raw.IsNull() {
			t.Errorf("a non host group source must be ignored, got %v", resp.Diagnostics)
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
