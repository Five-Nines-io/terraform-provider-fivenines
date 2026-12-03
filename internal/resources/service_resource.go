package resources

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

var (
	_ resource.Resource                = &serviceResource{}
	_ resource.ResourceWithImportState = &serviceResource{}
	_ resource.ResourceWithMoveState   = &serviceResource{}
)

// serviceResource manages a service: the many-to-many container the API used
// to call a host group.
type serviceResource struct {
	client *client.Client

	// providerClient reaches the client the provider was configured with.
	// MoveState needs the API to turn a host group's integer id into the
	// service's uuid, and the framework (v1.12) calls MoveState on a resource it
	// never configures, so r.client is nil there. Nil in unit tests that build
	// the resource directly.
	providerClient func() *client.Client
}

type serviceModel struct {
	ID               types.String `tfsdk:"id"`
	Name             types.String `tfsdk:"name"`
	Description      types.String `tfsdk:"description"`
	HostIDs          types.Set    `tfsdk:"host_ids"`
	UptimeMonitorIDs types.Set    `tfsdk:"uptime_monitor_ids"`
	TaskIDs          types.Set    `tfsdk:"task_ids"`
	NetworkDeviceIDs types.Set    `tfsdk:"network_device_ids"`
	HostGroupID      types.Int64  `tfsdk:"host_group_id"`
	CreatedAt        types.String `tfsdk:"created_at"`
	UpdatedAt        types.String `tfsdk:"updated_at"`
}

// NewServiceResource builds an unwired resource: MoveState cannot reach the
// API from it. The provider registers ServiceResourceFactory instead.
func NewServiceResource() resource.Resource {
	return &serviceResource{}
}

// ServiceResourceFactory returns the constructor the provider registers,
// carrying a way back to the provider's configured client for MoveState.
func ServiceResourceFactory(providerClient func() *client.Client) func() resource.Resource {
	return func() resource.Resource {
		return &serviceResource{providerClient: providerClient}
	}
}

// lowercaseUUID matches an id the way the API serializes it. The API answers
// lowercase, so an uppercase id in a member list would be stored and read back
// in a different spelling, and the set would never converge.
var lowercaseUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// uuidSetElements is the element check every member list and service_ids
// share. Its most useful catch is a host group's integer id passed where a
// uuid belongs, the obvious mistake while migrating.
func uuidSetElements() validator.Set {
	return setvalidator.ValueStringsAre(stringvalidator.RegexMatches(lowercaseUUID,
		"must be a lowercase UUID, the form the API returns ids in"))
}

// memberSetAttribute is one of the four member lists. Optional+Computed: an
// unset list is not sent, so a membership written elsewhere (an instance's
// service_ids, the dashboard) is left alone and read back without a diff.
func memberSetAttribute(kind, source string) schema.SetAttribute {
	return schema.SetAttribute{
		Description: fmt.Sprintf("IDs (UUIDs) of the %s in this service. Setting it replaces that membership "+
			"on every apply, and `[]` empties it. Left unset, Terraform does not manage it: it reads back "+
			"what the service holds and never sends it, and removing it from the configuration leaves "+
			"the membership as it is rather than emptying it. Only the %s the API key can reach are "+
			"written: an id from another organization, or outside the key's reach, is dropped, and a "+
			"member the key cannot reach is kept. Get the ids from `%s`.", kind, kind, source),
		ElementType: types.StringType,
		Optional:    true,
		Computed:    true,
		Validators:  []validator.Set{uuidSetElements()},
		PlanModifiers: []planmodifier.Set{
			setplanmodifier.UseStateForUnknown(),
		},
	}
}

func (r *serviceResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_service"
}

func (r *serviceResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	hostIDs := memberSetAttribute("instances", "fivenines_instance.<name>.id")
	hostIDs.Description += " Write a host's membership from ONE side only: either here, or with " +
		"`fivenines_instance.service_ids`, never both for the same pair, or the two resources " +
		"undo each other's write on every apply."

	resp.Schema = schema.Schema{
		Description: "Manages a FiveNines service: a named container of instances, uptime monitors, " +
			"tasks and network devices, and what the API used to call a host group. Membership is " +
			"many-to-many, so a resource can be in several services. Services are listed by name. A " +
			"service deleted outside Terraform is treated as removed and recreated on the next apply. " +
			"Deleting a service removes its members from it and never deletes them.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "Unique identifier (UUID).",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Description: "Name of the service. Up to 50 characters, unique per organization (case-insensitive).",
				Required:    true,
				Validators: []validator.String{
					stringvalidator.UTF8LengthBetween(1, 50),
				},
			},
			"description": schema.StringAttribute{
				Description: "Free-form description. Up to 500 characters. Removing it clears the value. " +
					"An empty description reads as unset, so leave it out rather than set it to \"\".",
				Optional: true,
				Validators: []validator.String{
					stringvalidator.UTF8LengthBetween(1, 500),
				},
			},
			"host_ids":           hostIDs,
			"uptime_monitor_ids": memberSetAttribute("uptime monitors", "fivenines_uptime_monitor.<name>.id"),
			"task_ids":           memberSetAttribute("tasks", "fivenines_task.<name>.id"),
			"network_device_ids": memberSetAttribute("network devices", "fivenines_network_device.<name>.id"),
			"host_group_id": schema.Int64Attribute{
				Description: "Read-only and deprecated: the integer id this service answers to on the " +
					"deprecated host group API, which is the id a `fivenines_host_group` resource held. " +
					"Published for one release so an existing host group state can be joined to this " +
					"resource (see the migration section). Null once the API stops reporting it.",
				Computed: true,
				PlanModifiers: []planmodifier.Int64{
					int64planmodifier.UseStateForUnknown(),
				},
			},
			"created_at": schema.StringAttribute{
				Description: "Creation timestamp.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"updated_at": schema.StringAttribute{
				Description: "Last update timestamp. A rename and any membership change move it.",
				Computed:    true,
			},
		},
	}
}

func (r *serviceResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

// serviceMemberAttr pairs a member list attribute with the field of the model,
// the input and the API answer it maps to.
type serviceMemberAttr struct {
	name  string
	model func(*serviceModel) *types.Set
	input func(*client.ServiceInput) **[]string
	api   func(*client.Service) []string
}

// serviceMemberAttrs lists the four member lists, so create, update and settle
// walk them in one place.
var serviceMemberAttrs = []serviceMemberAttr{
	{"host_ids",
		func(m *serviceModel) *types.Set { return &m.HostIDs },
		func(in *client.ServiceInput) **[]string { return &in.HostIDs },
		func(s *client.Service) []string { return s.HostIDs }},
	{"uptime_monitor_ids",
		func(m *serviceModel) *types.Set { return &m.UptimeMonitorIDs },
		func(in *client.ServiceInput) **[]string { return &in.UptimeMonitorIDs },
		func(s *client.Service) []string { return s.UptimeMonitorIDs }},
	{"task_ids",
		func(m *serviceModel) *types.Set { return &m.TaskIDs },
		func(in *client.ServiceInput) **[]string { return &in.TaskIDs },
		func(s *client.Service) []string { return s.TaskIDs }},
	{"network_device_ids",
		func(m *serviceModel) *types.Set { return &m.NetworkDeviceIDs },
		func(in *client.ServiceInput) **[]string { return &in.NetworkDeviceIDs },
		func(s *client.Service) []string { return s.NetworkDeviceIDs }},
}

// serviceInput builds the write body. A member list is sent only when the
// configuration sets it: the plan holds the prior state for an unset list
// (UseStateForUnknown), and sending that back would rewrite a membership
// another resource, or the dashboard, owns.
func serviceInput(ctx context.Context, plan, config *serviceModel) (client.ServiceInput, diag.Diagnostics) {
	var diags diag.Diagnostics
	input := client.ServiceInput{
		Name:        plan.Name.ValueString(),
		Description: stringPtr(plan.Description),
	}
	for _, a := range serviceMemberAttrs {
		ids, d := configuredIDs(ctx, *a.model(config), *a.model(plan))
		diags.Append(d...)
		*a.input(&input) = ids
	}
	return input, diags
}

// configuredIDs returns the ids to send for a set attribute: nil (omit the
// key) when the configuration leaves it unset, else the planned elements, an
// empty slice included, which is what empties the membership.
func configuredIDs(ctx context.Context, config, plan types.Set) (*[]string, diag.Diagnostics) {
	if config.IsNull() || plan.IsNull() || plan.IsUnknown() {
		return nil, nil
	}
	ids := []string{}
	diags := plan.ElementsAs(ctx, &ids, false)
	if diags.HasError() {
		return nil, diags
	}
	return &ids, diags
}

// idSetValue renders an id list the API sent. Absent (nil) reads as null, so a
// server that stops sending a list does not turn into "empty"; [] reads as an
// empty set.
func idSetValue(ids []string) types.Set {
	if ids == nil {
		return types.SetNull(types.StringType)
	}
	elements := make([]attr.Value, len(ids))
	for i, id := range ids {
		elements[i] = types.StringValue(id)
	}
	set, _ := types.SetValue(types.StringType, elements)
	return set
}

// settleIDs decides which member set an apply records: the planned one, or the
// one the API answered with.
//
// Terraform rejects an applied value that differs from a KNOWN planned value,
// and the API can legitimately answer with a different set than it was sent:
// it drops an id from another organization or outside the key's reach, and it
// keeps a member the key cannot reach. So a known plan wins and the next
// refresh reports the server's set, which the next plan shows as a diff. An
// unknown plan (a create that left the list unset) has nothing to keep, and
// the API's answer is the value.
//
// It returns the difference so the caller can say why the next plan will not
// be empty, when the configuration asked for the set.
func settleIDs(ctx context.Context, planned types.Set, fromAPI []string) (types.Set, []string, []string) {
	if planned.IsUnknown() || planned.IsNull() {
		return idSetValue(fromAPI), nil, nil
	}
	var want []string
	if diags := planned.ElementsAs(ctx, &want, false); diags.HasError() {
		return idSetValue(fromAPI), nil, nil
	}
	var dropped, kept []string
	for _, id := range want {
		if !slices.Contains(fromAPI, id) {
			dropped = append(dropped, id)
		}
	}
	for _, id := range fromAPI {
		if !slices.Contains(want, id) {
			kept = append(kept, id)
		}
	}
	return planned, dropped, kept
}

// membershipWarning explains a configured member set the API did not store as
// sent. A warning rather than an error: the write succeeded, and refusing it
// here would leave the resource half-applied.
func membershipWarning(attribute string, dropped, kept []string) diag.Diagnostic {
	var detail strings.Builder
	fmt.Fprintf(&detail, "The API stored a different %s than the configuration sets, so the next plan will show a diff.", attribute)
	if len(dropped) > 0 {
		fmt.Fprintf(&detail, "\n\nNot stored: %s. The API drops an id that does not exist, belongs to another "+
			"organization, or is outside the API key's reach (its service scope, or a role that cannot read that kind).",
			strings.Join(dropped, ", "))
	}
	if len(kept) > 0 {
		fmt.Fprintf(&detail, "\n\nStill present: %s. The API keeps a member the API key cannot reach, so a list "+
			"replaces only the members the key can see. Use a key with organization-wide access to manage them.",
			strings.Join(kept, ", "))
	}
	return diag.NewAttributeWarningDiagnostic(path.Root(attribute), "Membership not stored as configured", detail.String())
}

// mapServiceToState copies the API's answer into a model. The member sets come
// verbatim from the API; Create and Update then settle them against the plan.
func mapServiceToState(s *client.Service, state *serviceModel) {
	state.ID = types.StringValue(s.ID)
	state.Name = types.StringValue(s.Name)
	// The dashboard saves an empty description as "", the API as null: both
	// are "none", and only null matches an unset configuration.
	state.Description = optionalNonEmptyString(s.Description)
	state.HostGroupID = optionalInt64(s.HostGroupID)
	state.CreatedAt = types.StringValue(s.CreatedAt)
	state.UpdatedAt = types.StringValue(s.UpdatedAt)
	for _, a := range serviceMemberAttrs {
		*a.model(state) = idSetValue(a.api(s))
	}
}

// settleServiceState maps an apply's answer into the planned model.
func settleServiceState(ctx context.Context, s *client.Service, plan, config *serviceModel, diags *diag.Diagnostics) {
	planned := make([]types.Set, len(serviceMemberAttrs))
	for i, a := range serviceMemberAttrs {
		planned[i] = *a.model(plan)
	}
	mapServiceToState(s, plan)
	for i, a := range serviceMemberAttrs {
		settled, dropped, kept := settleIDs(ctx, planned[i], a.api(s))
		*a.model(plan) = settled
		if !a.model(config).IsNull() && (len(dropped) > 0 || len(kept) > 0) {
			diags.Append(membershipWarning(a.name, dropped, kept))
		}
	}
}

func (r *serviceResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, config serviceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	input, diags := serviceInput(ctx, &plan, &config)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Creating service", map[string]interface{}{"name": input.Name})

	svc, err := r.client.CreateService(ctx, input)
	if err != nil {
		resp.Diagnostics.AddError("Error creating service", err.Error())
		return
	}

	settleServiceState(ctx, svc, &plan, &config, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *serviceResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state serviceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	svc, _, err := r.client.GetService(ctx, state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			tflog.Debug(ctx, "Service no longer exists, removing from state", map[string]interface{}{"id": state.ID.ValueString()})
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading service", err.Error())
		return
	}

	mapServiceToState(svc, &state)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func vanishedServiceDetail(id string) string {
	return fmt.Sprintf("Service %s was removed outside of Terraform. Re-run the apply to recreate it; "+
		"if the plan was saved or refreshing is disabled, refresh first so Terraform can see it is gone.", id)
}

func (r *serviceResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state, config serviceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.ID.ValueString()
	input, diags := serviceInput(ctx, &plan, &config)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The ETag is harvested from a GET immediately before the PATCH, so a 412
	// means another writer (an instance's service_ids, the dashboard) changed
	// the service in between.
	var svc *client.Service
	for attempt := 0; attempt < 3; attempt++ {
		_, etag, err := r.client.GetService(ctx, id)
		if err != nil {
			if client.IsNotFound(err) {
				resp.Diagnostics.AddError("Service no longer exists", vanishedServiceDetail(id))
				return
			}
			resp.Diagnostics.AddError("Error reading service for update", err.Error())
			return
		}

		svc, err = r.client.UpdateService(ctx, id, etag, input)
		if err != nil {
			if client.IsPreconditionFailed(err) && attempt < 2 {
				tflog.Debug(ctx, "ETag mismatch on service update, retrying", map[string]interface{}{"attempt": attempt + 1})
				continue
			}
			if client.IsNotFound(err) {
				resp.Diagnostics.AddError("Service no longer exists", vanishedServiceDetail(id))
				return
			}
			if client.IsPreconditionFailed(err) {
				resp.Diagnostics.AddError("Service was modified concurrently",
					fmt.Sprintf("Service %s changed between reading its ETag and updating it, three times "+
						"running. Re-run the apply.", id))
				return
			}
			resp.Diagnostics.AddError("Error updating service", err.Error())
			return
		}
		break
	}
	if svc == nil {
		resp.Diagnostics.AddError("Error updating service", "the update retry loop produced no result")
		return
	}

	settleServiceState(ctx, svc, &plan, &config, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *serviceResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state serviceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Deleting service", map[string]interface{}{"id": state.ID.ValueString()})

	// Deleting a service removes its members from it; it never deletes them.
	if err := r.client.DeleteService(ctx, state.ID.ValueString()); err != nil {
		if client.IsNotFound(err) {
			return
		}
		resp.Diagnostics.AddError("Error deleting service", err.Error())
	}
}

func (r *serviceResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	// A host group's integer id is the likely mistake while migrating: say
	// where the uuid is rather than letting the read 404.
	if req.ID != "" && strings.Trim(req.ID, "0123456789") == "" {
		resp.Diagnostics.AddError("Invalid ID",
			fmt.Sprintf("%q looks like a host group id. A service is imported by its UUID: read it from the "+
				"`fivenines_service` data source by name, or move the host group's state with a `moved` "+
				"block (Terraform 1.8 and later).", req.ID))
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// --- Moving a fivenines_host_group to fivenines_service ---

// MoveState lets a `moved` block carry a fivenines_host_group's state over to
// this resource (Terraform 1.8 and later), so the container the dashboard
// already shows is adopted rather than destroyed and recreated.
func (r *serviceResource) MoveState(ctx context.Context) []resource.StateMover {
	var source resource.SchemaResponse
	(&hostGroupResource{}).Schema(ctx, resource.SchemaRequest{}, &source)
	return []resource.StateMover{{
		SourceSchema: &source.Schema,
		StateMover:   r.moveFromHostGroup,
	}}
}

// hostGroupMoveRecipe is the fallback every failed move points at.
const hostGroupMoveRecipe = "Import the service instead: look its UUID up with the `fivenines_service` data " +
	"source (by name) and import it with an `import` block, then replace the `moved` block with a `removed` " +
	"block from fivenines_host_group.<name> whose lifecycle sets destroy = false, so Terraform forgets the host " +
	"group without deleting it. The fivenines_service documentation shows the full configuration under " +
	"\"Migrating from fivenines_host_group\"."

func (r *serviceResource) moveFromHostGroup(ctx context.Context, req resource.MoveStateRequest, resp *resource.MoveStateResponse) {
	// Any provider address whose type is fivenines: a mirror, a dev override
	// and the test harness all use a different hostname or namespace.
	if req.SourceTypeName != "fivenines_host_group" || !strings.HasSuffix(req.SourceProviderAddress, "/fivenines") {
		return
	}
	if req.SourceState == nil {
		resp.Diagnostics.AddError("Unable to move host group state",
			"The host group state could not be read with this provider's host group schema. "+hostGroupMoveRecipe)
		return
	}

	var groupID types.Int64
	resp.Diagnostics.Append(req.SourceState.GetAttribute(ctx, path.Root("id"), &groupID)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if groupID.IsNull() || groupID.IsUnknown() {
		resp.Diagnostics.AddError("Unable to move host group state", "The host group state carries no id. "+hostGroupMoveRecipe)
		return
	}

	c := r.client
	if c == nil && r.providerClient != nil {
		c = r.providerClient()
	}
	if c == nil {
		resp.Diagnostics.AddError("Unable to move host group state",
			"The provider was not configured when Terraform asked it to move the host group, so it cannot "+
				"look the service up. "+hostGroupMoveRecipe)
		return
	}

	services, err := c.ListServices(ctx, nil)
	if err != nil {
		resp.Diagnostics.AddError("Unable to move host group state", "Listing services failed: "+err.Error())
		return
	}
	var match *client.Service
	for i := range services {
		if services[i].HostGroupID != nil && *services[i].HostGroupID == groupID.ValueInt64() {
			match = &services[i]
			break
		}
	}
	if match == nil {
		resp.Diagnostics.AddError("Unable to move host group state",
			fmt.Sprintf("No service reports host_group_id %d. Either the host group was deleted, or the API "+
				"no longer publishes the host group ids (it does so for one release only). %s",
				groupID.ValueInt64(), hostGroupMoveRecipe))
		return
	}

	tflog.Debug(ctx, "Moving host group state to service", map[string]interface{}{
		"host_group_id": groupID.ValueInt64(), "service_id": match.ID,
	})

	var target serviceModel
	mapServiceToState(match, &target)
	resp.Diagnostics.Append(resp.TargetState.Set(ctx, &target)...)
}
