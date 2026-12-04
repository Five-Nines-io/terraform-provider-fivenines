package resources

import (
	"context"
	"fmt"
	"strconv"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

var (
	_ resource.Resource                = &dashboardShareResource{}
	_ resource.ResourceWithImportState = &dashboardShareResource{}
)

// dashboardShareResource is a dashboard's public link, as a resource of its
// own rather than a `shared` switch on fivenines_dashboard.
//
// The link is a credential, and the two shapes differ in what removing it from
// the configuration does. A resource is destroyed when it leaves the
// configuration, so dropping the block revokes the link; an Optional+Computed
// `shared = true` that is deleted from the configuration plans nothing and
// leaves the link live, which is the wrong surprise for a credential. And a
// dashboard shared with its Share button, with no share resource in the
// configuration, plans nothing either: `shared` on fivenines_dashboard stays
// read-only.
//
// The share URL is never built here and never logged: it is mapped from what
// the API returns, which is also the API's call on who may read it.
type dashboardShareResource struct {
	client *client.Client
}

type dashboardShareModel struct {
	ID          types.Int64  `tfsdk:"id"`
	DashboardID types.Int64  `tfsdk:"dashboard_id"`
	ShareURL    types.String `tfsdk:"share_url"`
}

func NewDashboardShareResource() resource.Resource {
	return &dashboardShareResource{}
}

func (r *dashboardShareResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_dashboard_share"
}

func (r *dashboardShareResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Shares a FiveNines dashboard publicly: anyone holding `share_url` reads it without " +
			"signing in. Creating it mints the link, or adopts the one that already exists (sharing is " +
			"idempotent, so a link already handed out keeps working). Destroying it revokes the link, " +
			"including one first created with the dashboard's Share button; sharing again later mints a " +
			"different URL, which is how a leaked link is rotated (`terraform apply -replace`). Rotate " +
			"destroy-then-create: under `create_before_destroy`, set here or inherited from a " +
			"resource that depends on this one and sets it, the replacement adopts the old link and " +
			"the destroy then revokes it, so the apply ends with no live link and the next plan " +
			"shares the dashboard again. A link revoked in the dashboard plans a new one. Sharing " +
			"takes more than editing: an " +
			"organization-wide member whose role reads hosts, uptime monitors, tasks, network devices " +
			"and incidents, over a token with the `write` scope. The same rule applies to writing a " +
			"panel of a shared dashboard, so a token that may not share also may not change the panels " +
			"of a dashboard this resource shares.",
		Attributes: map[string]schema.Attribute{
			"id": schema.Int64Attribute{
				Description: "The dashboard's id: a dashboard has at most one public link.",
				Computed:    true,
				PlanModifiers: []planmodifier.Int64{
					int64planmodifier.UseStateForUnknown(),
				},
			},
			"dashboard_id": schema.Int64Attribute{
				Description: "ID of the dashboard to share. Changing it revokes this dashboard's link and " +
					"shares the other one.",
				Required: true,
				PlanModifiers: []planmodifier.Int64{
					int64planmodifier.RequiresReplace(),
				},
			},
			"share_url": schema.StringAttribute{
				Description: "The public link, as the API returns it. It contains the share slug, which is " +
					"the credential: treat it as a secret. Null when the token reading it may not share the " +
					"dashboard or lacks the `write` scope; the link still exists.",
				Computed:  true,
				Sensitive: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
		},
	}
}

func (r *dashboardShareResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *dashboardShareResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan dashboardShareModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	dashboardID := plan.DashboardID.ValueInt64()
	tflog.Debug(ctx, "Sharing dashboard", map[string]interface{}{"dashboard_id": dashboardID})

	dashboard, err := r.client.ShareDashboard(ctx, dashboardID)
	if err != nil {
		resp.Diagnostics.AddError("Error sharing dashboard", err.Error())
		return
	}
	if !dashboard.Shared {
		resp.Diagnostics.AddError(
			"Error sharing dashboard",
			fmt.Sprintf("The API accepted the share of dashboard %d but reports it as not shared.", dashboardID),
		)
		return
	}

	mapDashboardShareToState(dashboard, dashboardID, &plan)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *dashboardShareResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state dashboardShareModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	dashboardID := state.DashboardID.ValueInt64()
	dashboard, _, err := r.client.GetDashboard(ctx, dashboardID)
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading dashboard share", err.Error())
		return
	}

	// Revoked outside Terraform: the link this resource stands for is gone, so
	// it leaves state and the next plan shares the dashboard again.
	if !dashboard.Shared {
		resp.State.RemoveResource(ctx)
		return
	}

	mapDashboardShareToState(dashboard, dashboardID, &state)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update is never reached with a change to apply: dashboard_id replaces the
// resource and the other attributes are Computed. It keeps the prior state.
func (r *dashboardShareResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var state dashboardShareModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *dashboardShareResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state dashboardShareModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	dashboardID := state.DashboardID.ValueInt64()
	tflog.Debug(ctx, "Revoking dashboard share", map[string]interface{}{"dashboard_id": dashboardID})

	dashboard, err := r.client.UnshareDashboard(ctx, dashboardID)
	if err != nil {
		// The dashboard is gone, and its link with it.
		if client.IsNotFound(err) {
			return
		}
		resp.Diagnostics.AddError("Error revoking dashboard share", err.Error())
		return
	}
	// The resource is the only thing that revokes the link: keep it in state
	// unless the API confirms the dashboard is no longer shared.
	if dashboard.Shared {
		resp.Diagnostics.AddError(
			"Error revoking dashboard share",
			fmt.Sprintf("The API accepted the revoke of dashboard %d but still reports it as shared.", dashboardID),
		)
	}
}

// ImportState takes the dashboard id. A dashboard that is not shared imports
// nothing: Read finds no link and the import fails as an import of a missing
// object.
func (r *dashboardShareResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id, err := strconv.ParseInt(req.ID, 10, 64)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Expected the dashboard's numeric id, got %q: %s", req.ID, err))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), types.Int64Value(id))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("dashboard_id"), types.Int64Value(id))...)
}

func mapDashboardShareToState(d *client.Dashboard, dashboardID int64, state *dashboardShareModel) {
	state.ID = types.Int64Value(dashboardID)
	state.DashboardID = types.Int64Value(dashboardID)
	state.ShareURL = optionalString(d.ShareURL)
}
