package datasources

import (
	"context"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ datasource.DataSource = &mongodbDeploymentsDataSource{}
	_ datasource.DataSource = &mongodbDeploymentDataSource{}
)

// The derived-verdict contract is the same on both data sources, so it is
// written once.
const mongodbVerdictContract = "THE VERDICT IS DERIVED AT READ, WITH ITS PROVENANCE. `status`, `has_primary` and " +
	"`primary_name` fold the deployment's FRESH reporters on every read. `has_primary` IS THREE-VALUED: " +
	"`true` means a fresh view that read the replica set names a primary (the highest term's), `false` that " +
	"fresh views read the set and none names one (writes are blocked), and NULL means UNKNOWN, never \"no " +
	"primary\": a standalone, a `stale` deployment, or no fresh view could read the set. A consumer that " +
	"treats null as false pages on a monitoring outage. `stale`, `fresh_reporter_count` and " +
	"`authoritative_host_id` say whether anyone is watching.\n\n" +
	"A replica set is ONE deployment however many of its members run the agent: it is merged from the " +
	"views of every instance whose agent reads one of its members (`mongodb_enabled` on " +
	"`fivenines_instance`). The member counts are the member rows the authoritative view last wrote, " +
	"a different signal from `stale`, and are null (never 0) when there are none."

type mongodbDeploymentsDataSource struct {
	client *client.Client
}

type mongodbDeploymentDataSource struct {
	client *client.Client
}

type mongodbDeploymentsModel struct {
	Query              types.String             `tfsdk:"query"`
	UpdatedSince       types.String             `tfsdk:"updated_since"`
	Kind               types.String             `tfsdk:"kind"`
	Stale              types.Bool               `tfsdk:"stale"`
	Order              types.String             `tfsdk:"order"`
	Direction          types.String             `tfsdk:"direction"`
	MongodbDeployments []mongodbDeploymentModel `tfsdk:"mongodb_deployments"`
}

type mongodbDeploymentModel struct {
	ID                  types.String `tfsdk:"id"`
	Name                types.String `tfsdk:"name"`
	Kind                types.String `tfsdk:"kind"`
	SetName             types.String `tfsdk:"set_name"`
	Configsvr           types.Bool   `tfsdk:"configsvr"`
	ConfigServerSet     types.String `tfsdk:"config_server_set"`
	Version             types.String `tfsdk:"version"`
	Status              types.String `tfsdk:"status"`
	HasPrimary          types.Bool   `tfsdk:"has_primary"`
	PrimaryName         types.String `tfsdk:"primary_name"`
	MembersHealthy      types.Int64  `tfsdk:"members_healthy"`
	MembersTotal        types.Int64  `tfsdk:"members_total"`
	MaxLagS             types.Int64  `tfsdk:"max_lag_s"`
	MaxLagMS            types.Int64  `tfsdk:"max_lag_ms"`
	Stale               types.Bool   `tfsdk:"stale"`
	ReporterCount       types.Int64  `tfsdk:"reporter_count"`
	FreshReporterCount  types.Int64  `tfsdk:"fresh_reporter_count"`
	AuthoritativeHostID types.String `tfsdk:"authoritative_host_id"`
	MembersWrittenAt    types.String `tfsdk:"members_written_at"`
	CreatedAt           types.String `tfsdk:"created_at"`
	UpdatedAt           types.String `tfsdk:"updated_at"`
}

// mongodbDeploymentDetailModel is mongodbDeploymentModel plus the members and
// reporters the index omits: two models for the reason
// proxmoxClusterDetailModel gives.
type mongodbDeploymentDetailModel struct {
	mongodbDeploymentModel
	Members   []mongodbMemberModel   `tfsdk:"members"`
	Reporters []mongodbReporterModel `tfsdk:"reporters"`
}

type mongodbMemberModel struct {
	Name            types.String  `tfsdk:"name"`
	StateStr        types.String  `tfsdk:"state_str"`
	Health          types.Int64   `tfsdk:"health"`
	LagS            types.Int64   `tfsdk:"lag_s"`
	LagMS           types.Int64   `tfsdk:"lag_ms"`
	EffectiveLagS   types.Int64   `tfsdk:"effective_lag_s"`
	EffectiveLagMS  types.Int64   `tfsdk:"effective_lag_ms"`
	PingMS          types.Int64   `tfsdk:"ping_ms"`
	UptimeS         types.Int64   `tfsdk:"uptime_s"`
	Priority        types.Float64 `tfsdk:"priority"`
	Votes           types.Int64   `tfsdk:"votes"`
	Hidden          types.Bool    `tfsdk:"hidden"`
	ArbiterOnly     types.Bool    `tfsdk:"arbiter_only"`
	SecondaryDelayS types.Int64   `tfsdk:"secondary_delay_s"`
	HostID          types.String  `tfsdk:"host_id"`
	LastSyncedAt    types.String  `tfsdk:"last_synced_at"`
}

type mongodbReporterModel struct {
	HostID               types.String `tfsdk:"host_id"`
	HostName             types.String `tfsdk:"host_name"`
	Fresh                types.Bool   `tfsdk:"fresh"`
	Authoritative        types.Bool   `tfsdk:"authoritative"`
	Reachable            types.Bool   `tfsdk:"reachable"`
	ServerStatusOK       types.Bool   `tfsdk:"server_status_ok"`
	ReplStatusOK         types.Bool   `tfsdk:"repl_status_ok"`
	ReplConfigOK         types.Bool   `tfsdk:"repl_config_ok"`
	OplogOK              types.Bool   `tfsdk:"oplog_ok"`
	InMajority           types.Bool   `tfsdk:"in_majority"`
	SeesPrimary          types.Bool   `tfsdk:"sees_primary"`
	CompletenessScore    types.Int64  `tfsdk:"completeness_score"`
	MaxCompletenessScore types.Int64  `tfsdk:"max_completeness_score"`
	MemberName           types.String `tfsdk:"member_name"`
	MyStateStr           types.String `tfsdk:"my_state_str"`
	PrimarySeen          types.String `tfsdk:"primary_seen"`
	TermSeen             types.Int64  `tfsdk:"term_seen"`
	MembersTotalSeen     types.Int64  `tfsdk:"members_total_seen"`
	MembersHealthySeen   types.Int64  `tfsdk:"members_healthy_seen"`
	MembersDownSeen      types.List   `tfsdk:"members_down_seen"`
	LastError            types.String `tfsdk:"last_error"`
	LastSyncedAt         types.String `tfsdk:"last_synced_at"`
	ReceivedAt           types.String `tfsdk:"received_at"`
}

func NewMongodbDeploymentsDataSource() datasource.DataSource {
	return &mongodbDeploymentsDataSource{}
}

func NewMongodbDeploymentDataSource() datasource.DataSource {
	return &mongodbDeploymentDataSource{}
}

func (d *mongodbDeploymentsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_mongodb_deployments"
}

func (d *mongodbDeploymentDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_mongodb_deployment"
}

// mongodbDeploymentAttributes are the fields both the index rows and the single
// deployment publish.
func mongodbDeploymentAttributes() map[string]schema.Attribute {
	computedString := func(description string) schema.StringAttribute {
		return schema.StringAttribute{Description: description, Computed: true}
	}
	computedInt := func(description string) schema.Int64Attribute {
		return schema.Int64Attribute{Description: description, Computed: true}
	}
	computedBool := func(description string) schema.BoolAttribute {
		return schema.BoolAttribute{Description: description, Computed: true}
	}
	return map[string]schema.Attribute{
		"id": computedString("The deployment's uuid -- what `fivenines_mongodb_deployment` takes, and the " +
			"dashboard's `/mongodb/{id}`."),
		"name":      computedString("The replica set name, or `Standalone (<instance>)` for a standalone mongod."),
		"kind":      computedString("`replica_set` or `standalone`."),
		"set_name":  computedString("The replica set name. Null for a standalone."),
		"configsvr": computedBool("Whether this replica set is a sharded cluster's config server set."),
		"config_server_set": computedString("For a shard's replica set, the config server set it belongs " +
			"to. Null otherwise."),
		"version": computedString("The MongoDB version. Null when not reported."),
		"status": computedString("One word, derived at read: `healthy` (every member serves and a primary " +
			"accepts writes), `degraded` (a member is down or not in a serving state), `no_primary` (writes " +
			"are blocked), `unreachable` (a standalone whose agent cannot reach its mongod), `unknown` (a " +
			"replica set no fresh agent could read this minute) or `stale` (no agent has reported the " +
			"deployment recently)."),
		"has_primary": computedBool("Whether the set has a primary. THREE-VALUED: null means UNKNOWN, never " +
			"\"no primary\" -- a standalone, a `stale` deployment, or no fresh view could read the set. " +
			"Treating null as false pages on a monitoring outage."),
		"primary_name": computedString("The member (`host:port`) the highest term's view calls PRIMARY: two " +
			"members can briefly both claim it, and the higher term is the real one. Null without a primary."),
		"members_healthy": computedInt("Member rows that are up and PRIMARY, SECONDARY or ARBITER. Null, " +
			"never 0, when there are no member rows (a standalone, or a set no agent has read yet)."),
		"members_total": computedInt("Member rows. Null, never 0, when there are none."),
		"max_lag_s": computedInt("The largest replication lag behind the primary in whole seconds (rounded " +
			"down), less each member's configured secondary delay. Null when no member has one."),
		"max_lag_ms": computedInt("The same lag in milliseconds: from the members' `lag_ms` (agent 1.24.0 " +
			"or later), else their whole-second `lag_s` times 1000. Null when no member has one."),
		"stale": computedBool("No reporter has checked in inside the organization's offline threshold. Read " +
			"off the same snapshot as `status`."),
		"reporter_count": computedInt("Every instance reporting this deployment, fresh or not."),
		"fresh_reporter_count": computedInt("The reporters the verdict was derived FROM. Zero means nothing " +
			"is watching."),
		"authoritative_host_id": computedString("The most complete fresh view, whose read wrote the members. " +
			"Null while stale, and when it is a host outside the API key's reach."),
		"members_written_at": computedString("When the authoritative view last wrote the member rows."),
		"created_at":         computedString("When the deployment was first recorded."),
		"updated_at": computedString("When the deployment's own columns last changed (the name, the " +
			"version, the sharding role). The status, the primary and the freshness are derived on every " +
			"read and move WITHOUT touching this, so `updated_since` is not a health change feed."),
	}
}

func (d *mongodbDeploymentsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "The organization's MongoDB deployments -- the replica sets and standalone mongods " +
			"behind the dashboard's `/mongodb`, each with its derived status. For an API key held by a " +
			"Service-scoped membership, only the deployments an instance it reaches reports.\n\n" +
			mongodbVerdictContract + "\n\n" +
			"There is no `status` filter, for the reason the cluster lists have no health one: the verdict " +
			"is a fold over the reporter set, and a second implementation in SQL is how a filter starts " +
			"disagreeing with the field. `stale` IS filterable -- it has an exact SQL twin.",
		Attributes: map[string]schema.Attribute{
			"query": schema.StringAttribute{
				Description: "Case-insensitive substring match on the replica set name, the config server " +
					"set or the version (the API's `q` filter).",
				Optional: true,
			},
			"updated_since": schema.StringAttribute{
				Description: "Only return deployments whose `updated_at` is at or after this ISO8601 " +
					"timestamp. Inclusive. NOT a health change feed -- see `updated_at`.",
				Optional: true,
			},
			"kind": schema.StringAttribute{
				Description: "`replica_set` or `standalone`. Omit for both.",
				Optional:    true,
				Validators: []validator.String{
					stringvalidator.OneOf("standalone", "replica_set"),
				},
			},
			"stale": schema.BoolAttribute{
				Description: "Freshness filter, built on the organization's offline threshold. `false` " +
					"returns the deployments at least one instance is currently reporting; `true` returns the " +
					"rest. The two values partition the collection -- a deployment with no reporter at all " +
					"counts as stale. Omit for both.",
				Optional: true,
			},
			"order": schema.StringAttribute{
				Description: "Column to sort by: `set_name` (the default, the order `/mongodb` lists them " +
					"in; a standalone has no set name, so it sorts last in ascending order and first with " +
					"`direction = \"desc\"`), `kind`, `created_at` or `updated_at`.",
				Optional: true,
				Validators: []validator.String{
					stringvalidator.OneOf("set_name", "kind", "created_at", "updated_at"),
				},
			},
			"direction": schema.StringAttribute{
				Description: `Sort direction: "asc" or "desc". Defaults to "asc".`,
				Optional:    true,
				Validators: []validator.String{
					stringvalidator.OneOf("asc", "desc"),
				},
			},
			"mongodb_deployments": schema.ListNestedAttribute{
				Description:  "Matching deployments, each with its derived status and provenance.",
				Computed:     true,
				NestedObject: schema.NestedAttributeObject{Attributes: mongodbDeploymentAttributes()},
			},
		},
	}
}

func (d *mongodbDeploymentDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	attrs := mongodbDeploymentAttributes()
	// id is the argument here, not a computed column.
	attrs["id"] = schema.StringAttribute{
		Description: "The deployment's uuid, as `fivenines_mongodb_deployments` lists it. A malformed id is " +
			"a 404, never a 500; so is one outside the API key's reach. An empty id is refused at plan time.",
		Required:   true,
		Validators: singleItemIDValidators(),
	}
	attrs["members"] = schema.ListNestedAttribute{
		Description: "The replica set's members by name, as the authoritative view last read them. Empty " +
			"for a standalone.",
		Computed:     true,
		NestedObject: schema.NestedAttributeObject{Attributes: mongodbMemberAttributes()},
	}
	attrs["reporters"] = schema.ListNestedAttribute{
		Description: "The per-instance breakdown, most complete first -- the \"Reporting instances\" card " +
			"of the deployment's page, which the `fivenines_mongodb_deployments` index omits.",
		Computed:     true,
		NestedObject: schema.NestedAttributeObject{Attributes: mongodbReporterAttributes()},
	}

	resp.Schema = schema.Schema{
		Description: "One MongoDB deployment, plus its `members` and the per-instance `reporters` the " +
			"`fivenines_mongodb_deployments` index omits.\n\n" +
			mongodbVerdictContract + "\n\n" +
			"EACH REPORTER ROW IS PROVENANCE, NOT A SECOND VERDICT. `primary_seen` and `members_down_seen` " +
			"are what THAT instance's agent read, and a view outside the majority (`in_majority = false`) " +
			"really does see the majority as down. Read `fresh` first; `authoritative` marks the elected " +
			"view, whose read wrote the members.",
		Attributes: attrs,
	}
}

func mongodbMemberAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"name": schema.StringAttribute{
			Description: "`host:port`, the member's name in the replica set config.",
			Computed:    true,
		},
		"state_str": schema.StringAttribute{
			Description: "MongoDB's own state word (PRIMARY, SECONDARY, ARBITER, RECOVERING, STARTUP2, " +
				"DOWN, ...). Not a closed set.",
			Computed: true,
		},
		"health": schema.Int64Attribute{
			Description: "1 = up, 0 = down, by the reading member's heartbeat. A DOWN member keeps its row " +
				"while it is in the set's config.",
			Computed: true,
		},
		"lag_s": schema.Int64Attribute{
			Description: "Whole seconds behind the primary, from `optimeDate` (a member 250 ms behind reads " +
				"0 or 1). Null when MongoDB gives none (arbiter, down, initial sync).",
			Computed: true,
		},
		"lag_ms": schema.Int64Attribute{
			Description: "Milliseconds behind the primary, from `lastAppliedWallTime` (agent 1.24.0 or " +
				"later). Null for an older agent, MongoDB 4.4.1, and wherever `lag_s` is.",
			Computed: true,
		},
		"effective_lag_s": schema.Int64Attribute{
			Description: "`effective_lag_ms` in whole seconds, rounded down: what a lag alert compares. Null " +
				"when the member has no lag.",
			Computed: true,
		},
		"effective_lag_ms": schema.Int64Attribute{
			Description: "The lag less `secondary_delay_s`, never below 0, in milliseconds: from `lag_ms` " +
				"when present, else `lag_s` times 1000. Null when both are.",
			Computed: true,
		},
		"ping_ms":  schema.Int64Attribute{Description: "Heartbeat round trip to the member, in milliseconds.", Computed: true},
		"uptime_s": schema.Int64Attribute{Description: "The member's uptime, in seconds.", Computed: true},
		"priority": schema.Float64Attribute{Description: "The member's configured election priority.", Computed: true},
		"votes":    schema.Int64Attribute{Description: "The member's configured votes.", Computed: true},
		"hidden":   schema.BoolAttribute{Description: "Whether the member is configured hidden.", Computed: true},
		"arbiter_only": schema.BoolAttribute{
			Description: "Whether the member is an arbiter.",
			Computed:    true,
		},
		"secondary_delay_s": schema.Int64Attribute{
			Description: "The member's configured secondary delay, in seconds.",
			Computed:    true,
		},
		"host_id": schema.StringAttribute{
			Description: "The instance whose agent reads this member -- the join key back to a " +
				"`fivenines_instance`. Null both when no agent runs there and when that instance is outside " +
				"the API key's reach.",
			Computed: true,
		},
		"last_synced_at": schema.StringAttribute{
			Description: "When the member row was last written.",
			Computed:    true,
		},
	}
}

func mongodbReporterAttributes() map[string]schema.Attribute {
	flag := func(description string) schema.BoolAttribute {
		return schema.BoolAttribute{Description: description, Computed: true}
	}
	return map[string]schema.Attribute{
		"host_id": schema.StringAttribute{
			Description: "UUID of the reporting instance. Null for an instance outside the API key's reach, " +
				"and several rows can be null at once, so it is not a key of the list.",
			Computed: true,
		},
		"host_name": schema.StringAttribute{
			Description: "The instance's display name, else its hostname. Null for an instance outside the " +
				"API key's reach.",
			Computed: true,
		},
		"fresh": flag("Whether this row is recent enough to count toward the verdict. The window is the " +
			"ORGANIZATION's offline threshold. READ THIS FIRST."),
		"authoritative": flag("The elected writer of the member rows: exactly one fresh reporter per read, " +
			"none while stale. Equally complete reporters take turns, so it can change between two reads."),
		"reachable": flag("Whether the agent reached its local mongod on its last tick. `false` is " +
			"\"cannot reach\", distinct from \"not reporting\" (`fresh = false`)."),
		"server_status_ok": flag("Whether serverStatus answered. This and the three flags below report CALL " +
			"success, not agreement between instances."),
		"repl_status_ok": flag("Whether replSetGetStatus answered."),
		"repl_config_ok": flag("Whether replSetGetConfig answered."),
		"oplog_ok":       flag("Whether the oplog could be read."),
		"in_majority":    flag("Whether this view sees a voting majority of the set healthy."),
		"sees_primary":   flag("Whether this view names a primary."),
		"completeness_score": schema.Int64Attribute{
			Description: "How much of the collection this view carries (reachable 32, repl_status_ok 16, " +
				"in_majority 8, sees_primary 4, repl_config_ok 2, oplog_ok 1), and the precedence key for the " +
				"authoritative election. Read it against `max_completeness_score`.",
			Computed: true,
		},
		"max_completeness_score": schema.Int64Attribute{
			Description: "The denominator for `completeness_score`.",
			Computed:    true,
		},
		"member_name": schema.StringAttribute{
			Description: "This instance's own mongod, by its name in the set's config.",
			Computed:    true,
		},
		"my_state_str": schema.StringAttribute{
			Description: "This instance's own member state, MongoDB's word.",
			Computed:    true,
		},
		"primary_seen": schema.StringAttribute{
			Description: "The primary THIS view names, which is not the deployment's `primary_name`.",
			Computed:    true,
		},
		"term_seen": schema.Int64Attribute{
			Description: "The election term of this view, which settles two simultaneous PRIMARY claims.",
			Computed:    true,
		},
		"members_total_seen": schema.Int64Attribute{
			Description: "This view's member count, null when it has none.",
			Computed:    true,
		},
		"members_healthy_seen": schema.Int64Attribute{
			Description: "This view's healthy member count, null when it has none.",
			Computed:    true,
		},
		"members_down_seen": schema.ListAttribute{
			Description: "The members this view calls down. Null when it has no verdict, which is not the " +
				"same as an empty list.",
			ElementType: types.StringType,
			Computed:    true,
		},
		"last_error": schema.StringAttribute{
			Description: "The agent's own words when the collection failed. Null when it did not, and for an " +
				"instance outside the API key's reach.",
			Computed: true,
		},
		"last_synced_at": schema.StringAttribute{
			Description: "When this view was stored. A server clock, never the agent's.",
			Computed:    true,
		},
		"received_at": schema.StringAttribute{
			Description: "When the tick carrying this view arrived. Also a server clock.",
			Computed:    true,
		},
	}
}

func (d *mongodbDeploymentsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configureClient(req, resp)
}

func (d *mongodbDeploymentDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configureClient(req, resp)
}

func (d *mongodbDeploymentsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var state mongodbDeploymentsModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	deployments, err := d.client.ListMongodbDeployments(ctx, client.MongodbDeploymentListOptions{
		Query:        filterString(state.Query),
		UpdatedSince: filterString(state.UpdatedSince),
		Kind:         filterString(state.Kind),
		Stale:        filterBool(state.Stale),
		Order:        filterString(state.Order),
		Direction:    filterString(state.Direction),
	})
	if err != nil {
		resp.Diagnostics.AddError("Error listing MongoDB deployments", err.Error())
		return
	}

	// Non-nil even when nothing matches: a null list breaks length()/for_each.
	state.MongodbDeployments = make([]mongodbDeploymentModel, 0, len(deployments))
	for _, dep := range deployments {
		state.MongodbDeployments = append(state.MongodbDeployments, mongodbDeploymentRow(dep))
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (d *mongodbDeploymentDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var state mongodbDeploymentDetailModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	deployment, err := d.client.GetMongodbDeployment(ctx, state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Error reading MongoDB deployment", err.Error())
		return
	}

	// The CONFIGURED id is preserved -- see the note in cephClusterDataSource.Read.
	id := state.ID
	state.mongodbDeploymentModel = mongodbDeploymentRow(*deployment)
	state.ID = id

	state.Members = make([]mongodbMemberModel, 0, len(deployment.Members))
	for _, m := range deployment.Members {
		state.Members = append(state.Members, mongodbMemberModel{
			Name:            types.StringValue(m.Name),
			StateStr:        optionalString(m.StateStr),
			Health:          optionalInt64(m.Health),
			LagS:            optionalInt64(m.LagS),
			LagMS:           optionalInt64(m.LagMS),
			EffectiveLagS:   optionalInt64(m.EffectiveLagS),
			EffectiveLagMS:  optionalInt64(m.EffectiveLagMS),
			PingMS:          optionalInt64(m.PingMS),
			UptimeS:         optionalInt64(m.UptimeS),
			Priority:        optionalFloat64(m.Priority),
			Votes:           optionalInt64(m.Votes),
			Hidden:          optionalBool(m.Hidden),
			ArbiterOnly:     optionalBool(m.ArbiterOnly),
			SecondaryDelayS: optionalInt64(m.SecondaryDelayS),
			HostID:          optionalString(m.HostID),
			LastSyncedAt:    optionalString(m.LastSyncedAt),
		})
	}

	state.Reporters = make([]mongodbReporterModel, 0, len(deployment.Reporters))
	for _, r := range deployment.Reporters {
		// A nil slice is the API's null ("no verdict"), which must not read
		// as the empty list ("nothing down").
		down := types.ListNull(types.StringType)
		if r.MembersDownSeen != nil {
			values := make([]attr.Value, 0, len(r.MembersDownSeen))
			for _, name := range r.MembersDownSeen {
				values = append(values, types.StringValue(name))
			}
			list, diags := types.ListValue(types.StringType, values)
			resp.Diagnostics.Append(diags...)
			if resp.Diagnostics.HasError() {
				return
			}
			down = list
		}
		state.Reporters = append(state.Reporters, mongodbReporterModel{
			HostID:               optionalString(r.HostID),
			HostName:             optionalString(r.HostName),
			Fresh:                types.BoolValue(r.Fresh),
			Authoritative:        types.BoolValue(r.Authoritative),
			Reachable:            types.BoolValue(r.Reachable),
			ServerStatusOK:       types.BoolValue(r.ServerStatusOK),
			ReplStatusOK:         types.BoolValue(r.ReplStatusOK),
			ReplConfigOK:         types.BoolValue(r.ReplConfigOK),
			OplogOK:              types.BoolValue(r.OplogOK),
			InMajority:           types.BoolValue(r.InMajority),
			SeesPrimary:          types.BoolValue(r.SeesPrimary),
			CompletenessScore:    types.Int64Value(r.CompletenessScore),
			MaxCompletenessScore: types.Int64Value(r.MaxCompletenessScore),
			MemberName:           optionalString(r.MemberName),
			MyStateStr:           optionalString(r.MyStateStr),
			PrimarySeen:          optionalString(r.PrimarySeen),
			TermSeen:             optionalInt64(r.TermSeen),
			MembersTotalSeen:     optionalInt64(r.MembersTotalSeen),
			MembersHealthySeen:   optionalInt64(r.MembersHealthySeen),
			MembersDownSeen:      down,
			LastError:            optionalString(r.LastError),
			LastSyncedAt:         optionalString(r.LastSyncedAt),
			ReceivedAt:           optionalString(r.ReceivedAt),
		})
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func mongodbDeploymentRow(d client.MongodbDeployment) mongodbDeploymentModel {
	return mongodbDeploymentModel{
		ID:                  types.StringValue(d.ID),
		Name:                types.StringValue(d.Name),
		Kind:                types.StringValue(d.Kind),
		SetName:             optionalString(d.SetName),
		Configsvr:           types.BoolValue(d.Configsvr),
		ConfigServerSet:     optionalString(d.ConfigServerSet),
		Version:             optionalString(d.Version),
		Status:              types.StringValue(d.Status),
		HasPrimary:          optionalBool(d.HasPrimary),
		PrimaryName:         optionalString(d.PrimaryName),
		MembersHealthy:      optionalInt64(d.MembersHealthy),
		MembersTotal:        optionalInt64(d.MembersTotal),
		MaxLagS:             optionalInt64(d.MaxLagS),
		MaxLagMS:            optionalInt64(d.MaxLagMS),
		Stale:               types.BoolValue(d.Stale),
		ReporterCount:       types.Int64Value(d.ReporterCount),
		FreshReporterCount:  types.Int64Value(d.FreshReporterCount),
		AuthoritativeHostID: optionalString(d.AuthoritativeHostID),
		MembersWrittenAt:    optionalString(d.MembersWrittenAt),
		CreatedAt:           optionalString(d.CreatedAt),
		UpdatedAt:           optionalString(d.UpdatedAt),
	}
}
