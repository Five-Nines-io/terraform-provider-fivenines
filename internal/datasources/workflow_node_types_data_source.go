package datasources

import (
	"context"
	"encoding/json"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSource = &workflowNodeTypesDataSource{}

type workflowNodeTypesDataSource struct {
	client *client.Client
}

type workflowNodeTypesModel struct {
	NodeTypes []workflowNodeTypeItem `tfsdk:"node_types"`
}

type workflowNodeTypeItem struct {
	Type        types.String `tfsdk:"type"`
	Name        types.String `tfsdk:"name"`
	Category    types.String `tfsdk:"category"`
	Description types.String `tfsdk:"description"`
	SchemaJSON  types.String `tfsdk:"schema_json"`
	Available   types.Bool   `tfsdk:"available"`
	JSON        types.String `tfsdk:"json"`
}

func NewWorkflowNodeTypesDataSource() datasource.DataSource {
	return &workflowNodeTypesDataSource{}
}

func (d *workflowNodeTypesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_workflow_node_types"
}

func (d *workflowNodeTypesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists the node types available to workflow execution graphs. Useful to validate an `execution_graph_json` against what the API actually supports before applying.",
		Attributes: map[string]schema.Attribute{
			"node_types": schema.ListNestedAttribute{
				Description: "List of node types.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"type": schema.StringAttribute{
							Description: "Node type identifier, as used in an execution graph.",
							Computed:    true,
						},
						"name": schema.StringAttribute{
							Description: "Deprecated: the API no longer returns a node name, so this is always an " +
								"empty string. Use `type`.",
							Computed:           true,
							DeprecationMessage: "The API no longer returns a node type's name, so this attribute is always empty and will be removed in a future major version. Use `type` instead.",
						},
						"category": schema.StringAttribute{
							Description: "Node category (trigger, condition, action, ...).",
							Computed:    true,
						},
						"description": schema.StringAttribute{
							Description: "Deprecated: the API no longer returns a node description, so this is " +
								"always an empty string. `schema_json` describes the node's data fields.",
							Computed:           true,
							DeprecationMessage: "The API no longer returns a node type's description, so this attribute is always empty and will be removed in a future major version. Read `schema_json` for the node's fields.",
						},
						"schema_json": schema.StringAttribute{
							Description: "The JSON Schema of the node's required and optional data fields, as a JSON " +
								"string: what each node's `data` in an `execution_graph_json` is validated against. " +
								"Use jsondecode() to read it. Null when the API sends none.",
							Computed: true,
						},
						"available": schema.BoolAttribute{
							Description: "Whether this organization may use the node type. Some types are gated on a " +
								"plan or rollout flag (the uptime and MQTT ones), and a graph referencing an " +
								"unavailable type is refused. Null when the API does not say.",
							Computed: true,
						},
						"json": schema.StringAttribute{
							Description: "The raw node type object as returned by the API, including its configuration schema. Use jsondecode() to read it.",
							Computed:    true,
						},
					},
				},
			},
		},
	}
}

func (d *workflowNodeTypesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configureClient(req, resp)
}

func (d *workflowNodeTypesDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	nodeTypes, err := d.client.ListNodeTypes(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Error listing node types", err.Error())
		return
	}

	var state workflowNodeTypesModel
	state.NodeTypes = make([]workflowNodeTypeItem, len(nodeTypes))
	for i, n := range nodeTypes {
		state.NodeTypes[i] = workflowNodeTypeItem{
			Type:        types.StringValue(n.Type),
			Name:        types.StringValue(n.Name),
			Category:    types.StringValue(n.Category),
			Description: types.StringValue(n.Description),
			SchemaJSON:  rawJSONString(n.Schema),
			Available:   optionalBool(n.Available),
			JSON:        types.StringValue(string(n.Raw)),
		}
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// rawJSONString carries a JSON value through as a string, null when the API
// sent none or sent a JSON null.
func rawJSONString(raw json.RawMessage) types.String {
	if len(raw) == 0 || string(raw) == "null" {
		return types.StringNull()
	}
	return types.StringValue(string(raw))
}
