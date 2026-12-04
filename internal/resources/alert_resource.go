package resources

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

var (
	_ resource.Resource                = &alertResource{}
	_ resource.ResourceWithImportState = &alertResource{}
)

// alertResource manages a workflow in the alert page's format: the `alert` a
// version read returns, written through PUT /api/v1/workflows/{id}/alert. The
// workflow itself is the same object fivenines_workflow manages in the graph
// format; the two resources must not manage one workflow together.
type alertResource struct {
	client *client.Client
}

type alertModel struct {
	ID                 types.Int64          `tfsdk:"id"`
	Name               types.String         `tfsdk:"name"`
	AlertJSON          jsontypes.Normalized `tfsdk:"alert_json"`
	IntervalSeconds    types.Int64          `tfsdk:"interval_seconds"`
	Active             types.Bool           `tfsdk:"active"`
	Status             types.String         `tfsdk:"status"`
	PublishedVersionID types.Int64          `tfsdk:"published_version_id"`
	AlertReadJSON      jsontypes.Normalized `tfsdk:"alert_read_json"`
	ManagedBy          types.String         `tfsdk:"managed_by"`
}

// alertETagKey is the private-state key holding the workflow's ETag as last
// read, which an update sends as If-Match: a publish made since that read (in
// the dashboard, or by another client) answers 412 and nothing is written.
const alertETagKey = "etag"

func NewAlertResource() resource.Resource {
	return &alertResource{}
}

func (r *alertResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_alert"
}

func (r *alertResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a FiveNines alert in the alert page's format: what fires, on what, who is paged and when, the reminders and the recovery, as one JSON document. Each change publishes a new version of the alert. An alert is a workflow on the server: fivenines_workflow manages the same object in the graph format (nodes and edges), and the two must not manage one alert together.",
		Attributes: map[string]schema.Attribute{
			"id": schema.Int64Attribute{
				Description: "The alert's id (a workflow id).",
				Computed:    true,
				PlanModifiers: []planmodifier.Int64{
					int64planmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Description: "Name of the alert.",
				Required:    true,
			},
			"alert_json": schema.StringAttribute{
				Description: "The alert, in the format a workflow version's `alert` reads (GET /api/v1/workflows/{id}/versions/{version_id}), as jsonencode() or file() gives it. Every value written must read back unchanged, or the apply fails with `Not kept as sent: <path>`. What is left out (ids, defaults) is filled in by the server: alert_read_json shows it. The value stays as configured while every configured value is still in what the server reads back; when one is not (the alert was edited in the dashboard), or when the server's read back changed since the last refresh (a destination added there), the state takes the read back, and the plan shows the difference as drift. A recovery destination's `only_if_unacknowledged = false` is the default and reads back absent, which is not a difference.",
				Required:    true,
				CustomType:  jsontypes.NormalizedType{},
				Validators:  []validator.String{alertJSONObjectValidator{}},
			},
			"interval_seconds": schema.Int64Attribute{
				Description: "Evaluation interval in seconds, published with the alert. Left unset, the alert keeps the interval it has.",
				Optional:    true,
				Computed:    true,
				PlanModifiers: []planmodifier.Int64{
					int64planmodifier.UseStateForUnknown(),
				},
			},
			"active": schema.BoolAttribute{
				Description: "Whether the alert runs. Defaults to false: the alert is published, then paused. Set to true to run it.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
			},
			"status": schema.StringAttribute{
				Description: "Current status: active or paused (draft only while nothing is published). An alert archived outside Terraform (deleted in the dashboard) leaves the state at the next refresh, and the next apply creates a new one.",
				Computed:    true,
			},
			"published_version_id": schema.Int64Attribute{
				Description: "ID of the currently published version.",
				Computed:    true,
			},
			"alert_read_json": schema.StringAttribute{
				Description: "The alert as the server reads it back from the published version: alert_json with the ids and defaults the server filled in, lists in the order the server sorts them. Copy an id from here into alert_json to keep a step's identity across rewrites.",
				Computed:    true,
				CustomType:  jsontypes.NormalizedType{},
			},
			"managed_by": managedByAttribute(),
		},
	}
}

func (r *alertResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected Resource Configure Type",
			"Expected *client.Client, got unexpected type.")
		return
	}
	r.client = c
}

func (r *alertResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan alertModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	alert, d := alertBody(plan.AlertJSON)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The workflow first, as fivenines_workflow creates it: a draft with
	// nothing published, which pages nobody. The interval goes with the alert.
	workflow, err := r.client.CreateWorkflow(ctx, client.CreateWorkflowInput{
		Name:      plan.Name.ValueString(),
		ManagedBy: client.TerraformManaged(),
	})
	if err != nil {
		resp.Diagnostics.AddError("Error creating alert", err.Error())
		return
	}
	tflog.Debug(ctx, "Created the alert's workflow, publishing the alert", map[string]interface{}{"id": workflow.ID})

	_, written, _, err := r.client.WriteWorkflowAlert(ctx, workflow.ID, "", client.WriteAlertInput{
		Alert:           alert,
		IntervalSeconds: int64Ptr(plan.IntervalSeconds),
		ManagedBy:       client.TerraformManaged(),
	})
	if err != nil {
		failure := alertWriteDiagnostics(err, workflow.ID)
		// Nothing was published, so the draft runs nothing: archive it, and
		// the next apply (once the alert is fixed) starts from a clean create.
		// Only if that fails is it kept in state, tainted, so Terraform does
		// not lose track of it.
		if delErr := r.client.DeleteWorkflow(ctx, workflow.ID); delErr != nil && !client.IsNotFound(delErr) {
			failure.AddError("Error archiving the unpublished alert", delErr.Error())
			keepCreatedAlert(ctx, workflow, &plan, resp, failure)
			return
		}
		resp.Diagnostics.Append(failure...)
		return
	}

	// The publish made the draft active (as POST /publish does); under
	// `active = false` it is paused straight after, as fivenines_workflow
	// does. FiveNines-io/fivenines_server#2786 would let the write leave it
	// paused (TODOS.md).
	reconciled, etag, d := reconcileWorkflowActive(ctx, r.client, workflow.ID, plan.Active.ValueBool(), alertActivationDetail)
	if d.HasError() {
		keepCreatedAlert(ctx, workflow, &plan, resp, d)
		return
	}
	resp.Diagnostics.Append(d...)

	mapAlertToState(reconciled, &plan)
	readBack, d := r.readWrittenAlert(ctx, reconciled, writtenVersionID(written), &plan)
	if d.HasError() {
		keepCreatedAlert(ctx, reconciled, &plan, resp, d)
		return
	}
	plan.AlertReadJSON = readBack

	if d := managedByNotKeptOnCreate(fmt.Sprintf("Alert %d", workflow.ID), reconciled.ManagedBy); d.WarningsCount() > 0 {
		resp.Diagnostics.Append(d...)
		plan.ManagedBy = types.StringValue(client.ManagedByTerraform)
	}
	resp.Diagnostics.Append(setAlertETag(ctx, resp.Private, etag)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// keepCreatedAlert reports a create that failed once the alert was published
// (or could not be archived), and still records it in state, tainted: the next
// apply archives it and creates a replacement. Without state Terraform would
// lose track of an alert that may be running.
func keepCreatedAlert(ctx context.Context, w *client.Workflow, plan *alertModel, resp *resource.CreateResponse, failure diag.Diagnostics) {
	resp.Diagnostics.Append(failure...)
	mapAlertToState(w, plan)
	if plan.AlertReadJSON.IsUnknown() {
		plan.AlertReadJSON = jsontypes.NewNormalizedNull()
	}
	if plan.ManagedBy.IsUnknown() {
		plan.ManagedBy = types.StringNull()
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	resp.Diagnostics.AddWarning("Alert created but not fully configured",
		fmt.Sprintf("Alert %d exists on the server and is recorded as tainted: the next apply archives it and creates a replacement.", w.ID))
}

func (r *alertResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state alertModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	workflow, etag, err := r.client.GetWorkflow(ctx, state.ID.ValueInt64())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading alert", err.Error())
		return
	}
	// DELETE archives, and GET keeps answering 200 for an archived workflow:
	// archived is destroyed, here or in the dashboard.
	if workflow.Status == workflowStatusArchived {
		tflog.Debug(ctx, "Alert is archived, removing it from state", map[string]interface{}{"id": workflow.ID})
		resp.State.RemoveResource(ctx)
		return
	}

	mapAlertToState(workflow, &state)

	if workflow.PublishedVersionID == nil {
		// Only a create that failed half-way leaves an alert with nothing
		// published, and that one is tainted. An import has nothing to read.
		if state.AlertJSON.IsNull() {
			resp.Diagnostics.AddError("Alert has nothing published",
				fmt.Sprintf("Workflow %d has no published version, so there is no alert to import. Publish one (in the dashboard, or with fivenines_alert) first.", workflow.ID))
			return
		}
		state.AlertReadJSON = jsontypes.NewNormalizedNull()
	} else {
		version, d := r.getPublishedVersion(ctx, workflow)
		resp.Diagnostics.Append(d...)
		if resp.Diagnostics.HasError() {
			return
		}
		readBack, err := canonicalAlertJSON(version.Alert)
		if err != nil {
			resp.Diagnostics.AddError("Error reading alert", fmt.Sprintf("decoding the version's alert: %s", err))
			return
		}
		current, err := decodeAlertJSON(readBack)
		if err != nil {
			resp.Diagnostics.AddError("Error reading alert", fmt.Sprintf("decoding the version's alert: %s", err))
			return
		}

		if keep, why := keepConfiguredAlert(state.AlertJSON, state.AlertReadJSON, current); !keep {
			tflog.Info(ctx, "alert_json takes the server's read back", map[string]interface{}{"id": workflow.ID, "reason": why})
			state.AlertJSON = jsontypes.NewNormalizedValue(readBack)
		}
		state.AlertReadJSON = jsontypes.NewNormalizedValue(readBack)
	}

	resp.Diagnostics.Append(setAlertETag(ctx, resp.Private, etag)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// keepConfiguredAlert is Read's rule for alert_json: keep what the state holds
// (the configured alert) while the server still reads it as written, or take
// the server's read back. It is kept when
//
//   - every value it holds is kept in the current read back (alertKept, the
//     server's own "Not kept as sent" rule), and
//   - the current read back holds the same alert as the one recorded at the
//     last refresh or apply (alert_read_json), ids and list order aside.
//
// The first catches a value changed or removed elsewhere. The second catches
// an addition, which keeps every configured value: a destination added in the
// dashboard would otherwise never show as drift. Neither can fire on its own
// write: the server refuses a write whose values do not read back, and
// alert_read_json is the read taken after that write.
//
// Nothing in state (an import) takes the read back.
func keepConfiguredAlert(configured, lastRead jsontypes.Normalized, current map[string]any) (bool, string) {
	if configured.IsNull() || configured.IsUnknown() {
		return false, "no alert_json in state (an import)"
	}
	sent, err := decodeAlertJSON(configured.ValueString())
	if err != nil {
		return false, fmt.Sprintf("alert_json in state is not an alert: %s", err)
	}
	if at, kept := alertKept(sent, current); !kept {
		if at == "" {
			at = "the alert"
		}
		return false, fmt.Sprintf("%s is no longer read back as configured", at)
	}
	if lastRead.IsNull() || lastRead.IsUnknown() {
		return true, ""
	}
	last, err := decodeAlertJSON(lastRead.ValueString())
	if err != nil {
		return true, ""
	}
	if !alertReadsAlike(last, current) {
		return false, "the server's read back changed since the last refresh"
	}
	return true, ""
}

func (r *alertResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state alertModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.ID.ValueInt64()
	etag, d := alertETag(ctx, req.Private)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The name, and the mark of an alert not marked yet (imported, or written
	// by an earlier provider), go through PATCH; its answer's ETag is the one
	// the alert write below sends.
	if !plan.Name.Equal(state.Name) || state.ManagedBy.ValueString() != client.ManagedByTerraform {
		_, next, err := r.client.UpdateWorkflowIfMatch(ctx, id, etag, client.UpdateWorkflowInput{
			Name:      stringPtr(plan.Name),
			ManagedBy: client.TerraformManaged(),
		})
		if err != nil {
			resp.Diagnostics.Append(alertWriteDiagnostics(err, id)...)
			return
		}
		if next != "" {
			etag = next
		}
	}

	alertChanged, d := alertNeedsWrite(ctx, plan.AlertJSON, state.AlertJSON)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	intervalChanged := !plan.IntervalSeconds.IsUnknown() && !plan.IntervalSeconds.IsNull() &&
		!plan.IntervalSeconds.Equal(state.IntervalSeconds)

	// The version this apply leaves published: the one it writes, or else the
	// one the state holds. Never whatever is published when the apply ends.
	expected := optionalInt64Value(state.PublishedVersionID)
	if alertChanged || intervalChanged {
		alert, d := alertBody(plan.AlertJSON)
		resp.Diagnostics.Append(d...)
		if resp.Diagnostics.HasError() {
			return
		}
		tflog.Debug(ctx, "Publishing the alert", map[string]interface{}{"id": id})
		_, written, _, err := r.client.WriteWorkflowAlert(ctx, id, etag, client.WriteAlertInput{
			Alert:           alert,
			IntervalSeconds: int64Ptr(plan.IntervalSeconds),
			ManagedBy:       client.TerraformManaged(),
		})
		if err != nil {
			resp.Diagnostics.Append(alertWriteDiagnostics(err, id)...)
			return
		}
		expected = writtenVersionID(written)
	}

	workflow, etag, d := reconcileWorkflowActive(ctx, r.client, id, plan.Active.ValueBool(), alertActivationDetail)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}

	mapAlertToState(workflow, &plan)
	readBack, d := r.readWrittenAlert(ctx, workflow, expected, &plan)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.AlertReadJSON = readBack

	resp.Diagnostics.Append(managedByNotKept(fmt.Sprintf("Alert %d", id), workflow.ManagedBy)...)
	resp.Diagnostics.Append(setAlertETag(ctx, resp.Private, etag)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *alertResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state alertModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Deleting alert", map[string]interface{}{"id": state.ID.ValueInt64()})
	if err := r.client.DeleteWorkflow(ctx, state.ID.ValueInt64()); err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Error deleting alert", err.Error())
	}
}

// ImportState takes the workflow id. The first refresh fills alert_json with
// the server's read back (ids and defaults included), so a configuration that
// writes less plans one in-place update of alert_json, which publishes it once.
func (r *alertResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id, err := strconv.ParseInt(req.ID, 10, 64)
	if err != nil {
		resp.Diagnostics.AddError("Invalid ID", fmt.Sprintf("Cannot parse %q as an alert (workflow) id: %s", req.ID, err))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), types.Int64Value(id))...)
}

// getPublishedVersion reads the workflow's published version and refuses one
// the alert page cannot read: that workflow is fivenines_workflow's.
func (r *alertResource) getPublishedVersion(ctx context.Context, w *client.Workflow) (*client.WorkflowVersion, diag.Diagnostics) {
	return r.getVersion(ctx, w.ID, *w.PublishedVersionID)
}

// getVersion reads one version of the alert, refused as getPublishedVersion
// says.
func (r *alertResource) getVersion(ctx context.Context, id, versionID int64) (*client.WorkflowVersion, diag.Diagnostics) {
	var diags diag.Diagnostics
	version, err := r.client.GetWorkflowVersion(ctx, id, versionID)
	if err != nil {
		diags.AddError("Error reading alert", fmt.Sprintf("reading version %d: %s", versionID, err))
		return nil, diags
	}
	if !version.HasAlert() {
		diags.Append(alertRefusalDiagnostic(id, version))
		return nil, diags
	}
	return version, diags
}

// writtenVersionID is the id of the version an alert write published, or nil
// when its answer names none (readWrittenAlert then falls back to the
// workflow's published version).
func writtenVersionID(v *client.WorkflowVersion) *int64 {
	if v == nil || v.ID == 0 {
		return nil
	}
	id := v.ID
	return &id
}

func optionalInt64Value(v types.Int64) *int64 {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	id := v.ValueInt64()
	return &id
}

// readWrittenAlert is the alert of the version this apply leaves published
// (`expected`: the one it wrote, or the one the state held), canonically
// encoded, for alert_read_json; the model's published_version_id names it.
// Read from the version endpoint rather than taken from the write's answer, so
// the next refresh compares like with like.
//
// It is never simply what is published when the apply ends: someone may have
// published between the write and the read (or since the refresh, when the
// apply writes no alert), and recording that version as the baseline would
// hide their change from every later refresh. Recording the expected one, the
// next refresh compares the newer version with it and shows the difference as
// drift.
func (r *alertResource) readWrittenAlert(ctx context.Context, w *client.Workflow, expected *int64, m *alertModel) (jsontypes.Normalized, diag.Diagnostics) {
	var diags diag.Diagnostics
	if expected == nil {
		expected = w.PublishedVersionID
	}
	if expected == nil {
		diags.AddError("Error reading alert", fmt.Sprintf("Alert %d reads no published version after its publish.", w.ID))
		return jsontypes.NewNormalizedNull(), diags
	}
	if w.PublishedVersionID == nil || *w.PublishedVersionID != *expected {
		tflog.Info(ctx, "Another version was published during the apply; the next refresh shows it as drift",
			map[string]interface{}{"id": w.ID, "expected": *expected, "published": optionalInt64(w.PublishedVersionID).String()})
	}
	m.PublishedVersionID = types.Int64Value(*expected)
	version, d := r.getVersion(ctx, w.ID, *expected)
	diags.Append(d...)
	if diags.HasError() {
		return jsontypes.NewNormalizedNull(), diags
	}
	readBack, err := canonicalAlertJSON(version.Alert)
	if err != nil {
		diags.AddError("Error reading alert", fmt.Sprintf("decoding the version's alert: %s", err))
		return jsontypes.NewNormalizedNull(), diags
	}
	return jsontypes.NewNormalizedValue(readBack), diags
}

func alertRefusalDiagnostic(id int64, v *client.WorkflowVersion) diag.Diagnostic {
	why := "no reason given"
	if v.AlertRefusal != nil {
		why = fmt.Sprintf("alert_refusal.code %q: %s", v.AlertRefusal.Code, v.AlertRefusal.Message)
		if node := strings.TrimSpace(string(v.AlertRefusal.NodeID)); node != "" && node != "null" {
			why += fmt.Sprintf(" (node %s)", node)
		}
	}
	return diag.NewErrorDiagnostic("Workflow is not an alert",
		fmt.Sprintf("Workflow %d's published version %d does not read as an alert (%s). The alert page cannot read its graph, "+
			"so fivenines_alert cannot manage it: it belongs to fivenines_workflow, which writes the graph format.", id, v.ID, why))
}

// alertWriteDiagnostics turns a refused alert write (or metadata PATCH) into
// diagnostics: a 412 says what to do, and each line of a 422's `errors` is a
// diagnostic of its own, a "Not kept as sent" one on alert_json.
func alertWriteDiagnostics(err error, id int64) diag.Diagnostics {
	var diags diag.Diagnostics
	apiErr := client.AsAPIError(err)
	if apiErr == nil {
		diags.AddError("Error publishing alert", err.Error())
		return diags
	}
	requestID := ""
	if apiErr.RequestID != "" {
		requestID = fmt.Sprintf(" (request_id: %s)", apiErr.RequestID)
	}
	switch {
	case client.IsPreconditionFailed(err):
		diags.AddError("Alert published since the last refresh",
			fmt.Sprintf("Alert %d was published or changed (in the dashboard, or by another client) since Terraform last read it, "+
				"so nothing was written. Refresh and apply again: the plan then shows what changed.%s", id, requestID))
	case apiErr.StatusCode == 422 && len(apiErr.Errors) > 0:
		for _, line := range apiErr.Errors {
			if strings.HasPrefix(line, "Not kept as sent") {
				diags.AddAttributeError(path.Root("alert_json"), "Alert not kept as sent", line+requestID)
				continue
			}
			diags.AddError("Alert refused", line+requestID)
		}
	default:
		diags.AddError("Error publishing alert", err.Error())
	}
	return diags
}

// alertActivationDetail words a refused /activate: an alert always has a
// published version, so the reason is the server's (a notification with no
// recipient), which its errors already name.
func alertActivationDetail(err error) string {
	return err.Error()
}

// alertNeedsWrite reports whether the planned alert_json differs from the
// state's, semantically: reformatting it publishes nothing.
func alertNeedsWrite(ctx context.Context, planned, stored jsontypes.Normalized) (bool, diag.Diagnostics) {
	if stored.IsNull() || stored.IsUnknown() {
		return true, nil
	}
	same, d := planned.StringSemanticEquals(ctx, stored)
	if d.HasError() {
		return false, d
	}
	return !same, d
}

// alertBody is alert_json as the request sends it: the configured bytes, never
// re-encoded, since the server compares every value sent with its read back.
func alertBody(v jsontypes.Normalized) (json.RawMessage, diag.Diagnostics) {
	var diags diag.Diagnostics
	if v.IsNull() || v.IsUnknown() {
		diags.AddAttributeError(path.Root("alert_json"), "Value is not known at apply time",
			"alert_json is published as written, so it has to be known when the alert is written.")
		return nil, diags
	}
	if _, err := decodeAlertJSON(v.ValueString()); err != nil {
		diags.AddAttributeError(path.Root("alert_json"), "Invalid alert_json", err.Error())
		return nil, diags
	}
	return json.RawMessage(v.ValueString()), diags
}

func mapAlertToState(w *client.Workflow, m *alertModel) {
	m.ID = types.Int64Value(w.ID)
	m.Name = types.StringValue(w.Name)
	m.IntervalSeconds = optionalInt64(w.IntervalSeconds)
	m.Status = types.StringValue(w.Status)
	m.Active = types.BoolValue(w.Status == "active")
	m.PublishedVersionID = optionalInt64(w.PublishedVersionID)
	m.ManagedBy = optionalString(w.ManagedBy)
}

// privateState is the part of the framework's private state the alert uses;
// Create, Read and Update responses each carry one.
type privateState interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

type privateStateReader interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
}

func setAlertETag(ctx context.Context, p privateState, etag string) diag.Diagnostics {
	if p == nil || etag == "" {
		return nil
	}
	encoded, err := json.Marshal(etag)
	if err != nil {
		var diags diag.Diagnostics
		diags.AddError("Error recording the alert's ETag", err.Error())
		return diags
	}
	return p.SetKey(ctx, alertETagKey, encoded)
}

// alertETag is the ETag recorded at the last refresh or apply, "" when none
// is (the update then writes without If-Match).
func alertETag(ctx context.Context, p privateStateReader) (string, diag.Diagnostics) {
	if p == nil {
		return "", nil
	}
	raw, diags := p.GetKey(ctx, alertETagKey)
	if diags.HasError() || len(raw) == 0 {
		return "", diags
	}
	var etag string
	if err := json.Unmarshal(raw, &etag); err != nil {
		return "", nil
	}
	return etag, diags
}

// alertJSONObjectValidator refuses an alert_json that is not a JSON object at
// plan time, before anything is created.
type alertJSONObjectValidator struct{}

func (alertJSONObjectValidator) Description(context.Context) string {
	return "must be a JSON object"
}

func (v alertJSONObjectValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (alertJSONObjectValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if _, err := decodeAlertJSON(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid alert_json",
			fmt.Sprintf("alert_json must be one JSON object, the alert as a version's `alert` reads: %s", err))
	}
}
