package datasources

import (
	"context"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSource = &organizationDataSource{}

type organizationDataSource struct {
	client *client.Client
}

type organizationModel struct {
	ID                      types.Int64  `tfsdk:"id"`
	Name                    types.String `tfsdk:"name"`
	Slug                    types.String `tfsdk:"slug"`
	DisplayName             types.String `tfsdk:"display_name"`
	Plan                    types.String `tfsdk:"plan"`
	Trialing                types.Bool   `tfsdk:"trialing"`
	SeatsUsed               types.Int64  `tfsdk:"seats_used"`
	SeatsTotal              types.Int64  `tfsdk:"seats_total"`
	SeatsRemaining          types.Int64  `tfsdk:"seats_remaining"`
	MembersCount            types.Int64  `tfsdk:"members_count"`
	PendingInvitationsCount types.Int64  `tfsdk:"pending_invitations_count"`
	CreatedAt               types.String `tfsdk:"created_at"`
	UpdatedAt               types.String `tfsdk:"updated_at"`

	RestrictionReason        types.String               `tfsdk:"restriction_reason"`
	MonitorsUsed             types.Int64                `tfsdk:"monitors_used"`
	MonitorsLimit            types.Int64                `tfsdk:"monitors_limit"`
	MonitorsRemaining        types.Int64                `tfsdk:"monitors_remaining"`
	MonitorsByType           *organizationMonitorsModel `tfsdk:"monitors_by_type"`
	StatusPagesUsed          types.Int64                `tfsdk:"status_pages_used"`
	StatusPagesLimit         types.Int64                `tfsdk:"status_pages_limit"`
	StatusPagesRemaining     types.Int64                `tfsdk:"status_pages_remaining"`
	UptimeMinIntervalSeconds types.Int64                `tfsdk:"uptime_min_interval_seconds"`
	DataRetentionMonths      types.Int64                `tfsdk:"data_retention_months"`
	Features                 types.Map                  `tfsdk:"features"`
}

type organizationMonitorsModel struct {
	Servers           types.Int64 `tfsdk:"servers"`
	Tasks             types.Int64 `tfsdk:"tasks"`
	Uptime            types.Int64 `tfsdk:"uptime"`
	NetworkDevices    types.Int64 `tfsdk:"network_devices"`
	MQTTTopicMonitors types.Int64 `tfsdk:"mqtt_topic_monitors"`
	OdooDatabases     types.Int64 `tfsdk:"odoo_databases"`
}

func NewOrganizationDataSource() datasource.DataSource {
	return &organizationDataSource{}
}

func (d *organizationDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_organization"
}

func (d *organizationDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Reads the organization the API key belongs to: identity, effective plan, and the seat, monitor " +
			"and status page accounting. Readable by any role, unlike the member and invitation endpoints, which " +
			"need `admin` or `owner`.\n\n" +
			"It answers the pre-flight questions before a create is refused: `seats_remaining` (is there room to " +
			"invite this person), `monitors_remaining` (is there room for another monitor), `features` (does the " +
			"plan grant this, so a plan-gated 403 can be explained rather than retried) and `restriction_reason` " +
			"(why everything is refused right now).",
		Attributes: map[string]schema.Attribute{
			"id": schema.Int64Attribute{
				Description: "Organization ID.",
				Computed:    true,
			},
			"name": schema.StringAttribute{
				Description: "Name of the organization. Null for an organization that has never been named.",
				Computed:    true,
			},
			"slug": schema.StringAttribute{
				Description: "Stable URL identifier.",
				Computed:    true,
			},
			"display_name": schema.StringAttribute{
				Description: "`name` when set, otherwise `slug`.",
				Computed:    true,
			},
			"plan": schema.StringAttribute{
				Description: "Effective plan — a trialing organization reads as the plan it is trialing.",
				Computed:    true,
			},
			"trialing": schema.BoolAttribute{
				Description: "Whether the organization is in a trial.",
				Computed:    true,
			},
			"seats_used": schema.Int64Attribute{
				Description: "Members plus pending invitations — an unaccepted invite holds a seat.",
				Computed:    true,
			},
			"seats_total": schema.Int64Attribute{
				Description: "Total seats on the plan. Null when the plan is unmetered.",
				Computed:    true,
			},
			"seats_remaining": schema.Int64Attribute{
				Description: "Seats still available.",
				Computed:    true,
			},
			"members_count": schema.Int64Attribute{
				Description: "Number of members.",
				Computed:    true,
			},
			"pending_invitations_count": schema.Int64Attribute{
				Description: "Number of invitations sent but not yet accepted.",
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
			"restriction_reason": schema.StringAttribute{
				Description: "Why the organization is locked: `suspended`, `trial_expired`, `canceled` or " +
					"`payment_uncollectible`. Null otherwise, which is nearly always. Without it a wall of 403s reads " +
					"as \"not on your plan\" when the truth is \"your trial ended\". `suspended` does not come from " +
					"the subscription, so it can appear while `plan` still reads as a paid tier. ONE reason is " +
					"reported even when several apply, most specific first: read it as \"why you are locked right " +
					"now\", not as an exhaustive list.",
				Computed: true,
			},
			"monitors_used": schema.Int64Attribute{
				Description: "Monitors currently counting against the limit. The limit is UNIFIED: one server = one " +
					"cron task = one uptime monitor = one network device = one MQTT topic monitor = one monitored " +
					"Odoo database, so counting only servers under-reports it. See `monitors_by_type`.",
				Computed: true,
			},
			"monitors_limit": schema.Int64Attribute{
				Description: "The plan's monitor limit. Null means no limit is being enforced (the plan carries no " +
					"monitor entry, which the app treats as fail-open); it does NOT mean zero.",
				Computed: true,
			},
			"monitors_remaining": schema.Int64Attribute{
				Description: "Monitors that can still be added. Null whenever `monitors_limit` is null. Never negative.",
				Computed:    true,
			},
			"monitors_by_type": schema.SingleNestedAttribute{
				Description: "`monitors_used` broken out by what produced it. Sums to `monitors_used`.",
				Computed:    true,
				Attributes: map[string]schema.Attribute{
					"servers": schema.Int64Attribute{
						Description: "Enabled instances.",
						Computed:    true,
					},
					"tasks": schema.Int64Attribute{
						Description: "Active cron and heartbeat tasks.",
						Computed:    true,
					},
					"uptime": schema.Int64Attribute{
						Description: "Active uptime monitors.",
						Computed:    true,
					},
					"network_devices": schema.Int64Attribute{
						Description: "Network devices.",
						Computed:    true,
					},
					"mqtt_topic_monitors": schema.Int64Attribute{
						Description: "MQTT topic monitors.",
						Computed:    true,
					},
					"odoo_databases": schema.Int64Attribute{
						Description: "Monitored Odoo databases (pending proposals and ignored databases never count).",
						Computed:    true,
					},
				},
			},
			"status_pages_used": schema.Int64Attribute{
				Description: "Status pages the organization has.",
				Computed:    true,
			},
			"status_pages_limit": schema.Int64Attribute{
				Description: "The plan's status page limit. Null when no limit is enforced.",
				Computed:    true,
			},
			"status_pages_remaining": schema.Int64Attribute{
				Description: "Status pages that can still be created. Null whenever `status_pages_limit` is null.",
				Computed:    true,
			},
			"uptime_min_interval_seconds": schema.Int64Attribute{
				Description: "The FLOOR on an uptime monitor's check interval, not a quota: a monitor created with " +
					"anything below it is rejected. Null on legacy plans, which set none.",
				Computed: true,
			},
			"data_retention_months": schema.Int64Attribute{
				Description: "Months of metric history the organization keeps. A metric query window older than " +
					"this returns empty series rather than an error.",
				Computed: true,
			},
			"features": schema.MapAttribute{
				Description: "Every plan-gated feature and whether this organization has it, keyed by the flag the " +
					"app gates on: for example `security_details` (the vulnerability detail on " +
					"`fivenines_vulnerabilities`), `pagerduty_alerts`, `white_label_status_page`. Resolved for the " +
					"user who owns the API key, so a per-user feature override shows here. Read it to explain a 403.",
				Computed:    true,
				ElementType: types.BoolType,
			},
		},
	}
}

func (d *organizationDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configureClient(req, resp)
}

func (d *organizationDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	org, _, err := d.client.GetOrganization(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Error reading organization", err.Error())
		return
	}

	state := organizationModel{
		ID:                      types.Int64Value(org.ID),
		Name:                    optionalString(org.Name),
		Slug:                    types.StringValue(org.Slug),
		DisplayName:             types.StringValue(org.DisplayName),
		Plan:                    types.StringValue(org.Plan),
		Trialing:                types.BoolValue(org.Trialing),
		SeatsUsed:               types.Int64Value(org.SeatsUsed),
		SeatsTotal:              optionalInt64(org.SeatsTotal),
		SeatsRemaining:          types.Int64Value(org.SeatsRemaining),
		MembersCount:            types.Int64Value(org.MembersCount),
		PendingInvitationsCount: types.Int64Value(org.PendingInvitationsCount),
		CreatedAt:               types.StringValue(org.CreatedAt),
		UpdatedAt:               types.StringValue(org.UpdatedAt),

		RestrictionReason:        optionalString(org.RestrictionReason),
		MonitorsUsed:             types.Int64Value(org.MonitorsUsed),
		MonitorsLimit:            optionalInt64(org.MonitorsLimit),
		MonitorsRemaining:        optionalInt64(org.MonitorsRemaining),
		StatusPagesUsed:          types.Int64Value(org.StatusPagesUsed),
		StatusPagesLimit:         optionalInt64(org.StatusPagesLimit),
		StatusPagesRemaining:     optionalInt64(org.StatusPagesRemaining),
		UptimeMinIntervalSeconds: optionalInt64(org.UptimeMinIntervalSeconds),
		DataRetentionMonths:      types.Int64Value(org.DataRetentionMonths),
	}
	if m := org.MonitorsByType; m != nil {
		state.MonitorsByType = &organizationMonitorsModel{
			Servers:           optionalInt64(m.Servers),
			Tasks:             optionalInt64(m.Tasks),
			Uptime:            optionalInt64(m.Uptime),
			NetworkDevices:    optionalInt64(m.NetworkDevices),
			MQTTTopicMonitors: optionalInt64(m.MQTTTopicMonitors),
			OdooDatabases:     optionalInt64(m.OdooDatabases),
		}
	}

	// A missing map stays null rather than empty: `{}` would read as "this plan
	// grants nothing", which is the wrong answer to the question it exists for.
	state.Features = types.MapNull(types.BoolType)
	if org.Features != nil {
		features, diags := types.MapValueFrom(ctx, types.BoolType, org.Features)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
		state.Features = features
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
