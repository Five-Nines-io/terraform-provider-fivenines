package client

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestClient_ListAgentReleases_DecodesListAndMeta(t *testing.T) {
	var gotQuery string
	_, c := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/agent_releases" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		gotQuery = r.URL.RawQuery
		w.Write([]byte(`{
			"agent_releases": [
				{"version": "1.18.0", "tag": "v1.18.0", "published_at": "2026-09-13T10:13:05Z",
				 "url": "https://github.com/Five-Nines-io/fivenines_agent/releases/tag/v1.18.0",
				 "notes": "* feat: OpenVPN collector"},
				{"version": "1.17.2", "tag": "v1.17.2", "published_at": null,
				 "url": "https://github.com/Five-Nines-io/fivenines_agent/releases/tag/v1.17.2",
				 "notes": null}
			],
			"meta": {"returned_count": 2, "matching_count": 41, "fetched_at": "2026-09-14T09:00:00Z", "stale": true}
		}`))
	})

	list, err := c.ListAgentReleases(context.Background(), AgentReleaseListOptions{Since: "v1.16.0", Limit: 2})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotQuery != "limit=2&since=v1.16.0" {
		t.Errorf("expected since and limit in the query, got %q", gotQuery)
	}
	if len(list.Releases) != 2 {
		t.Fatalf("expected 2 releases, got %d", len(list.Releases))
	}
	first, second := list.Releases[0], list.Releases[1]
	if first.Version != "1.18.0" || first.Tag != "v1.18.0" || first.Notes == nil || *first.Notes != "* feat: OpenVPN collector" {
		t.Errorf("first release decoded wrong: %+v", first)
	}
	if second.Notes != nil || second.PublishedAt != nil {
		t.Errorf("a null notes / published_at must stay nil, got %+v", second)
	}
	m := list.Meta
	if m == nil || m.ReturnedCount != 2 || m.MatchingCount != 41 || !m.Stale || m.FetchedAt == nil {
		t.Errorf("meta decoded wrong: %+v", m)
	}
}

// The endpoint answers 400 to any parameter it does not know, `page` and
// `per_page` included, so a read with nothing configured sends no query at all.
func TestClient_ListAgentReleases_SendsNoParameterItWasNotGiven(t *testing.T) {
	_, c := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			t.Errorf("expected no query string, got %q", r.URL.RawQuery)
		}
		w.Write([]byte(`{"agent_releases": [], "meta": {"returned_count": 0, "matching_count": 0, "fetched_at": null, "stale": false}}`))
	})

	list, err := c.ListAgentReleases(context.Background(), AgentReleaseListOptions{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if list.Releases == nil || len(list.Releases) != 0 {
		t.Errorf("expected an empty, non-nil list, got %#v", list.Releases)
	}
}

// A 502 is "the list could not be established", which an upgrade script must
// never read as "nothing newer than mine". It has to be an error.
func TestClient_ListAgentReleases_BadGatewayIsAnError(t *testing.T) {
	_, c := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusBadGateway)
		json.NewEncoder(w).Encode(map[string]string{"error": "The agent release list is temporarily unavailable"})
	})

	list, err := c.ListAgentReleases(context.Background(), AgentReleaseListOptions{})
	if err == nil {
		t.Fatalf("expected an error, got %+v", list)
	}
	if !strings.Contains(err.Error(), "temporarily unavailable") {
		t.Errorf("expected the server's message in the error, got %v", err)
	}
}

// A 200 that lost its list is a contract violation, not an all-clear.
func TestClient_ListAgentReleases_MissingListIsAnError(t *testing.T) {
	_, c := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"releases": []}`))
	})

	if _, err := c.ListAgentReleases(context.Background(), AgentReleaseListOptions{}); err == nil {
		t.Fatal("expected an error for a body without agent_releases")
	}
}
