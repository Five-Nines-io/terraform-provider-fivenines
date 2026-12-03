package provider

import (
	"context"
	"os"
	"strconv"
	"sync/atomic"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/datasources"
	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/resources"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ provider.Provider = &fiveninesProvider{}

type fiveninesProvider struct {
	// client is the configured API client, kept for the one caller the
	// framework never configures: fivenines_service's MoveState, which needs
	// the API to resolve a moved host group's service.
	client atomic.Pointer[client.Client]
}

type fiveninesProviderModel struct {
	APIKey             types.String `tfsdk:"api_key"`
	BaseURL            types.String `tfsdk:"base_url"`
	SkipPlanValidation types.Bool   `tfsdk:"skip_plan_validation"`
}

func New() provider.Provider {
	return &fiveninesProvider{}
}

func (p *fiveninesProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "fivenines"
}

func (p *fiveninesProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Terraform provider for FiveNines server monitoring and observability platform.",
		Attributes: map[string]schema.Attribute{
			"api_key": schema.StringAttribute{
				Description: "FiveNines API key (starts with `fn_`). Must carry the **write** scope: " +
					"a read-scoped token answers 403 on every create, update and delete. " +
					"Can also be set via the FIVENINES_API_KEY environment variable.",
				Optional:  true,
				Sensitive: true,
			},
			"base_url": schema.StringAttribute{
				Description: "FiveNines API base URL. Defaults to https://fivenines.io. Can also be set via FIVENINES_BASE_URL environment variable.",
				Optional:    true,
			},
			"skip_plan_validation": schema.BoolAttribute{
				Description: "Skip the dry-run requests that pre-validate destructive organization changes during " +
					"`terraform plan`. Defaults to false. Set it when the API key used to plan is not the one used " +
					"to apply — a read-only key is refused by the dry-run even though the apply would succeed. " +
					"Can also be set via the FIVENINES_SKIP_PLAN_VALIDATION environment variable, which accepts " +
					"`1`, `t`, `T`, `TRUE`, `true` or `True`.",
				Optional: true,
			},
		},
	}
}

func (p *fiveninesProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var config fiveninesProviderModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Resolve API key: config > env
	apiKey := config.APIKey.ValueString()
	if apiKey == "" {
		apiKey = os.Getenv("FIVENINES_API_KEY")
	}
	if apiKey == "" {
		resp.Diagnostics.AddError(
			"Missing API Key",
			"The FiveNines API key must be set in the provider configuration or via the FIVENINES_API_KEY environment variable.",
		)
		return
	}

	// Resolve base URL: config > env > default
	baseURL := config.BaseURL.ValueString()
	if baseURL == "" {
		baseURL = os.Getenv("FIVENINES_BASE_URL")
	}
	if baseURL == "" {
		baseURL = "https://fivenines.io"
	}

	// Resolve plan validation: config > env > default (enabled). ParseBool takes
	// the whole 1/t/T/TRUE/true/True family, so FIVENINES_SKIP_PLAN_VALIDATION=TRUE
	// does not silently leave the pre-flight armed; an unparseable value keeps
	// the safe default.
	skipPlanValidation := config.SkipPlanValidation.ValueBool()
	if config.SkipPlanValidation.IsNull() {
		skipPlanValidation, _ = strconv.ParseBool(os.Getenv("FIVENINES_SKIP_PLAN_VALIDATION"))
	}

	c := client.NewClient(baseURL, apiKey)
	c.SkipPlanValidation = skipPlanValidation
	resp.DataSourceData = c
	resp.ResourceData = c
	p.client.Store(c)
}

func (p *fiveninesProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		resources.NewInstanceResource,
		resources.NewTaskResource,
		resources.NewWorkflowResource,
		resources.NewUptimeMonitorResource,
		resources.NewNetworkDeviceResource,
		resources.NewStatusPageResource,
		resources.NewOrganizationResource,
		resources.NewOrganizationMemberResource,
		resources.NewOrganizationInvitationResource,
		resources.NewStatusPageMaintenanceWindowResource,
		resources.NewIntegrationResource,
		resources.NewHostGroupResource,
		resources.ServiceResourceFactory(p.client.Load),
		resources.NewMQTTBrokerResource,
		resources.NewMQTTTopicMonitorResource,
		resources.NewAPITokenResource,
		resources.NewEnrollmentTokenResource,
		resources.NewDashboardResource,
		resources.NewDashboardSectionResource,
		resources.NewDashboardVisualizationResource,
	}
}

func (p *fiveninesProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	ds := []func() datasource.DataSource{
		datasources.NewProbeRegionsDataSource,
		datasources.NewIntegrationsDataSource,
		datasources.NewWorkflowRunsDataSource,
		datasources.NewWorkflowRunDataSource,
		datasources.NewWorkflowTemplatesDataSource,
		datasources.NewWorkflowNodeTypesDataSource,
		datasources.NewIncidentsDataSource,
		datasources.NewOrganizationDataSource,
		datasources.NewOrganizationMembersDataSource,
		datasources.NewOrganizationSecurityDataSource,
		datasources.NewOrganizationSAMLDataSource,
		datasources.NewOrganizationDockerImagesDataSource,
		datasources.NewVulnerabilitiesDataSource,
		datasources.NewUptimeMonitorsDataSource,
		datasources.NewTasksDataSource,
		datasources.NewUptimeMonitorStatusDataSource,
		datasources.NewDashboardTemplatesDataSource,
		datasources.NewHostGroupsDataSource,
		datasources.NewServicesDataSource,
		datasources.NewServiceDataSource,
		datasources.NewMetricQueryDataSource,
		datasources.NewUptimeDataSource,
		datasources.NewSSLStatusDataSource,
		datasources.NewIncidentStatsDataSource,
		datasources.NewCveStatsDataSource,
		datasources.NewInstanceCapabilityStatusDataSource,
		datasources.NewStatusPageSubscribersDataSource,
		datasources.NewCephClustersDataSource,
		datasources.NewCephClusterDataSource,
		datasources.NewProxmoxClustersDataSource,
		datasources.NewProxmoxClusterDataSource,
	}
	// The twenty per-instance collector inventories are declared as a table
	// rather than twenty near-identical files -- see internal/datasources/inventory.go.
	ds = append(ds, datasources.InventoryDataSources()...)
	// The cluster-scoped and organization-wide Proxmox inventories serve the
	// same rows on different routes, and share those field tables -- see
	// internal/datasources/proxmox_inventory_tables.go.
	return append(ds, datasources.ProxmoxInventoryDataSources()...)
}
