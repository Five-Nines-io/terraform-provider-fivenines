package resources

import (
	"context"
	"strings"
	"testing"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// The expectations are the server's own output: each pair was produced by
// running CustomDomainResolver.normalize (fivenines_server, under Ruby 3.4.7,
// the server's version) on the input. "" stands for its nil, which the model
// stores as null. Blank inputs are absent on purpose: the model never
// normalizes those (see TestRailsBlank).
func TestNormalizeCustomDomain_MatchesTheServer(t *testing.T) {
	cases := []struct{ in, want string }{
		{"status.acme.com", "status.acme.com"},
		{"Status.Acme.com", "status.acme.com"},
		{"https://status.acme.com", "status.acme.com"},
		{"http://status.acme.com/", "status.acme.com"},
		{"HTTPS://Status.Acme.com:8443/path?q=1", "status.acme.com"},
		{"status.acme.com.", "status.acme.com"},
		{"status.acme.com..", "status.acme.com."}, // one dot per save
		{" status.acme.com\n", "status.acme.com"},
		{"\tstatus.acme.com\x00", "status.acme.com"},
		{"status.acme.com\v", "status.acme.com"},
		{"status.acme.com:443", "status.acme.com"},
		{"status.acme.com/", "status.acme.com"},
		{"/status", ""},
		{"https://", ""},
		{"http:///x", ""},
		{".", ""},
		{"ftp://status.acme.com", "ftp"}, // only http(s) is a scheme to it
		{"a/b:c", "a"},
		{"a:b/c", "a"},
		{"https://https://x.io", "https"},
		{" status.acme.com", " status.acme.com"}, // strip is ASCII-only
		{"xn--bcher-kva.example", "xn--bcher-kva.example"},
	}
	for _, tc := range cases {
		if got := normalizeCustomDomain(tc.in); got != tc.want {
			t.Errorf("normalizeCustomDomain(%q) = %q, the server says %q", tc.in, got, tc.want)
		}
	}
}

func TestRailsBlank(t *testing.T) {
	for _, s := range []string{"", "   ", " ", "\t\n", " "} {
		if !railsBlank(s) {
			t.Errorf("expected %q to be blank", s)
		}
	}
	for _, s := range []string{"a", " a ", "\x00"} {
		if railsBlank(s) {
			t.Errorf("expected %q not to be blank", s)
		}
	}
}

func validateCustomDomain(t *testing.T, value types.String) []string {
	t.Helper()
	resp := &validator.StringResponse{}
	CanonicalCustomDomain().ValidateString(context.Background(), validator.StringRequest{
		Path:        path.Root("custom_domain"),
		ConfigValue: value,
	}, resp)
	var details []string
	for _, d := range resp.Diagnostics.Errors() {
		details = append(details, d.Summary()+": "+d.Detail())
	}
	return details
}

func TestCanonicalCustomDomain_AcceptsWhatTheServerStoresUnchanged(t *testing.T) {
	for _, v := range []types.String{
		types.StringValue("status.acme.com"),
		types.StringValue("xn--bcher-kva.example"),
		types.StringValue(""),    // stored as sent
		types.StringValue("   "), // blank: the model skips normalization
		types.StringNull(),
		types.StringUnknown(),
	} {
		if errs := validateCustomDomain(t, v); len(errs) > 0 {
			t.Errorf("%s: unexpected errors %v", v, errs)
		}
	}
}

func TestCanonicalCustomDomain_RejectsWhatTheServerRewrites(t *testing.T) {
	cases := []struct{ in, suggestion string }{
		{"Status.Acme.com", `Write "status.acme.com"`},
		{"https://status.acme.com/", `Write "status.acme.com"`},
		{"status.acme.com:8443", `Write "status.acme.com"`},
		{"status.acme.com.", `Write "status.acme.com"`},
		{" status.acme.com", `Write "status.acme.com"`},
		// Two saves to settle: the suggestion has to be where it ends up, not
		// a value that fails this same check again.
		{"status.acme.com..", `Write "status.acme.com"`},
		{"https://", "has no host name"},
		{"/status", "has no host name"},
	}
	for _, tc := range cases {
		errs := validateCustomDomain(t, types.StringValue(tc.in))
		if len(errs) != 1 {
			t.Errorf("%q: expected one error, got %v", tc.in, errs)
			continue
		}
		if !strings.Contains(errs[0], tc.suggestion) {
			t.Errorf("%q: expected %q in %q", tc.in, tc.suggestion, errs[0])
		}
	}
}

func TestCustomDomainEnabledFor(t *testing.T) {
	domain := types.StringValue("status.acme.com")
	other := types.StringValue("status.other.com")
	null := types.StringNull()
	on, off := types.BoolValue(true), types.BoolValue(false)

	cases := []struct {
		name         string
		domain       types.String
		stateExists  bool
		stateDomain  types.String
		stateEnabled types.Bool
		want         types.Bool
		known        bool
	}{
		{"create with a domain turns it on", domain, false, null, types.BoolNull(), on, true},
		{"create without a domain keeps the server default", null, false, null, types.BoolNull(), off, true},
		{"create with an empty domain is off", types.StringValue(""), false, null, types.BoolNull(), off, true},
		{"create with an unknown domain waits for the apply", types.StringUnknown(), false, null, types.BoolNull(), types.BoolUnknown(), false},

		// Case (b) of #56: the server's migration turned the toggle on.
		{"stored on stays on", domain, true, domain, on, on, true},
		{"stored off stays off", domain, true, domain, off, off, true},
		{"unmanaged domain keeps the stored toggle", null, true, domain, on, on, true},
		{"changing the domain keeps the stored toggle", other, true, domain, off, off, true},
		{"a domain added to a page without one turns it on", domain, true, null, off, on, true},
		{"a domain added over an empty one turns it on", domain, true, types.StringValue(""), off, on, true},
		{"clearing the domain turns it off", types.StringValue(""), true, domain, on, off, true},
		{"an unknown domain on update waits for the apply", types.StringUnknown(), true, domain, on, types.BoolUnknown(), false},
	}
	for _, tc := range cases {
		got, known := customDomainEnabledFor(tc.domain, tc.stateExists, tc.stateDomain, tc.stateEnabled)
		if known != tc.known || !got.Equal(tc.want) {
			t.Errorf("%s: got %s (known=%v), want %s (known=%v)", tc.name, got, known, tc.want, tc.known)
		}
	}
}

func TestCustomDomainEnabledInput(t *testing.T) {
	domain := types.StringValue("status.acme.com")
	null := types.StringNull()
	on, off := types.BoolValue(true), types.BoolValue(false)

	cases := []struct {
		name         string
		planned      types.Bool
		configured   bool
		planDomain   types.String
		stateExists  bool
		stateDomain  types.String
		stateEnabled types.Bool
		want         *bool
	}{
		{"create sends the planned value", on, false, domain, false, null, types.BoolNull(), boolPtr(on)},
		{"create resolves an unknown from the domain", types.BoolUnknown(), false, domain, false, null, types.BoolNull(), boolPtr(on)},
		{"configured is always sent", off, true, domain, true, domain, off, boolPtr(off)},
		// The fix for case (b): a stale `false` in state must not be written
		// over a toggle the server has turned on since.
		{"unconfigured and unchanged is omitted", off, false, domain, true, domain, off, nil},
		{"unconfigured transition is sent", on, false, domain, true, null, off, boolPtr(on)},
		{"unknown resolving to the stored value is omitted", types.BoolUnknown(), false, domain, true, domain, on, nil},
		{"unknown resolving to a transition is sent", types.BoolUnknown(), false, types.StringValue(""), true, domain, on, boolPtr(off)},
		// A stale `false` beside a blank domain: omitting it would leave a
		// toggle the server turned on since, and the save would 422.
		{"a blank domain always sends false", off, false, types.StringValue(""), true, domain, off, boolPtr(off)},
		{"a blank domain kept blank still sends false", off, false, types.StringValue(""), true, types.StringValue(""), off, boolPtr(off)},
	}
	for _, tc := range cases {
		got := customDomainEnabledInput(tc.planned, tc.configured, tc.planDomain, tc.stateExists, tc.stateDomain, tc.stateEnabled)
		switch {
		case got == nil && tc.want == nil:
		case got == nil || tc.want == nil || *got != *tc.want:
			t.Errorf("%s: got %v, want %v", tc.name, fmtBoolPtr(got), fmtBoolPtr(tc.want))
		}
	}
}

func fmtBoolPtr(b *bool) string {
	if b == nil {
		return "omitted"
	}
	if *b {
		return "true"
	}
	return "false"
}

func TestStatusPageSchema_CustomDomainAttributes(t *testing.T) {
	attrs := statusPageSchema(t).Attributes

	enabled := attrs["custom_domain_enabled"].(schema.BoolAttribute)
	// The static `false` default is what planned `true -> false` on every
	// page the server had switched on (#56).
	if enabled.Default != nil {
		t.Error("custom_domain_enabled must not carry a static default")
	}
	if !enabled.Optional || !enabled.Computed {
		t.Error("custom_domain_enabled must be Optional+Computed")
	}

	for _, name := range []string{"custom_domain_status", "custom_domain_verification", "badge_visibility"} {
		a := attrs[name]
		if a == nil {
			t.Fatalf("missing attribute %s", name)
		}
		if !a.IsComputed() || a.IsOptional() || a.IsRequired() {
			t.Errorf("%s must be read-only (Computed only)", name)
		}
	}
}

func TestMapStatusPageToState_CustomDomainFields(t *testing.T) {
	status, badge := "pending", "token"
	verified, lastErr := "2026-10-01T00:00:00Z", "no matching TXT record"
	page := &client.StatusPage{
		ID: 1, Name: "Status",
		CustomDomainStatus: &status,
		BadgeVisibility:    &badge,
		CustomDomainVerification: &client.StatusPageCustomDomainVerification{
			CNAMERecord: &client.StatusPageDNSRecord{Name: "status.acme.com", Value: "status-pages.fivenines.io"},
			TXTRecord:   &client.StatusPageDNSRecord{Name: "_fivenines-challenge.status.acme.com", Value: "fivenines-verify=abc"},
			VerifiedAt:  &verified,
			LastError:   &lastErr,
		},
	}
	state := &statusPageModel{}
	mapStatusPageToState(page, state)

	if state.CustomDomainStatus.ValueString() != "pending" {
		t.Errorf("custom_domain_status: got %s", state.CustomDomainStatus)
	}
	if state.BadgeVisibility.ValueString() != "token" {
		t.Errorf("badge_visibility: got %s", state.BadgeVisibility)
	}
	v := state.CustomDomainVerification.Attributes()
	txt := v["txt_record"].(types.Object).Attributes()
	if txt["value"].(types.String).ValueString() != "fivenines-verify=abc" {
		t.Errorf("txt_record.value: got %s", txt["value"])
	}
	if v["verified_at"].(types.String).ValueString() != verified {
		t.Errorf("verified_at: got %s", v["verified_at"])
	}
	if !v["grace_until"].(types.String).IsNull() || !v["last_checked_at"].(types.String).IsNull() {
		t.Error("an absent timestamp must map to null")
	}
}

// A server that predates these fields omits them: they must read as null, not
// as "" or an empty object, or a page managed against it drifts.
func TestMapStatusPageToState_CustomDomainFieldsAbsent(t *testing.T) {
	state := &statusPageModel{}
	mapStatusPageToState(&client.StatusPage{ID: 1, Name: "Status"}, state)

	if !state.CustomDomainStatus.IsNull() || !state.BadgeVisibility.IsNull() || !state.CustomDomainVerification.IsNull() {
		t.Errorf("expected nulls, got status=%s badge=%s verification=%s",
			state.CustomDomainStatus, state.BadgeVisibility, state.CustomDomainVerification)
	}
}

// An unconfigured toggle the plan leaves unchanged is not sent, so the echo may
// disagree with it; the planned value wins, like items and sections.
func TestMapStatusPageToPlan_KeepsThePlannedToggle(t *testing.T) {
	plan := baseStatusPageModel()
	plan.CustomDomainEnabled = types.BoolValue(false)
	mapStatusPageToPlan(&client.StatusPage{ID: 1, Name: "Status", CustomDomainEnabled: true}, &plan)
	if plan.CustomDomainEnabled.ValueBool() {
		t.Error("expected the planned false to win over the echo")
	}

	plan = baseStatusPageModel()
	plan.CustomDomainEnabled = types.BoolUnknown()
	mapStatusPageToPlan(&client.StatusPage{ID: 1, Name: "Status", CustomDomainEnabled: true}, &plan)
	if !plan.CustomDomainEnabled.ValueBool() {
		t.Error("expected an unknown toggle to take the server's value")
	}
}

// An organization without white-label has its domain saved as null whatever
// the request said, so a planned or stored "" must survive a null answer.
func TestCustomDomainOrKeptBlank(t *testing.T) {
	domain := "status.acme.com"
	cases := []struct {
		name    string
		p       *string
		current types.String
		want    types.String
	}{
		{"null answer keeps a blank", nil, types.StringValue(""), types.StringValue("")},
		{"null answer keeps a whitespace blank", nil, types.StringValue(" "), types.StringValue(" ")},
		{"null answer over a domain is null", nil, types.StringValue(domain), types.StringNull()},
		{"null answer over null (import) is null", nil, types.StringNull(), types.StringNull()},
		{"null answer over unknown is null", nil, types.StringUnknown(), types.StringNull()},
		{"a domain answer wins over a blank", &domain, types.StringValue(""), types.StringValue(domain)},
	}
	for _, tc := range cases {
		if got := customDomainOrKeptBlank(tc.p, tc.current); !got.Equal(tc.want) {
			t.Errorf("%s: got %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestKeptValuesTheServerMoved(t *testing.T) {
	disabled, pending := "disabled", "pending"
	planned := baseStatusPageModel()
	planned.CustomDomainEnabled = types.BoolValue(true)
	planned.CustomDomainStatus = types.StringValue(pending)

	page := &client.StatusPage{CustomDomainEnabled: true, CustomDomainStatus: &pending}
	if got := keptValuesTheServerMoved(page, planned); len(got) != 0 {
		t.Errorf("agreeing response: got %v, want none", got)
	}

	// A lapsed white-label organization: the save dropped the domain.
	page = &client.StatusPage{CustomDomainEnabled: false, CustomDomainStatus: &disabled}
	got := keptValuesTheServerMoved(page, planned)
	if strings.Join(got, ",") != "custom_domain_enabled,custom_domain_status" {
		t.Errorf("lapsed organization: got %v", got)
	}

	// Unknown plan values take the server's answer, so they never warn.
	planned.CustomDomainEnabled = types.BoolUnknown()
	planned.CustomDomainStatus = types.StringUnknown()
	planned.CustomDomainVerification = types.ObjectUnknown(statusPageCustomDomainVerificationAttrTypes)
	if got := keptValuesTheServerMoved(page, planned); len(got) != 0 {
		t.Errorf("unknown plan: got %v, want none", got)
	}

	var diags diag.Diagnostics
	planned.CustomDomainEnabled = types.BoolValue(true)
	warnKeptValuesTheServerMoved(page, planned, &diags)
	if diags.WarningsCount() != 1 || diags.HasError() {
		t.Errorf("want one warning, got %v", diags)
	}
}

// A page with a domain and a stored false toggle is not served under the proof
// rule. The modifier keeps the toggle but says so, unless the configuration
// already decides it. Outside the rule (no custom_domain_verification) the
// server serves the domain whatever the toggle says, so it stays quiet.
func TestCustomDomainEnabledModifier_WarnsAboutAnUnservedDomain(t *testing.T) {
	ctx := context.Background()
	s := statusPageSchema(t)

	underTheRule := customDomainVerificationObject(&client.StatusPageCustomDomainVerification{
		CNAMERecord: &client.StatusPageDNSRecord{Name: "status.acme.com", Value: "status-pages.fivenines.io"},
		TXTRecord:   &client.StatusPageDNSRecord{Name: "_fivenines-challenge.status.acme.com", Value: "fivenines-verify=0123abcd"},
	})
	outsideTheRule := types.ObjectNull(statusPageCustomDomainVerificationAttrTypes)

	run := func(configToggle types.Bool, stateEnabled bool, status types.String, verification types.Object) planmodifier.BoolResponse {
		t.Helper()
		config := baseStatusPageModel()
		config.CustomDomainEnabled = configToggle
		state := baseStatusPageModel()
		state.CustomDomain = types.StringValue("status.acme.com")
		state.CustomDomainEnabled = types.BoolValue(stateEnabled)
		state.CustomDomainStatus = status
		state.CustomDomainVerification = verification
		req := planmodifier.BoolRequest{
			Path:        path.Root("custom_domain_enabled"),
			Config:      tfsdk.Config{Schema: s, Raw: statusPageRaw(t, s, config)},
			State:       tfsdk.State{Schema: s, Raw: statusPageRaw(t, s, state)},
			Plan:        tfsdk.Plan{Schema: s, Raw: statusPageRaw(t, s, state)},
			ConfigValue: configToggle,
			StateValue:  state.CustomDomainEnabled,
			PlanValue:   types.BoolUnknown(),
		}
		resp := planmodifier.BoolResponse{PlanValue: req.PlanValue}
		CustomDomainEnabledFollowsDomain().PlanModifyBool(ctx, req, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("modifier errored: %v", resp.Diagnostics)
		}
		return resp
	}

	resp := run(types.BoolNull(), false, types.StringValue("disabled"), underTheRule)
	if resp.Diagnostics.WarningsCount() != 1 || !resp.PlanValue.Equal(types.BoolValue(false)) {
		t.Errorf("stored false beside a domain: want the false kept with one warning, got %s and %v", resp.PlanValue, resp.Diagnostics)
	}
	for name, resp := range map[string]planmodifier.BoolResponse{
		"configured false":           run(types.BoolValue(false), false, types.StringValue("disabled"), underTheRule),
		"server on":                  run(types.BoolNull(), true, types.StringValue("pending"), underTheRule),
		"API without the proof rule": run(types.BoolNull(), false, types.StringNull(), outsideTheRule),
		// The served-whatever-the-toggle case: the API reports a status but
		// the organization is not under the rule yet.
		"organization outside the rule": run(types.BoolNull(), false, types.StringValue("disabled"), outsideTheRule),
	} {
		if resp.Diagnostics.WarningsCount() != 0 {
			t.Errorf("%s: want no warning, got %v", name, resp.Diagnostics)
		}
	}
}

func TestCustomDomainDroppedError(t *testing.T) {
	domain, blank := "status.acme.com", ""
	cases := []struct {
		name    string
		saved   *string
		planned types.String
		want    bool
	}{
		{"dropped by an organization without white-label", nil, types.StringValue(domain), true},
		{"saved", &domain, types.StringValue(domain), false},
		{"blank planned, null saved", nil, types.StringValue(blank), false},
		{"no domain planned", nil, types.StringNull(), false},
		{"domain unknown at plan", nil, types.StringUnknown(), false},
	}
	for _, tc := range cases {
		plan := baseStatusPageModel()
		plan.CustomDomain = tc.planned
		var diags diag.Diagnostics
		customDomainDroppedError(&client.StatusPage{CustomDomain: tc.saved}, plan, &diags)
		if diags.HasError() != tc.want {
			t.Errorf("%s: error = %v, want %v (%v)", tc.name, diags.HasError(), tc.want, diags)
		}
	}
}
