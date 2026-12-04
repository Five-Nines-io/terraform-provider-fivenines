package resources

import (
	"context"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

var (
	_ resource.Resource                = &networkDeviceResource{}
	_ resource.ResourceWithImportState = &networkDeviceResource{}
	_ resource.ResourceWithModifyPlan  = &networkDeviceResource{}
)

type networkDeviceResource struct {
	client *client.Client
}

type networkDeviceModel struct {
	ID                  types.String `tfsdk:"id"`
	Name                types.String `tfsdk:"name"`
	IPAddress           types.String `tfsdk:"ip_address"`
	PollingHostID       types.String `tfsdk:"polling_host_id"`
	DeviceType          types.String `tfsdk:"device_type"`
	PollingInterval     types.Int64  `tfsdk:"polling_interval"`
	SNMPVersion         types.String `tfsdk:"snmp_version"`
	SNMPCommunity       types.String `tfsdk:"snmp_community"`
	SNMPUsername        types.String `tfsdk:"snmp_username"`
	SNMPSecurityLevel   types.String `tfsdk:"snmp_security_level"`
	SNMPAuthProtocol    types.String `tfsdk:"snmp_auth_protocol"`
	SNMPAuthPassword    types.String `tfsdk:"snmp_auth_password"`
	SNMPPrivProtocol    types.String `tfsdk:"snmp_priv_protocol"`
	SNMPPrivPassword    types.String `tfsdk:"snmp_priv_password"`
	MaintenanceMode     types.Bool   `tfsdk:"maintenance_mode"`
	Status              types.String `tfsdk:"status"`
	NotPolledReason     types.String `tfsdk:"not_polled_reason"`
	Vendor              types.String `tfsdk:"vendor"`
	Model               types.String `tfsdk:"model"`
	SysName             types.String `tfsdk:"sys_name"`
	LastPolledAt        types.String `tfsdk:"last_polled_at"`
	ConsecutiveFailures types.Int64  `tfsdk:"consecutive_failures"`
	LastErrorType       types.String `tfsdk:"last_error_type"`
	LastErrorMessage    types.String `tfsdk:"last_error_message"`
	CreatedAt           types.String `tfsdk:"created_at"`
	UpdatedAt           types.String `tfsdk:"updated_at"`
}

func NewNetworkDeviceResource() resource.Resource {
	return &networkDeviceResource{}
}

func (r *networkDeviceResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_network_device"
}

func (r *networkDeviceResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a FiveNines network device (SNMP monitoring).\n\n" +
			"SNMP credentials are not verified on create or update — the API stores them " +
			"without running a connectivity test, so a successful apply does not mean the " +
			"device is reachable. To confirm reachability, re-read the device after apply " +
			"(`terraform refresh`, or the next plan) until `last_polled_at` advances, then " +
			"check `status`, `consecutive_failures` and `last_error_type` / " +
			"`last_error_message`.\n\n" +
			"Destroying a device waits for the deletion to finish. The API answers 202 and removes " +
			"the device asynchronously, so the provider polls until it is gone (up to five minutes) " +
			"before releasing state.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "Unique identifier (UUID).",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Description: "Name of the network device.",
				Required:    true,
			},
			"ip_address": schema.StringAttribute{
				Description: "IP address of the device.",
				Required:    true,
			},
			"polling_host_id": schema.StringAttribute{
				Description: "UUID of the instance to poll from. If omitted, polling is done from the FiveNines cloud.",
				Optional:    true,
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"device_type": schema.StringAttribute{
				Description: "Type of device (e.g., switch, router, firewall, other).",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString("other"),
			},
			"polling_interval": schema.Int64Attribute{
				Description: "Polling interval in seconds (10-3600).",
				Optional:    true,
				Computed:    true,
				Default:     int64default.StaticInt64(60),
				Validators: []validator.Int64{
					int64validator.Between(10, 3600),
				},
			},
			"snmp_version": schema.StringAttribute{
				Description: "SNMP version (v2c or v3). Optional: the API requires only `name` and `ip_address`, and whatever it reports back settles into state.",
				Optional:    true,
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
				Validators: []validator.String{
					stringvalidator.OneOf("v2c", "v3"),
				},
			},
			"snmp_community": schema.StringAttribute{
				Description: "SNMP community string (required for v2c). Write-only: not returned by the API. Dropping " +
					"it from the configuration keeps the stored value, except when `ip_address` or `snmp_version` " +
					"change: the API then requires it again, so set it in the configuration that makes the change.",
				Optional:  true,
				Sensitive: true,
			},
			"snmp_username": schema.StringAttribute{
				Description: "SNMPv3 username. Omit it to clear it server-side.",
				Optional:    true,
				Sensitive:   true,
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"snmp_security_level": schema.StringAttribute{
				Description: "SNMPv3 security level.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString("no_auth_no_priv"),
				Validators: []validator.String{
					stringvalidator.OneOf("no_auth_no_priv", "auth_no_priv", "auth_priv"),
				},
			},
			"snmp_auth_protocol": schema.StringAttribute{
				Description: "SNMPv3 authentication protocol.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString("md5"),
				Validators: []validator.String{
					stringvalidator.OneOf("md5", "sha"),
				},
			},
			"snmp_auth_password": schema.StringAttribute{
				Description: "SNMPv3 authentication password. Write-only: not returned by the API. Dropping it from " +
					"the configuration keeps the stored value, except when `ip_address`, `snmp_version` or " +
					"`snmp_security_level` change: the API then requires it again (while the security level uses " +
					"it), so set it in the configuration that makes the change.",
				Optional:  true,
				Sensitive: true,
			},
			"snmp_priv_protocol": schema.StringAttribute{
				Description: "SNMPv3 privacy protocol.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString("des"),
				Validators: []validator.String{
					stringvalidator.OneOf("des", "aes"),
				},
			},
			"snmp_priv_password": schema.StringAttribute{
				Description: "SNMPv3 privacy password. Write-only: not returned by the API. Dropping it from the " +
					"configuration keeps the stored value, except when `ip_address`, `snmp_version` or " +
					"`snmp_security_level` change: the API then requires it again (while the security level is " +
					"`auth_priv`), so set it in the configuration that makes the change.",
				Optional:  true,
				Sensitive: true,
			},
			"maintenance_mode": schema.BoolAttribute{
				Description: "Whether the device is in maintenance mode.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
			},
			"status": schema.StringAttribute{
				Description: "Current status (up, down, unknown, unreachable). Flips to `unreachable` after 3 consecutive failed polls.",
				Computed:    true,
			},
			"not_polled_reason": schema.StringAttribute{
				Description: "Why nothing is polling the device right now, or null while it is being polled. When it " +
					"is set, `status` is the last poll's result and stale. `unassigned`: no polling host. " +
					"`host_not_reporting`: the polling host is disabled, has never checked in, or has gone silent. " +
					"`host_in_maintenance`: the polling host is in maintenance and silent. `snmp_tools_missing`: " +
					"the agent on the polling host reports no net-snmp. `poll_overdue`: nothing blocks a poll, yet " +
					"no successful result arrived in time. Like `status`, it changes on its own, and a refresh " +
					"records the new value without planning a change.",
				Computed: true,
			},
			"vendor": schema.StringAttribute{
				Description: "Detected vendor.",
				Computed:    true,
			},
			"model": schema.StringAttribute{
				Description: "Detected model.",
				Computed:    true,
			},
			"sys_name": schema.StringAttribute{
				Description: "SNMP sysName.",
				Computed:    true,
			},
			"last_polled_at": schema.StringAttribute{
				Description: "Last poll timestamp.",
				Computed:    true,
			},
			"consecutive_failures": schema.Int64Attribute{
				Description: "Number of failed polls in a row. Reset to 0 on the next successful poll; `status` flips to `unreachable` at 3.",
				Computed:    true,
			},
			"last_error_type": schema.StringAttribute{
				Description: "Category of the most recent polling failure as reported by the polling agent (e.g. `timeout`). Null once a poll succeeds.",
				Computed:    true,
			},
			"last_error_message": schema.StringAttribute{
				Description: "The polling agent's error detail for the most recent failed attempt, truncated at 500 characters. Null once a poll succeeds.",
				Computed:    true,
			},
			"created_at": schema.StringAttribute{
				Description: "Creation timestamp.",
				Computed:    true,
			},
			"updated_at": schema.StringAttribute{
				Description: "Last update timestamp.",
				Computed:    true,
			},
		},
	}
}

// ModifyPlan refuses, at plan time, an update that re-aims the device while
// the configuration drops a secret it presents and state holds. The API
// refuses that update with a 422 (see credential_reentry.go), so the plan
// says so first, naming what to put back.
//
// It follows NetworkDevice on the server, secret by secret:
//   - which secrets are in use is read from the PLANNED version and level
//     (credentials_in_use): the community on anything but v3, the auth
//     password on v3 auth_no_priv, both passwords on v3 auth_priv, nothing on
//     v3 no_auth_no_priv;
//   - the triggers are ip_address, snmp_version and snmp_security_level, but
//     a new spelling of the same address is no change (equivalent_change?,
//     canonicalPollAddress here), and the level is no change unless the
//     device is v3 before or after. A device that presents the community is
//     not v3 after the save, so for the community the level only ever moves
//     with the version: its triggers are the address and the version.
//
// Stored is what state can see: the secret the last apply sent. One set
// outside Terraform, or on an imported device, is left to the server's 422.
func (r *networkDeviceResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var plan, state, config networkDeviceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Which secrets go is unknowable until the version is known.
	if plan.SNMPVersion.IsUnknown() {
		return
	}

	var changed []string
	if !plan.IPAddress.IsUnknown() && !state.IPAddress.IsUnknown() &&
		canonicalPollAddress(plan.IPAddress.ValueString()) != canonicalPollAddress(state.IPAddress.ValueString()) {
		changed = append(changed, "ip_address")
	}
	if changedString(plan.SNMPVersion, state.SNMPVersion) {
		changed = append(changed, "snmp_version")
	}

	if plan.SNMPVersion.ValueString() != "v3" {
		if len(changed) > 0 && droppedSecret(config.SNMPCommunity, heldSecret(state.SNMPCommunity)) {
			resp.Diagnostics.AddError(credentialReentrySummary, credentialReentryDetail("network device", changed,
				[]string{"snmp_community"}, []string{"ip_address", "snmp_version"}, ""))
		}
		return
	}

	if plan.SNMPSecurityLevel.IsUnknown() {
		return
	}
	// The device is v3 after the save, so a level change always counts.
	if changedString(plan.SNMPSecurityLevel, state.SNMPSecurityLevel) {
		changed = append(changed, "snmp_security_level")
	}
	if len(changed) == 0 {
		return
	}

	var inUse []string
	switch plan.SNMPSecurityLevel.ValueString() {
	case "auth_no_priv":
		inUse = []string{"snmp_auth_password"}
	case "auth_priv":
		inUse = []string{"snmp_auth_password", "snmp_priv_password"}
	}
	held := map[string]struct{ config, state types.String }{
		"snmp_auth_password": {config.SNMPAuthPassword, state.SNMPAuthPassword},
		"snmp_priv_password": {config.SNMPPrivPassword, state.SNMPPrivPassword},
	}
	var dropped []string
	for _, secret := range inUse {
		if droppedSecret(held[secret].config, heldSecret(held[secret].state)) {
			dropped = append(dropped, secret)
		}
	}
	if len(dropped) == 0 {
		return
	}

	resp.Diagnostics.AddError(credentialReentrySummary, credentialReentryDetail("network device", changed, dropped,
		[]string{"ip_address", "snmp_version", "snmp_security_level"}, ""))
}

func (r *networkDeviceResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected Resource Configure Type", "Expected *client.Client.")
		return
	}
	r.client = c
}

func (r *networkDeviceResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan networkDeviceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	input := client.CreateNetworkDeviceInput{
		Name:      plan.Name.ValueString(),
		IPAddress: plan.IPAddress.ValueString(),
	}
	if !plan.PollingHostID.IsNull() && !plan.PollingHostID.IsUnknown() {
		v := plan.PollingHostID.ValueString()
		input.PollingHostID = &v
	}
	if !plan.DeviceType.IsNull() && !plan.DeviceType.IsUnknown() {
		input.DeviceType = plan.DeviceType.ValueString()
	}
	if !plan.PollingInterval.IsNull() && !plan.PollingInterval.IsUnknown() {
		v := int(plan.PollingInterval.ValueInt64())
		input.PollingInterval = &v
	}
	if !plan.SNMPVersion.IsNull() && !plan.SNMPVersion.IsUnknown() {
		input.SNMPVersion = plan.SNMPVersion.ValueString()
	}
	if !plan.SNMPCommunity.IsNull() {
		input.SNMPCommunity = plan.SNMPCommunity.ValueString()
	}
	if !plan.SNMPUsername.IsNull() {
		input.SNMPUsername = plan.SNMPUsername.ValueString()
	}
	if !plan.SNMPSecurityLevel.IsNull() {
		input.SNMPSecurityLevel = plan.SNMPSecurityLevel.ValueString()
	}
	if !plan.SNMPAuthProtocol.IsNull() {
		input.SNMPAuthProtocol = plan.SNMPAuthProtocol.ValueString()
	}
	if !plan.SNMPAuthPassword.IsNull() {
		input.SNMPAuthPassword = plan.SNMPAuthPassword.ValueString()
	}
	if !plan.SNMPPrivProtocol.IsNull() {
		input.SNMPPrivProtocol = plan.SNMPPrivProtocol.ValueString()
	}
	if !plan.SNMPPrivPassword.IsNull() {
		input.SNMPPrivPassword = plan.SNMPPrivPassword.ValueString()
	}

	tflog.Debug(ctx, "Creating network device", map[string]interface{}{"name": input.Name})

	device, err := r.client.CreateNetworkDevice(ctx, input)
	if err != nil {
		resp.Diagnostics.AddError("Error creating network device", err.Error())
		return
	}

	// Handle maintenance mode if requested. The endpoint returns the updated
	// device, so no follow-up GET is needed.
	if plan.MaintenanceMode.ValueBool() {
		entered, err := r.client.EnterMaintenanceNetworkDevice(ctx, device.ID)
		if err != nil {
			// The device already exists server-side. Terraform taints a resource
			// whose Create errors with state set, so the next apply replaces it —
			// that still beats writing no state, which would leak this device and
			// create a second one on the next apply.
			mapNetworkDeviceToState(device, &plan)
			resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
			resp.Diagnostics.AddError("Error entering maintenance mode after creation",
				"The device was created but could not be put into maintenance mode. It is recorded as "+
					"tainted, so the next apply will destroy and recreate it.\n\n"+err.Error())
			return
		}
		device = entered
	}

	mapNetworkDeviceToState(device, &plan)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *networkDeviceResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state networkDeviceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	device, _, err := r.client.GetNetworkDevice(ctx, state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading network device", err.Error())
		return
	}

	mapNetworkDeviceToState(device, &state)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *networkDeviceResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan networkDeviceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var state networkDeviceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.ID.ValueString()

	// Two policies here, and the difference lives in the struct tags, not in
	// these call sites — every line below looks identical:
	//   clears on nil  — polling_host_id, snmp_username (Optional-only, ours)
	//   preserves nil  — snmp_community, snmp_auth_password, snmp_priv_password
	//                    (write-only, blank-means-keep server-side) and the
	//                    defaulted attributes.
	input := client.UpdateNetworkDeviceInput{
		Name:              stringPtr(plan.Name),
		IPAddress:         stringPtr(plan.IPAddress),
		PollingHostID:     stringPtr(plan.PollingHostID),
		DeviceType:        stringPtr(plan.DeviceType),
		PollingInterval:   intPtr(plan.PollingInterval),
		SNMPVersion:       stringPtr(plan.SNMPVersion),
		SNMPCommunity:     stringPtr(plan.SNMPCommunity),
		SNMPUsername:      stringPtr(plan.SNMPUsername),
		SNMPSecurityLevel: stringPtr(plan.SNMPSecurityLevel),
		SNMPAuthProtocol:  stringPtr(plan.SNMPAuthProtocol),
		SNMPAuthPassword:  stringPtr(plan.SNMPAuthPassword),
		SNMPPrivProtocol:  stringPtr(plan.SNMPPrivProtocol),
		SNMPPrivPassword:  stringPtr(plan.SNMPPrivPassword),
	}

	// ETag retry loop
	var device *client.NetworkDevice
	for attempt := 0; attempt < 3; attempt++ {
		_, etag, err := r.client.GetNetworkDevice(ctx, id)
		if err != nil {
			resp.Diagnostics.AddError("Error reading network device for update", err.Error())
			return
		}
		device, err = r.client.UpdateNetworkDevice(ctx, id, etag, input)
		if err != nil {
			if client.IsPreconditionFailed(err) && attempt < 2 {
				tflog.Debug(ctx, "ETag mismatch on network device update, retrying", map[string]interface{}{"attempt": attempt + 1})
				continue
			}
			resp.Diagnostics.AddError("Error updating network device", err.Error())
			return
		}
		break
	}

	// Handle maintenance mode transitions. Both endpoints return the updated
	// device, so it stays the authoritative copy of the final state.
	wantMaintenance := plan.MaintenanceMode.ValueBool()
	if wantMaintenance && !device.MaintenanceMode {
		updated, err := r.client.EnterMaintenanceNetworkDevice(ctx, id)
		if err != nil {
			resp.Diagnostics.AddError("Error entering maintenance mode", err.Error())
			return
		}
		device = updated
	} else if !wantMaintenance && device.MaintenanceMode {
		updated, err := r.client.ExitMaintenanceNetworkDevice(ctx, id)
		if err != nil {
			resp.Diagnostics.AddError("Error exiting maintenance mode", err.Error())
			return
		}
		device = updated
	}

	mapNetworkDeviceToState(device, &plan)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *networkDeviceResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state networkDeviceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.ID.ValueString()
	tflog.Debug(ctx, "Deleting network device", map[string]interface{}{"id": id})

	accepted, err := r.client.DeleteNetworkDevice(ctx, id)
	if err != nil {
		if client.IsNotFound(err) {
			return
		}
		resp.Diagnostics.AddError("Error deleting network device", err.Error())
		return
	}

	// Device deletion is asynchronous too (202).
	if accepted {
		tflog.Debug(ctx, "Waiting for asynchronous network device deletion", map[string]interface{}{"id": id})
		if err := r.client.WaitForNetworkDeviceDeletion(ctx, id, client.AsyncDeletionTimeout); err != nil {
			resp.Diagnostics.AddError("Error waiting for network device deletion", err.Error())
		}
	}
}

func (r *networkDeviceResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func mapNetworkDeviceToState(d *client.NetworkDevice, state *networkDeviceModel) {
	state.ID = types.StringValue(d.ID)
	state.Name = types.StringValue(d.Name)
	state.IPAddress = types.StringValue(d.IPAddress)
	// Optional-only: "" and null both mean unset, and "" is not a legal config
	// value, so collapse both or an API "" fails the apply against a null plan.
	state.PollingHostID = optionalNonEmptyString(d.PollingHostID)
	// Attributes with a schema default keep the planned value when the API
	// leaves them null, so a v2c device doesn't wipe its defaults to null.
	state.DeviceType = stringOrKeep(d.DeviceType, state.DeviceType)
	state.PollingInterval = types.Int64Value(int64(d.PollingInterval))
	state.SNMPVersion = stringOrKeep(d.SNMPVersion, state.SNMPVersion)
	// snmp_username has no default and is not Computed, so the config owns it:
	// keeping the prior value on a null would hide an out-of-band change forever
	// instead of letting the next plan repair it.
	state.SNMPUsername = optionalNonEmptyString(d.SNMPUsername)
	state.SNMPSecurityLevel = stringOrKeep(d.SNMPSecurityLevel, state.SNMPSecurityLevel)
	state.SNMPAuthProtocol = stringOrKeep(d.SNMPAuthProtocol, state.SNMPAuthProtocol)
	state.SNMPPrivProtocol = stringOrKeep(d.SNMPPrivProtocol, state.SNMPPrivProtocol)
	// Write-only fields (community, auth_password, priv_password) are NOT
	// returned by the API, so we preserve whatever the user set in config.
	state.MaintenanceMode = types.BoolValue(d.MaintenanceMode)
	state.Status = optionalString(d.Status)
	state.NotPolledReason = optionalString(d.NotPolledReason)
	state.Vendor = optionalString(d.Vendor)
	state.Model = optionalString(d.Model)
	state.SysName = optionalString(d.SysName)
	state.LastPolledAt = optionalString(d.LastPolledAt)
	state.ConsecutiveFailures = types.Int64Value(int64(d.ConsecutiveFailures))
	state.LastErrorType = optionalString(d.LastErrorType)
	state.LastErrorMessage = optionalString(d.LastErrorMessage)
	state.CreatedAt = types.StringValue(d.CreatedAt)
	state.UpdatedAt = types.StringValue(d.UpdatedAt)
}
