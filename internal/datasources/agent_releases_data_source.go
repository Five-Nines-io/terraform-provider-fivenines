package datasources

import (
	"context"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSourceWithConfigure = &agentReleasesDataSource{}

// agentReleasesMaxLimit is the server's MAX_LIMIT. Above it the server clamps
// silently, so a configuration asking for more would get 200 rows and read them
// as the whole answer it asked for; the validator says so at plan time instead.
const agentReleasesMaxLimit = 200

type agentReleasesDataSource struct {
	client *client.Client
}

type agentReleasesModel struct {
	Since types.String `tfsdk:"since"`
	Limit types.Int64  `tfsdk:"limit"`

	AgentReleases []agentReleaseModel `tfsdk:"agent_releases"`
	ReturnedCount types.Int64         `tfsdk:"returned_count"`
	MatchingCount types.Int64         `tfsdk:"matching_count"`
	FetchedAt     types.String        `tfsdk:"fetched_at"`
	Stale         types.Bool          `tfsdk:"stale"`
}

type agentReleaseModel struct {
	Version     types.String `tfsdk:"version"`
	Tag         types.String `tfsdk:"tag"`
	PublishedAt types.String `tfsdk:"published_at"`
	URL         types.String `tfsdk:"url"`
	Notes       types.String `tfsdk:"notes"`
}

func NewAgentReleasesDataSource() datasource.DataSource {
	return &agentReleasesDataSource{}
}

func (d *agentReleasesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_agent_releases"
}

func (d *agentReleasesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists the published releases of the FiveNines monitoring agent, newest version first, with the " +
			"notes for each. Not organization data: every caller gets the same list.\n\n" +
			"Pass an instance's `client_version` as `since` to get exactly the releases that instance is missing, " +
			"which is what upgrading it would deliver.\n\n" +
			"**Compare `returned_count` with `matching_count` before treating the list as complete.** The answer " +
			"is capped at `limit` (25 by default), so `returned_count < matching_count` means you are holding part " +
			"of it.\n\n" +
			"**An unreachable release list fails the read; it is never an empty list.** When the server cannot " +
			"establish the list upstream it answers 502, and this data source reports that error rather than " +
			"`[]`, which an upgrade script would read as \"the fleet is current\". When the server serves its " +
			"last-good copy instead, `stale` is true and `fetched_at` says how old that copy is.\n\n" +
			"Prereleases and test builds are never listed: only what the published update command installs.",
		Attributes: map[string]schema.Attribute{
			"since": schema.StringAttribute{
				Description: "Only releases strictly newer than this version, for example `1.16.0` or `v1.16.0` " +
					"(EXCLUSIVE, so an instance's `client_version` returns what it is missing and not what it " +
					"already runs). A release's `tag` can be passed straight back. A value that is not a version " +
					"number is a 400 at read time.",
				Optional: true,
				Validators: []validator.String{
					// An empty string would be dropped from the query and widen the
					// answer to every release, which is not what an empty filter means.
					stringvalidator.LengthAtLeast(1),
				},
			},
			"limit": schema.Int64Attribute{
				Description: "Maximum releases to return, from 1 to 200. The server returns 25 when unset.",
				Optional:    true,
				Validators: []validator.Int64{
					int64validator.Between(1, agentReleasesMaxLimit),
				},
			},
			"agent_releases": schema.ListNestedAttribute{
				Description: "The releases, ordered by version rather than by publish date, so a backport " +
					"published after a newer release does not sort to the top.",
				Computed: true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"version": schema.StringAttribute{
							Description: "The release's version number, for example `1.18.0`.",
							Computed:    true,
						},
						"tag": schema.StringAttribute{
							Description: "The git tag the release was published under, for example `v1.18.0`.",
							Computed:    true,
						},
						"published_at": schema.StringAttribute{
							Description: "When the release was published. Null when the upstream release carries no date.",
							Computed:    true,
						},
						"url": schema.StringAttribute{
							Description: "The release on GitHub, where the checksums for each artifact are published.",
							Computed:    true,
						},
						"notes": schema.StringAttribute{
							Description: "The release notes, in Markdown, with the checksum block and the pull-request " +
								"attribution stripped. Null when the release was published without notes, which " +
								"means none were written rather than that nothing changed.",
							Computed: true,
						},
					},
				},
			},
			"returned_count": schema.Int64Attribute{
				Description: "How many releases `agent_releases` holds.",
				Computed:    true,
			},
			"matching_count": schema.Int64Attribute{
				Description: "How many releases matched `since` before `limit` capped the list. Above " +
					"`returned_count` means the list is partial.",
				Computed: true,
			},
			"fetched_at": schema.StringAttribute{
				Description: "When the server last read the list from upstream.",
				Computed:    true,
			},
			"stale": schema.BoolAttribute{
				Description: "True when the list is the server's last-good copy rather than a live read. During an " +
					"upstream outage \"nothing newer than your version\" means \"nothing known of at `fetched_at`\", " +
					"which is not the same answer as a successful all-clear.",
				Computed: true,
			},
		},
	}
}

func (d *agentReleasesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configureClient(req, resp)
}

func (d *agentReleasesDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var state agentReleasesModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	list, err := d.client.ListAgentReleases(ctx, client.AgentReleaseListOptions{
		Since: state.Since.ValueString(),
		Limit: state.Limit.ValueInt64(),
	})
	if err != nil {
		resp.Diagnostics.AddError("Error listing agent releases", err.Error())
		return
	}

	state.AgentReleases = make([]agentReleaseModel, len(list.Releases))
	for i, r := range list.Releases {
		state.AgentReleases[i] = agentReleaseModel{
			Version:     types.StringValue(r.Version),
			Tag:         types.StringValue(r.Tag),
			PublishedAt: optionalString(r.PublishedAt),
			URL:         types.StringValue(r.URL),
			Notes:       optionalString(r.Notes),
		}
	}

	// Without a meta block the counts are unknown, and publishing zeros would
	// read as "nothing matched", so they stay null.
	state.ReturnedCount = types.Int64Null()
	state.MatchingCount = types.Int64Null()
	state.FetchedAt = types.StringNull()
	state.Stale = types.BoolNull()
	if m := list.Meta; m != nil {
		state.ReturnedCount = types.Int64Value(m.ReturnedCount)
		state.MatchingCount = types.Int64Value(m.MatchingCount)
		state.FetchedAt = optionalString(m.FetchedAt)
		state.Stale = types.BoolValue(m.Stale)
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
