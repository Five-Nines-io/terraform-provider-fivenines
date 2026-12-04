package datasources

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/hashicorp/terraform-plugin-framework-validators/datasourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ datasource.DataSource                     = &servicesDataSource{}
	_ datasource.DataSource                     = &serviceDataSource{}
	_ datasource.DataSourceWithConfigValidators = &serviceDataSource{}
)

type servicesDataSource struct {
	client *client.Client
}

type serviceDataSource struct {
	client *client.Client
}

type servicesModel struct {
	Query        types.String        `tfsdk:"query"`
	UpdatedSince types.String        `tfsdk:"updated_since"`
	Order        types.String        `tfsdk:"order"`
	Direction    types.String        `tfsdk:"direction"`
	Services     []serviceEntryModel `tfsdk:"services"`
}

// serviceEntryModel is one service, shared by the list and the single lookup.
type serviceEntryModel struct {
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

func NewServicesDataSource() datasource.DataSource {
	return &servicesDataSource{}
}

func NewServiceDataSource() datasource.DataSource {
	return &serviceDataSource{}
}

func (d *servicesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_services"
}

func (d *serviceDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_service"
}

// serviceAttributes are the fields every service publishes. The lookup keys
// (`id`, `name`) are left to the caller: Computed in the list, Optional in the
// single lookup.
func serviceAttributes() map[string]schema.Attribute {
	idSet := func(kind string) schema.SetAttribute {
		return schema.SetAttribute{
			Description: fmt.Sprintf("IDs (UUIDs) of the %s in the service.", kind),
			ElementType: types.StringType,
			Computed:    true,
		}
	}
	return map[string]schema.Attribute{
		"description": schema.StringAttribute{
			Description: "Free-form description. Null when none is set.",
			Computed:    true,
		},
		"host_ids":           idSet("instances"),
		"uptime_monitor_ids": idSet("uptime monitors"),
		"task_ids":           idSet("tasks"),
		"network_device_ids": idSet("network devices"),
		"host_group_id": schema.Int64Attribute{
			Description: "Deprecated: the integer id this service answered to on the retired host group " +
				"API, the id a `fivenines_host_group` resource held (that resource is gone since v0.29.0). " +
				"Use it to find the service an existing host group became; null once the API stops " +
				"reporting it.",
			Computed: true,
		},
		"created_at": schema.StringAttribute{
			Description: "Creation timestamp.",
			Computed:    true,
		},
		"updated_at": schema.StringAttribute{
			Description: "Last update timestamp. A rename and any membership change move it.",
			Computed:    true,
		},
	}
}

func (d *servicesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	attrs := serviceAttributes()
	attrs["id"] = schema.StringAttribute{Description: "Service ID (UUID).", Computed: true}
	attrs["name"] = schema.StringAttribute{
		Description: "Service name. Unique within the organization, case-insensitively.",
		Computed:    true,
	}

	resp.Schema = schema.Schema{
		Description: "Lists the services in the organization (what the API used to call host groups), " +
			"by name unless `order` says otherwise. All filters are optional and are combined; omitting " +
			"them returns every service.",
		Attributes: map[string]schema.Attribute{
			"query": schema.StringAttribute{
				Description: "Case-insensitive substring match on the service name (the API's `q` filter). " +
					"A `%` in the term matches a literal percent sign.",
				Optional: true,
			},
			"updated_since": schema.StringAttribute{
				Description: "Only return services updated at or after this ISO8601 timestamp. Inclusive. " +
					"A rename and any membership change count as an update; a deleted service leaves no tombstone.",
				Optional: true,
			},
			"order": schema.StringAttribute{
				Description: "Column to sort by: `name`, `created_at` or `updated_at`. Defaults to `name` " +
					"(case-insensitive, ties broken by id), the order the dashboard lists services in.",
				Optional: true,
				Validators: []validator.String{
					stringvalidator.OneOf("name", "created_at", "updated_at"),
				},
			},
			"direction": schema.StringAttribute{
				Description: `Sort direction: "asc" or "desc". Defaults to "asc".`,
				Optional:    true,
				Validators: []validator.String{
					stringvalidator.OneOf("asc", "desc"),
				},
			},
			"services": schema.ListNestedAttribute{
				Description: "Matching services.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: attrs,
				},
			},
		},
	}
}

func (d *serviceDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	attrs := serviceAttributes()
	attrs["id"] = schema.StringAttribute{
		Description: "ID (UUID) of the service to read, lowercase as the API returns it. Exactly one of " +
			"`id` and `name` must be set.",
		Optional: true,
		Computed: true,
		// The id is kept as configured, and the member lists refuse anything
		// but a lowercase UUID: refuse it here, where the mistake is made.
		Validators: []validator.String{
			stringvalidator.RegexMatches(regexp.MustCompile(
				`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`),
				"must be a lowercase UUID, the form the API returns ids in"),
		},
	}
	attrs["name"] = schema.StringAttribute{
		Description: "Name of the service to read, matched case-insensitively (names are unique per " +
			"organization, regardless of case). Exactly one of `id` and `name` must be set. The value " +
			"you configure is kept as written.",
		Optional: true,
		Computed: true,
	}

	resp.Schema = schema.Schema{
		Description: "Reads one service (what the API used to call a host group), by id or by name. " +
			"Fails when no service matches.",
		Attributes: attrs,
	}
}

func (d *servicesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configureClient(req, resp)
}

func (d *serviceDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configureClient(req, resp)
}

func (d *serviceDataSource) ConfigValidators(_ context.Context) []datasource.ConfigValidator {
	return []datasource.ConfigValidator{
		datasourcevalidator.ExactlyOneOf(path.MatchRoot("id"), path.MatchRoot("name")),
	}
}

// serviceIDSet renders an id list as a set. A list the API did not send reads
// as null; an empty one as an empty set.
func serviceIDSet(ids []string) types.Set {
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

func serviceEntry(s client.Service) serviceEntryModel {
	return serviceEntryModel{
		ID:               types.StringValue(s.ID),
		Name:             types.StringValue(s.Name),
		Description:      optionalNonEmptyString(s.Description),
		HostIDs:          serviceIDSet(s.HostIDs),
		UptimeMonitorIDs: serviceIDSet(s.UptimeMonitorIDs),
		TaskIDs:          serviceIDSet(s.TaskIDs),
		NetworkDeviceIDs: serviceIDSet(s.NetworkDeviceIDs),
		HostGroupID:      optionalInt64(s.HostGroupID),
		CreatedAt:        types.StringValue(s.CreatedAt),
		UpdatedAt:        types.StringValue(s.UpdatedAt),
	}
}

func (d *servicesDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var state servicesModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	services, err := d.client.ListServices(ctx, &client.ListServicesOptions{
		Query:        state.Query.ValueString(),
		UpdatedSince: state.UpdatedSince.ValueString(),
		Order:        state.Order.ValueString(),
		Direction:    state.Direction.ValueString(),
	})
	if err != nil {
		resp.Diagnostics.AddError("Error listing services", err.Error())
		return
	}

	// Non-nil even when nothing matches, so length() and for_each see [] rather
	// than a null list.
	state.Services = make([]serviceEntryModel, 0, len(services))
	for _, s := range services {
		state.Services = append(state.Services, serviceEntry(s))
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (d *serviceDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config serviceEntryModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var found *client.Service
	if !config.ID.IsNull() {
		svc, _, err := d.client.GetService(ctx, config.ID.ValueString())
		if err != nil {
			if client.IsNotFound(err) {
				resp.Diagnostics.AddError("Service not found",
					fmt.Sprintf("No service with id %q in this organization, or it is outside the API key's reach.",
						config.ID.ValueString()))
				return
			}
			resp.Diagnostics.AddError("Error reading service", err.Error())
			return
		}
		found = svc
	} else {
		name := config.Name.ValueString()
		// `q` is a substring match, so the exact (case-insensitive) name is
		// picked out of its answer here.
		services, err := d.client.ListServices(ctx, &client.ListServicesOptions{Query: name})
		if err != nil {
			resp.Diagnostics.AddError("Error listing services", err.Error())
			return
		}
		for i := range services {
			// The server's uniqueness is LOWER(name), not Unicode case folding.
			if strings.ToLower(services[i].Name) == strings.ToLower(name) {
				found = &services[i]
				break
			}
		}
		if found == nil {
			resp.Diagnostics.AddError("Service not found",
				fmt.Sprintf("No service named %q in this organization, or it is outside the API key's reach.", name))
			return
		}
	}

	state := serviceEntry(*found)
	// The configured lookup key is kept as written: Terraform refuses a data
	// source result that changes a configured value, and a name is matched
	// regardless of case.
	if !config.Name.IsNull() {
		state.Name = config.Name
	}
	if !config.ID.IsNull() {
		state.ID = config.ID
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
