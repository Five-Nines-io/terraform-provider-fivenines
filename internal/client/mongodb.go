package client

import (
	"context"
	"net/url"
	"strconv"
)

// MongodbDeployment is one organization-owned MongoDB deployment: a replica set
// merged from the views of the instances whose agents read one of its members,
// or a standalone mongod. The Proxmox cluster's shape and rules.
//
// THE STATUS IS DERIVED AT READ from the fresh reporters, with its provenance
// (Stale, FreshReporterCount, AuthoritativeHostID), and HasPrimary is
// three-valued: see the field. The member counts are the member rows the
// authoritative view last wrote, pointers because the API sends null (never 0)
// when there are none.
type MongodbDeployment struct {
	// ID is the uuid this endpoint's path segment takes.
	ID   string `json:"id"`
	Name string `json:"name"`
	// Kind is `standalone` or `replica_set`.
	Kind      string  `json:"kind"`
	SetName   *string `json:"set_name"`
	Configsvr bool    `json:"configsvr"`
	// ConfigServerSet is, for a shard's replica set, the config server set
	// it belongs to.
	ConfigServerSet *string `json:"config_server_set"`
	Version         *string `json:"version"`
	// Status is healthy, degraded, no_primary, unreachable, unknown or stale.
	Status string `json:"status"`
	// HasPrimary is THREE-VALUED. true: a fresh view that read the set names a
	// primary. false: fresh views read the set and none names one. null:
	// UNKNOWN, never "no primary" (a standalone, a stale deployment, or no
	// fresh view could read the set).
	HasPrimary          *bool   `json:"has_primary"`
	PrimaryName         *string `json:"primary_name"`
	MembersHealthy      *int64  `json:"members_healthy"`
	MembersTotal        *int64  `json:"members_total"`
	MaxLagS             *int64  `json:"max_lag_s"`
	MaxLagMS            *int64  `json:"max_lag_ms"`
	Stale               bool    `json:"stale"`
	ReporterCount       int64   `json:"reporter_count"`
	FreshReporterCount  int64   `json:"fresh_reporter_count"`
	AuthoritativeHostID *string `json:"authoritative_host_id"`
	MembersWrittenAt    *string `json:"members_written_at"`
	// Members and Reporters are on the show route only: the index OMITS both
	// keys rather than sending empty arrays.
	Members   []MongodbMember             `json:"members"`
	Reporters []MongodbDeploymentReporter `json:"reporters"`
	CreatedAt *string                     `json:"created_at"`
	UpdatedAt *string                     `json:"updated_at"`
}

// MongodbMember is one member of a replica set as the authoritative view last
// read it. A DOWN member keeps its row (Health 0) while it is in the config.
type MongodbMember struct {
	Name            string   `json:"name"`
	StateStr        *string  `json:"state_str"`
	Health          *int64   `json:"health"`
	LagS            *int64   `json:"lag_s"`
	LagMS           *int64   `json:"lag_ms"`
	EffectiveLagS   *int64   `json:"effective_lag_s"`
	EffectiveLagMS  *int64   `json:"effective_lag_ms"`
	PingMS          *int64   `json:"ping_ms"`
	UptimeS         *int64   `json:"uptime_s"`
	Priority        *float64 `json:"priority"`
	Votes           *int64   `json:"votes"`
	Hidden          *bool    `json:"hidden"`
	ArbiterOnly     *bool    `json:"arbiter_only"`
	SecondaryDelayS *int64   `json:"secondary_delay_s"`
	// HostID is null both when no agent runs on the member and when that host
	// is outside the token's reach.
	HostID       *string `json:"host_id"`
	LastSyncedAt *string `json:"last_synced_at"`
}

// MongodbDeploymentReporter is one instance's view of one deployment.
//
// THIS IS PROVENANCE, NOT A SECOND VERDICT: PrimarySeen and MembersDownSeen are
// what that instance's agent read. HostID, HostName and LastError are null for
// a host outside the token's reach, so HostID is not a key of the list.
type MongodbDeploymentReporter struct {
	HostID               *string  `json:"host_id"`
	HostName             *string  `json:"host_name"`
	Fresh                bool     `json:"fresh"`
	Authoritative        bool     `json:"authoritative"`
	Reachable            bool     `json:"reachable"`
	ServerStatusOK       bool     `json:"server_status_ok"`
	ReplStatusOK         bool     `json:"repl_status_ok"`
	ReplConfigOK         bool     `json:"repl_config_ok"`
	OplogOK              bool     `json:"oplog_ok"`
	InMajority           bool     `json:"in_majority"`
	SeesPrimary          bool     `json:"sees_primary"`
	CompletenessScore    int64    `json:"completeness_score"`
	MaxCompletenessScore int64    `json:"max_completeness_score"`
	MemberName           *string  `json:"member_name"`
	MyStateStr           *string  `json:"my_state_str"`
	PrimarySeen          *string  `json:"primary_seen"`
	TermSeen             *int64   `json:"term_seen"`
	MembersTotalSeen     *int64   `json:"members_total_seen"`
	MembersHealthySeen   *int64   `json:"members_healthy_seen"`
	MembersDownSeen      []string `json:"members_down_seen"`
	LastError            *string  `json:"last_error"`
	LastSyncedAt         *string  `json:"last_synced_at"`
	ReceivedAt           *string  `json:"received_at"`
}

// MongodbDeploymentListOptions narrows GET /api/v1/mongodb_deployments.
//
// There is no status filter, for the reason the cluster lists have none: the
// verdict is a fold over the reporter set, and a second implementation in SQL
// is how a filter starts disagreeing with the field.
type MongodbDeploymentListOptions struct {
	Query        string
	UpdatedSince string
	Kind         string
	Stale        *bool
	Order        string
	Direction    string
}

func (o MongodbDeploymentListOptions) query() url.Values {
	q := url.Values{}
	for key, value := range map[string]string{
		"q":             o.Query,
		"updated_since": o.UpdatedSince,
		"kind":          o.Kind,
		"order":         o.Order,
		"direction":     o.Direction,
	} {
		if value != "" {
			q.Set(key, value)
		}
	}
	if o.Stale != nil {
		q.Set("stale", strconv.FormatBool(*o.Stale))
	}
	return q
}

// ListMongodbDeployments returns the organization's MongoDB deployments with
// their derived status and provenance. Members and reporters are on
// GetMongodbDeployment only.
func (c *Client) ListMongodbDeployments(ctx context.Context, opts MongodbDeploymentListOptions) ([]MongodbDeployment, error) {
	return listAllPages[MongodbDeployment](ctx, c, "/api/v1/mongodb_deployments", "mongodb_deployments", opts.query(), clusterPerPage, 0)
}

// GetMongodbDeployment returns one deployment plus the members and reporters
// the index omits.
//
// No ETag is read, for the reason GetCephCluster gives: the derived fields move
// without touching this row's updated_at.
func (c *Client) GetMongodbDeployment(ctx context.Context, id string) (*MongodbDeployment, error) {
	var result struct {
		MongodbDeployment MongodbDeployment `json:"mongodb_deployment"`
	}
	if err := c.getJSON(ctx, "/api/v1/mongodb_deployments/"+url.PathEscape(id), &result); err != nil {
		return nil, err
	}
	return &result.MongodbDeployment, nil
}

// rowID implements rowIdentifier: the uuid is this endpoint's row identity.
func (d MongodbDeployment) rowID() string { return d.ID }
