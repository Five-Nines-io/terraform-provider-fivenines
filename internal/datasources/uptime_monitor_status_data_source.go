package datasources

import (
	"context"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/uptimeattr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSource = &uptimeMonitorStatusDataSource{}

type uptimeMonitorStatusDataSource struct {
	client *client.Client
}

type uptimeMonitorStatusModel struct {
	ID             types.String `tfsdk:"id"`
	Status         types.String `tfsdk:"status"`
	Paused         types.Bool   `tfsdk:"paused"`
	ResponseTimeMs types.Int64  `tfsdk:"response_time_ms"`
	LastCheckAt    types.String `tfsdk:"last_check_at"`
	NextCheckAt    types.String `tfsdk:"next_check_at"`
	LastError      types.String `tfsdk:"last_error"`
	Families       types.List   `tfsdk:"families"`
	SSLExpiresAt   types.String `tfsdk:"ssl_expires_at"`
}

func NewUptimeMonitorStatusDataSource() datasource.DataSource {
	return &uptimeMonitorStatusDataSource{}
}

func (d *uptimeMonitorStatusDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_uptime_monitor_status"
}

func (d *uptimeMonitorStatusDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Reads the current status of a single uptime monitor. This is the lightweight " +
			"counterpart to the fivenines_uptime_monitor resource: it returns liveness fields only, " +
			"which makes it cheap to refresh repeatedly.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "UUID of the uptime monitor to read.",
				Required:    true,
			},
			"status": schema.StringAttribute{
				Description: `Current status: "unknown", "up", "down", "paused", "recovering" or ` +
					`"degraded" (the monitor checks IPv4 and IPv6 separately and one of them fails while ` +
					`the other does not).`,
				Computed: true,
			},
			"paused": schema.BoolAttribute{
				Description: "Whether the monitor is currently paused.",
				Computed:    true,
			},
			"response_time_ms": schema.Int64Attribute{
				Description: "The last SUCCESSFUL check's latency, in milliseconds. A failing check does not " +
					"update it, so a monitor that is down still reports the latency measured before the " +
					"outage; read it beside status. Null before the first successful check.",
				Computed: true,
			},
			"last_check_at": schema.StringAttribute{
				Description: "Last check time.",
				Computed:    true,
			},
			"next_check_at": schema.StringAttribute{
				Description: "Next scheduled check time.",
				Computed:    true,
			},
			"last_error": schema.StringAttribute{
				Description: "Last error message.",
				Computed:    true,
			},
			"families": schema.ListNestedAttribute{
				Description: "Each IP version's state, IPv4 first, on a monitor that checks IPv4 and IPv6 " +
					"separately; empty on a monitor that runs a single check.",
				Computed: true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: computedNestedAttributes(uptimeattr.StatusFamilyFields),
				},
			},
			"ssl_expires_at": schema.StringAttribute{
				Description: "Always null: the status endpoint has never returned a certificate expiry. " +
					"Read ssl_expires_at on the fivenines_uptime_monitor resource or the " +
					"fivenines_uptime_monitors data source, or use fivenines_ssl_status.",
				DeprecationMessage: "Always null, as the status endpoint does not return it. Use " +
					"fivenines_uptime_monitor.ssl_expires_at, the fivenines_uptime_monitors data source " +
					"or fivenines_ssl_status instead.",
				Computed: true,
			},
		},
	}
}

func (d *uptimeMonitorStatusDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configureClient(req, resp)
}

func (d *uptimeMonitorStatusDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config uptimeMonitorStatusModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	status, err := d.client.GetUptimeMonitorStatus(ctx, config.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Error reading uptime monitor status", err.Error())
		return
	}

	state := uptimeMonitorStatusModel{
		ID:             config.ID,
		Status:         types.StringValue(status.Status),
		Paused:         types.BoolValue(status.Status == client.StatusPaused),
		ResponseTimeMs: optionalInt64(status.ResponseTimeMs),
		LastCheckAt:    optionalString(status.LastCheckAt),
		NextCheckAt:    optionalString(status.NextCheckAt),
		LastError:      optionalString(status.LastError),
		Families:       uptimeattr.StatusFamiliesValue(status.Families),
		// Kept, deprecated, so a configuration reading it does not stop
		// planning; see client.UptimeMonitorStatus.
		SSLExpiresAt: types.StringNull(),
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
