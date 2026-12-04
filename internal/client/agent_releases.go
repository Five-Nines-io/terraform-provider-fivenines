package client

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
)

// AgentRelease is one published release of the monitoring agent. Not
// organization data: every caller gets the same list.
type AgentRelease struct {
	Version string `json:"version"`
	// Tag is the git tag the release was published under (`v1.18.0`). The API
	// accepts it back as `since`, leading `v` included.
	Tag         string  `json:"tag"`
	PublishedAt *string `json:"published_at"`
	URL         string  `json:"url"`
	// Notes is Markdown, null when the release was published without any:
	// none were written, which is not the same as nothing having changed.
	Notes *string `json:"notes"`
}

// AgentReleasesMeta says how much of the answer the list is. ReturnedCount
// below MatchingCount means `limit` capped it; Stale means the server served
// its last-good copy because the upstream read failed.
type AgentReleasesMeta struct {
	ReturnedCount int64   `json:"returned_count"`
	MatchingCount int64   `json:"matching_count"`
	FetchedAt     *string `json:"fetched_at"`
	Stale         bool    `json:"stale"`
}

// AgentReleaseList is one GET /api/v1/agent_releases answer.
type AgentReleaseList struct {
	Releases []AgentRelease
	// Meta is nil when the response carried no `meta` block, so a caller can
	// refuse to report counts the server never sent rather than publish zeros.
	Meta *AgentReleasesMeta
}

// AgentReleaseListOptions are the two parameters the endpoint accepts. Anything
// else, `page` and `per_page` included, is a 400: the list is a capped
// catalogue, not a paginated index.
type AgentReleaseListOptions struct {
	// Since is EXCLUSIVE: only releases strictly newer than this version.
	Since string
	// Limit caps the list; 0 leaves it to the server (25). The server clamps
	// anything above 200 down to 200.
	Limit int64
}

// ListAgentReleases reads GET /api/v1/agent_releases in one request. There is
// no second page to walk: the endpoint refuses `page`, and `limit` is how the
// answer is sized.
//
// A 502 is the server saying it could not establish the list upstream. It is
// returned as an error, never as an empty list, because an upgrade script reads
// "no releases newer than mine" as "the fleet is current".
func (c *Client) ListAgentReleases(ctx context.Context, opts AgentReleaseListOptions) (*AgentReleaseList, error) {
	query := url.Values{}
	if opts.Since != "" {
		query.Set("since", opts.Since)
	}
	if opts.Limit > 0 {
		query.Set("limit", strconv.FormatInt(opts.Limit, 10))
	}
	path := "/api/v1/agent_releases"
	if len(query) > 0 {
		path += "?" + query.Encode()
	}

	resp, err := c.doRequest(ctx, "GET", path, nil, nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, parseError(resp)
	}

	var body struct {
		AgentReleases []AgentRelease     `json:"agent_releases"`
		Meta          *AgentReleasesMeta `json:"meta"`
	}
	if err := decodeResponse(resp, &body); err != nil {
		return nil, fmt.Errorf("decoding response: %w", err)
	}
	// An envelope without the key is not "no releases": the endpoint answers
	// 502 rather than 200 with an empty list when it cannot say, so a 200
	// missing its list is a contract violation to surface, not an all-clear.
	if body.AgentReleases == nil {
		return nil, fmt.Errorf("decoding response: no agent_releases list in the 200 body")
	}
	return &AgentReleaseList{Releases: body.AgentReleases, Meta: body.Meta}, nil
}
