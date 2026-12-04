package datasources

import (
	"context"
	"fmt"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
)

// fivenines_organization_qemu_vms is the fleet-wide counterpart of the
// per-instance fivenines_qemu_vms. The rows are the same QemuVm shape, so the
// field table is read off the per-instance collector rather than restated (the
// proxmox_inventory_tables.go rule: one copy, so the two cannot drift). What
// differs is the scope argument (an optional host_id filter instead of a
// required instance_id) and the collector block, which counts instances because
// `enabled` has no single value across a fleet.

var _ datasource.DataSourceWithConfigure = &organizationQemuVMsDataSource{}

const organizationQemuVMsName = "organization_qemu_vms"

type organizationQemuVMsDataSource struct {
	client *client.Client
}

func NewOrganizationQemuVMsDataSource() datasource.DataSource {
	return &organizationQemuVMsDataSource{}
}

// organizationQemuVMFields are the per-instance rows, with the one description
// whose wording is instance-scoped widened to the fleet.
var organizationQemuVMFields = proxmoxRowFields("qemu_vms", map[string]string{
	"host_id": "The instance (host) UUID this VM runs on. A VM name is unique only per instance, so " +
		"group or match on this with `vm_name`, or correlate on `vm_uuid`.",
})

// organizationQemuVMFilters are the per-instance filters plus host_id, the
// filter that narrows the fleet back to one instance.
var organizationQemuVMFilters = append([]inventoryFilter{{
	name: "host_id",
	kind: fieldString,
	desc: "Narrow to one instance: the uuid the rows publish as `host_id`, the same id " +
		"`fivenines_instance` exposes. AN ID THE TOKEN CANNOT SEE IS AN ERROR, NEVER AN EMPTY LIST: " +
		"an instance outside the organization (or outside a Service-scoped membership's reach) is " +
		"a 400 naming it as unknown. `fivenines_qemu_vms` is the per-instance equivalent, and the one " +
		"that also says whether an empty list means \"no VMs\" or \"collector switched off\".",
}}, collectorFilters("qemu_vms")...)

// collectorFilters returns a per-instance collector's filter table. It panics
// on an unknown name, a typo in a package-level declaration that would
// otherwise ship a data source with no filters.
func collectorFilters(name string) []inventoryFilter {
	for _, c := range inventoryCollectors {
		if c.name == name {
			return c.filters
		}
	}
	panic(fmt.Sprintf("collectorFilters: no collector named %q", name))
}

func (d *organizationQemuVMsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + organizationQemuVMsName
}

func (d *organizationQemuVMsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	rowAttrs := make(map[string]schema.Attribute, len(organizationQemuVMFields))
	for _, f := range organizationQemuVMFields {
		rowAttrs[f.name] = rowAttribute(f)
	}

	attrs := map[string]schema.Attribute{
		organizationQemuVMsName: schema.ListNestedAttribute{
			Description:  "The VMs, across every instance with the QEMU collector switched on.",
			Computed:     true,
			NestedObject: schema.NestedAttributeObject{Attributes: rowAttrs},
		},
		"collector": schema.SingleNestedAttribute{
			Description: "How much of the fleet the list is drawn from. Read it before treating an empty list " +
				"as \"no VMs\": `enabled_instances = 0` means nothing is looking.",
			Computed: true,
			Attributes: map[string]schema.Attribute{
				"name": schema.StringAttribute{
					Description: "The collector's feature key (`qemu`).",
					Computed:    true,
				},
				"enabled_instances": schema.Int64Attribute{
					Description: "How many of the instances the token can see have the QEMU collector switched ON. " +
						"This is the population the rows are drawn from. **Zero means nothing is looking**: an " +
						"empty list then says nothing about whether you run any VMs.",
					Computed: true,
				},
				"total_instances": schema.Int64Attribute{
					Description: "How many instances the token can see in total: the organization's, or the ones a " +
						"Service-scoped membership reaches.",
					Computed: true,
				},
			},
		},
	}
	for _, f := range organizationQemuVMFilters {
		attrs[f.name] = filterAttribute(f)
	}

	resp.Schema = schema.Schema{
		Description: "Every QEMU/KVM virtual machine in the organization, across every instance, in one read: " +
			"the fleet-wide counterpart of `fivenines_qemu_vms`, which reads one instance. \"Which VMs in my " +
			"organization are shut off\" is one data source here instead of one per host.\n\n" +
			"THE METRIC VALUES ARE FRESHNESS-GATED, exactly as on the per-instance data source: `cpu_percent` and " +
			"the five fields beside it are null once `metrics_fresh` is false, never the last known number. A " +
			"null there is \"no current sample\", never \"idle\".\n\n" +
			"A VM REMOVED FROM LIBVIRT IS LISTED AND FLAGGED, NOT HIDDEN: the row stays with `vanished = true` and " +
			"`vanished_at` set, even though every dashboard surface hides it, because hiding rows is how an " +
			"inventory sync misses the removal it most needed to see. Set `vanished = false` for parity with the " +
			"dashboard.\n\n" +
			"THE POPULATION is the VMs on instances whose QEMU collector is switched ON, among the instances the " +
			"token can see. A switched-off instance's leftover rows are reachable only through " +
			"`fivenines_qemu_vms`, whose collector block tells them apart from live ones.\n\n" +
			"`stale` is measured against the ORGANIZATION's offline threshold, not a fixed window; a stale VM is " +
			"listed and flagged, never hidden.",
		Attributes: attrs,
	}
}

func (d *organizationQemuVMsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configureClient(req, resp)
}

func (d *organizationQemuVMsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	filters, configured := readInventoryFilters(ctx, req.Config, organizationQemuVMFilters, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	rows, status, err := d.client.ListOrganizationQemuVMs(ctx, filters)
	if err != nil {
		resp.Diagnostics.AddError("Error listing "+organizationQemuVMsName, err.Error())
		return
	}
	if status == nil {
		resp.Diagnostics.AddError(
			"Missing collector block",
			"The API response for qemu_vms carried no `collector` block, so an empty list cannot be told apart "+
				"from a fleet where nothing is looking. This is an API contract violation.",
		)
		return
	}

	rowList := inventoryRowList(organizationQemuVMFields, rows, organizationQemuVMsName, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	collectorObj, diags := types.ObjectValue(map[string]attr.Type{
		"name":              types.StringType,
		"enabled_instances": types.Int64Type,
		"total_instances":   types.Int64Type,
	}, map[string]attr.Value{
		"name":              types.StringValue(status.Name),
		"enabled_instances": types.Int64Value(status.EnabledInstances),
		"total_instances":   types.Int64Value(status.TotalInstances),
	})
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	stateType, ok := resp.State.Schema.Type().(basetypes.ObjectType)
	if !ok {
		resp.Diagnostics.AddError("Unexpected schema type",
			fmt.Sprintf("Expected an object type for %s, got %T.", organizationQemuVMsName, resp.State.Schema.Type()))
		return
	}
	stateAttrs := map[string]attr.Value{
		organizationQemuVMsName: rowList,
		"collector":             collectorObj,
	}
	for name, v := range configured {
		stateAttrs[name] = v
	}

	state, diags := types.ObjectValue(stateType.AttrTypes, stateAttrs)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}
