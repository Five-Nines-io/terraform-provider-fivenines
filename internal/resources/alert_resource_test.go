package resources

import (
	"errors"
	"strings"
	"testing"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
)

// Value: protects=each line of a 422 is its own diagnostic, only "Not kept as sent" ones on alert_json; fails_when=lines are dropped, merged or all attributed to alert_json; why_new=plan tests send one Not-kept line only; seam=none; no_claim=the 412 wording
func TestAlertWriteDiagnostics(t *testing.T) {
	type want struct {
		summary  string
		detail   string
		onAlert  bool
		severity diag.Severity
	}
	cases := []struct {
		name string
		err  error
		want []want
		// requestID, when set, must be quoted by every diagnostic.
		requestID string
	}{
		{
			name: "a 422 with a Not kept line and another reason",
			err: &client.APIError{StatusCode: 422, RequestID: "req-1", Errors: []string{
				"Not kept as sent: levels[0].level. The alert reads that part back otherwise.",
				`Two steps share the id "a": each step needs its own.`,
			}},
			want: []want{
				{"Alert not kept as sent", "Not kept as sent: levels[0].level", true, diag.SeverityError},
				{"Alert refused", `Two steps share the id "a"`, false, diag.SeverityError},
			},
			requestID: "req-1",
		},
		{
			name: "a 422 with no errors lines",
			err:  &client.APIError{StatusCode: 422, Message: "alert is invalid"},
			want: []want{{"Error publishing alert", "alert is invalid", false, diag.SeverityError}},
		},
		{
			name: "a 412",
			err:  &client.APIError{StatusCode: 412, RequestID: "req-2"},
			want: []want{{"Alert published since the last refresh", "req-2", false, diag.SeverityError}},
		},
		{
			name: "not an API error",
			err:  errors.New("connection refused"),
			want: []want{{"Error publishing alert", "connection refused", false, diag.SeverityError}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := alertWriteDiagnostics(tc.err, 42)
			if len(got) != len(tc.want) {
				t.Fatalf("%d diagnostics, want %d: %v", len(got), len(tc.want), got)
			}
			for i, w := range tc.want {
				d := got[i]
				if d.Summary() != w.summary || !strings.Contains(d.Detail(), w.detail) || d.Severity() != w.severity {
					t.Errorf("diagnostic %d = %q / %q, want %q containing %q", i, d.Summary(), d.Detail(), w.summary, w.detail)
				}
				withPath, ok := d.(diag.DiagnosticWithPath)
				onAlert := ok && withPath.Path().Equal(path.Root("alert_json"))
				if onAlert != w.onAlert {
					t.Errorf("diagnostic %d on alert_json = %v, want %v", i, onAlert, w.onAlert)
				}
			}
			if tc.requestID != "" {
				for _, d := range got {
					if !strings.Contains(d.Detail(), "(request_id: "+tc.requestID+")") {
						t.Errorf("%q does not quote the request id", d.Detail())
					}
				}
			}
		})
	}
}
