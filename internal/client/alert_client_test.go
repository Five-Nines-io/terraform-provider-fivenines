package client

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// The alert travels as the configuration wrote it: re-encoding it through Go
// would turn 900.0 into 900, and the server compares each value sent with its
// read back.
func TestClient_WriteWorkflowAlert_SendsTheAlertAsWritten(t *testing.T) {
	var gotMethod, gotPath, gotIfMatch, gotBody string
	_, c := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath, gotIfMatch = r.Method, r.URL.Path, r.Header.Get("If-Match")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("ETag", `"w2.s1-gzip"`)
		_, _ = io.WriteString(w, `{"workflow":{"id":42,"name":"n","status":"active","published_version_id":11,
			"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"},
			"version":{"id":11,"version_number":2,"alert":{"kind":"incident","confirm":{"delay":{"data":{"duration_seconds":900.0}}}},"alert_refusal":null}}`)
	})

	interval := int64(120)
	wf, version, etag, err := c.WriteWorkflowAlert(context.Background(), 42, `"w1.s1"`, WriteAlertInput{
		Alert:           json.RawMessage(`{"kind":"incident","confirm":{"delay":{"data":{"duration_seconds":900.0}}}}`),
		IntervalSeconds: &interval,
		ManagedBy:       TerraformManaged(),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotMethod != "PUT" || gotPath != "/api/v1/workflows/42/alert" {
		t.Errorf("got %s %s", gotMethod, gotPath)
	}
	if gotIfMatch != `"w1.s1"` {
		t.Errorf("If-Match = %q", gotIfMatch)
	}
	want := `{"alert":{"kind":"incident","confirm":{"delay":{"data":{"duration_seconds":900.0}}}},"interval_seconds":120,"managed_by":"terraform"}`
	if gotBody != want {
		t.Errorf("body\n got %s\nwant %s", gotBody, want)
	}
	if etag != `"w2.s1"` {
		t.Errorf("etag = %q, want the -gzip suffix stripped", etag)
	}
	if wf.ID != 42 || version.ID != 11 || !version.HasAlert() {
		t.Errorf("workflow %d, version %d, has alert %v", wf.ID, version.ID, version.HasAlert())
	}
	if !strings.Contains(string(version.Alert), "900.0") {
		t.Errorf("the read back's numbers must stay as written: %s", version.Alert)
	}
}

func TestClient_WriteWorkflowAlert_OmitsWhatIsUnset(t *testing.T) {
	var gotIfMatch, gotBody string
	sawIfMatch := false
	_, c := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, sawIfMatch = r.Header["If-Match"]
		gotIfMatch = r.Header.Get("If-Match")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		_, _ = io.WriteString(w, `{"workflow":{"id":42},"version":{"id":1,"alert":{}}}`)
	})
	if _, _, _, err := c.WriteWorkflowAlert(context.Background(), 42, "", WriteAlertInput{Alert: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if sawIfMatch {
		t.Errorf("no ETag must send no If-Match, got %q", gotIfMatch)
	}
	if gotBody != `{"alert":{}}` {
		t.Errorf("body = %s", gotBody)
	}
}

func TestClient_WriteWorkflowAlert_Errors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		check  func(t *testing.T, err error)
	}{
		{"412", http.StatusPreconditionFailed, `{"error":"Precondition failed. The resource has been modified.","request_id":"req-1"}`,
			func(t *testing.T, err error) {
				if !IsPreconditionFailed(err) {
					t.Errorf("want a 412, got %v", err)
				}
			}},
		{"422", http.StatusUnprocessableEntity, `{"errors":["Not kept as sent: levels[0].level. The alert reads that part back otherwise.","Two steps share the id \"a\": each step needs its own."]}`,
			func(t *testing.T, err error) {
				apiErr := AsAPIError(err)
				if apiErr == nil || apiErr.StatusCode != 422 || len(apiErr.Errors) != 2 || !strings.HasPrefix(apiErr.Errors[0], "Not kept as sent: levels[0].level") {
					t.Errorf("want both errors lines, got %#v", apiErr)
				}
				if apiErr.RequestID != "req-h" {
					t.Errorf("request id from the header: %q", apiErr.RequestID)
				}
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, c := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Request-Id", "req-h")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			})
			_, _, _, err := c.WriteWorkflowAlert(context.Background(), 42, `"e"`, WriteAlertInput{Alert: json.RawMessage(`{}`)})
			if err == nil {
				t.Fatal("want an error")
			}
			tc.check(t, err)
		})
	}
}

func TestClient_GetWorkflowVersion_AlertRefusal(t *testing.T) {
	_, c := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"version":{"id":10,"alert":null,"alert_refusal":{"code":"several_scopes","message":"Two scopes.","node_id":"c2"}}}`)
	})
	v, err := c.GetWorkflowVersion(context.Background(), 42, 10)
	if err != nil {
		t.Fatal(err)
	}
	if v.HasAlert() {
		t.Error("alert: null must read as no alert")
	}
	if v.AlertRefusal == nil || v.AlertRefusal.Code != "several_scopes" || string(v.AlertRefusal.NodeID) != `"c2"` {
		t.Errorf("refusal = %#v", v.AlertRefusal)
	}
}

func TestClient_UpdateWorkflowIfMatch(t *testing.T) {
	var gotIfMatch, gotBody string
	_, c := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "PATCH" || r.URL.Path != "/api/v1/workflows/42" {
			t.Errorf("unexpected: %s %s", r.Method, r.URL.Path)
		}
		gotIfMatch = r.Header.Get("If-Match")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("ETag", `"w3"`)
		_, _ = io.WriteString(w, `{"workflow":{"id":42,"name":"Renamed","managed_by":"terraform"}}`)
	})
	name := "Renamed"
	wf, etag, err := c.UpdateWorkflowIfMatch(context.Background(), 42, `"w2"`, UpdateWorkflowInput{Name: &name, ManagedBy: TerraformManaged()})
	if err != nil {
		t.Fatal(err)
	}
	if gotIfMatch != `"w2"` || etag != `"w3"` || wf.Name != "Renamed" {
		t.Errorf("If-Match %q, etag %q, name %q", gotIfMatch, etag, wf.Name)
	}
	if gotBody != `{"workflow":{"name":"Renamed","managed_by":"terraform"}}` {
		t.Errorf("body = %s", gotBody)
	}
}
