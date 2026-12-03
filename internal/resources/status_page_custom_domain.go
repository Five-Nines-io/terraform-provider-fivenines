package resources

import (
	"context"
	"fmt"
	"strings"
	"unicode"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// --- custom_domain normalization ---

// normalizeCustomDomain is a port of the server's CustomDomainResolver.normalize,
// the one normalizer the status page model applies to custom_domain on save:
//
//	h = host.to_s.strip.downcase
//	h = h.sub(%r{\Ahttps?://}, "") # strip scheme if pasted
//	h = h.split("/").first.to_s    # strip path
//	h = h.split(":").first.to_s    # strip port
//	h = h.sub(/\.\z/, "")          # strip trailing dot
//	h.presence
//
// The model skips a blank value (Rails `blank?`) and stores it as sent, so
// callers check railsBlank first; "" here means the server would store null.
//
// Byte for byte for ASCII. For a non-ASCII capital Ruby's full case mapping and
// Go's simple one can differ in the result ("İ" lowers to "i̇" in Ruby, "i" in
// Go), but never in WHETHER the value changes, which is all the validator acts
// on; the result only feeds the suggestion in its message.
func normalizeCustomDomain(s string) string {
	h := strings.TrimFunc(s, isRubyStripSpace)
	h = strings.ToLower(h)
	if rest, ok := strings.CutPrefix(h, "http://"); ok {
		h = rest
	} else if rest, ok := strings.CutPrefix(h, "https://"); ok {
		h = rest
	}
	h, _, _ = strings.Cut(h, "/")
	h, _, _ = strings.Cut(h, ":")
	return strings.TrimSuffix(h, ".")
}

// isRubyStripSpace is the set Ruby's String#strip removes from both ends: NUL,
// tab, line feed, vertical tab, form feed, carriage return and space. ASCII
// only, unlike `blank?`: a no-break space survives a strip.
func isRubyStripSpace(r rune) bool {
	return r == 0 || r == ' ' || (r >= '\t' && r <= '\r')
}

// railsBlank is Rails' String#blank?: empty, or only Unicode whitespace.
func railsBlank(s string) bool {
	return strings.TrimFunc(s, unicode.IsSpace) == ""
}

// canonicalCustomDomainValidator rejects a custom_domain the server would store
// in another form. A value written "Status.Acme.com" or
// "https://status.acme.com/" is saved as "status.acme.com", so the apply fails
// with "Provider produced inconsistent result after apply" and every later plan
// shows a diff. A server that does not normalize yet stores it verbatim, and
// never serves it: browsers send the host lowercase and bare, and the lookup is
// an exact match.
type canonicalCustomDomainValidator struct{}

func (v canonicalCustomDomainValidator) Description(_ context.Context) string {
	return "must be a bare lowercase host name: no scheme, path, port or trailing dot"
}

func (v canonicalCustomDomainValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v canonicalCustomDomainValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	value := req.ConfigValue.ValueString()
	if railsBlank(value) {
		// The model leaves a blank value alone, so it round-trips as written.
		return
	}
	if normalizeCustomDomain(value) == value {
		return
	}
	// Suggest the fixed point, not one pass: "status.acme.com.." is saved as
	// "status.acme.com.", which the next save would rewrite again.
	// Every pass after the first only shortens the string, so this settles
	// quickly; the bound is belt and braces.
	normalized := value
	for range 16 {
		next := normalizeCustomDomain(normalized)
		if next == normalized {
			break
		}
		normalized = next
	}
	if railsBlank(normalized) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid Custom Domain",
			fmt.Sprintf("%q has no host name: the API would store it as null. Write a bare host name, "+
				"for example \"status.example.com\".", value))
		return
	}
	resp.Diagnostics.AddAttributeError(req.Path, "Non-canonical Custom Domain",
		fmt.Sprintf("The API stores a custom domain as a bare lowercase host name (no scheme, path, port "+
			"or trailing dot), so %q would be saved as %q and never match this configuration. Write %q.",
			value, normalized, normalized))
}

// CanonicalCustomDomain returns a validator requiring custom_domain to already
// be in the form the API stores.
func CanonicalCustomDomain() validator.String {
	return canonicalCustomDomainValidator{}
}

// --- custom_domain_enabled ---

// customDomainEnabledFor decides custom_domain_enabled for a configuration that
// does not set it. It never turns a toggle off that the server holds on, and on
// an update it only ever writes one of two transitions, both of which follow a
// change of custom_domain in the same configuration:
//
//   - a domain configured where the page has none (create, or a page without
//     one) turns the toggle on. Since fivenines_server#1251 a domain is served,
//     and verified, only while the toggle is on, so a domain with the toggle
//     off is a page nobody can reach.
//   - custom_domain = "" turns it off: the model refuses an enabled toggle
//     without a domain ("Custom domain can't be blank").
//
// Anything else keeps the stored toggle, which is what makes a page the
// server's deploy migration switched on plan no diff.
//
// domain is the configured custom_domain (plan time) or the planned one (apply
// time). stateExists is false on create. The second result reports whether a
// decision was made: it is false only while the domain is unknown, and the
// decision then waits for the apply.
func customDomainEnabledFor(domain types.String, stateExists bool, stateDomain types.String, stateEnabled types.Bool) (types.Bool, bool) {
	switch {
	case domain.IsUnknown():
		return types.BoolUnknown(), false
	case domain.IsNull():
		if !stateExists {
			// No domain is sent: plan the server's default, false, which Create
			// sends explicitly.
			return types.BoolValue(false), true
		}
		return stateEnabled, !stateEnabled.IsUnknown()
	case railsBlank(domain.ValueString()):
		return types.BoolValue(false), true
	case !stateExists || stateDomain.IsNull() || railsBlank(stateDomain.ValueString()):
		return types.BoolValue(true), true
	default:
		return stateEnabled, !stateEnabled.IsUnknown()
	}
}

// customDomainEnabledModifier plans custom_domain_enabled when the configuration
// leaves it out: see customDomainEnabledFor. It replaces the static `false`
// default the attribute used to carry, which planned `true -> false` on every
// page the server had switched on and turned the domain off on the next apply.
type customDomainEnabledModifier struct{}

func (m customDomainEnabledModifier) Description(_ context.Context) string {
	return "Keeps the stored toggle; turns it on when a domain is first configured, off when custom_domain is set to \"\"."
}

func (m customDomainEnabledModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m customDomainEnabledModifier) PlanModifyBool(ctx context.Context, req planmodifier.BoolRequest, resp *planmodifier.BoolResponse) {
	if !req.ConfigValue.IsNull() || req.Plan.Raw.IsNull() {
		// Configured, or the resource is being destroyed.
		return
	}

	var domain types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("custom_domain"), &domain)...)
	stateExists := !req.State.Raw.IsNull()
	stateDomain := types.StringNull()
	if stateExists {
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("custom_domain"), &stateDomain)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}

	planned, known := customDomainEnabledFor(domain, stateExists, stateDomain, req.StateValue)
	if !known {
		return
	}
	resp.PlanValue = planned

	// Under the DNS proof rule a page that kept a stored `false` beside its
	// domain is not served. The provider up to v0.27.0 created every page that
	// way, and the server's migration only turned on the pages it found at its
	// deploy, so say so instead of leaving custom_domain_status = "disabled" as
	// the only hint. Turning it on here would override a domain switched off on
	// purpose.
	//
	// Only under the rule: before it reaches the organization the server
	// serves the domain whatever the toggle says (custom_domain_claim_serves?),
	// while custom_domain_status still reads "disabled", and advising `false`
	// there would pin a toggle that stops serving the domain once the rule
	// arrives. custom_domain_verification is the API's only signal of the rule:
	// the serializer returns it only for an organization under it.
	if !stateExists || planned.ValueBool() {
		return
	}
	effective := domain
	if domain.IsNull() {
		effective = stateDomain
	}
	var status types.String
	var verification types.Object
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("custom_domain_status"), &status)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("custom_domain_verification"), &verification)...)
	if isKnown(effective) && !railsBlank(effective.ValueString()) && isKnown(status) && status.ValueString() == "disabled" &&
		isKnown(verification) {
		resp.Diagnostics.AddAttributeWarning(req.Path, "Custom Domain Not Served",
			fmt.Sprintf("custom_domain is %q but custom_domain_enabled is false on the server, so the page is not "+
				"served on it. Set custom_domain_enabled = true to serve it, or custom_domain_enabled = false to keep "+
				"it off and silence this warning.", effective.ValueString()))
	}
}

// CustomDomainEnabledFollowsDomain returns the custom_domain_enabled plan
// modifier.
func CustomDomainEnabledFollowsDomain() planmodifier.Bool {
	return customDomainEnabledModifier{}
}

// customDomainEnabledInput is the custom_domain_enabled value to send, or nil to
// leave the stored toggle alone.
//
// A configured toggle is always sent. An unconfigured one is sent only when the
// plan changes it, which customDomainEnabledFor allows for exactly the two
// transitions it documents. Omitting it otherwise is what keeps a stale state
// (`-refresh=false`, a saved plan from before the server's migration) from
// writing `false` over a toggle the server has since turned on.
//
// The one exception is a blank domain, which always sends `false`. It is the
// only value the model accepts beside a blank domain, so it can never overwrite
// a toggle worth keeping, and omitting it would leave a toggle the server turned
// on behind a stale state in place and fail the apply with "Custom domain can't
// be blank".
//
// The planned value normally arrives known: when custom_domain is unknown at
// plan time Terraform plans the resource again during the apply, with the
// domain resolved, and the modifier decides then
// (TestStatusPagePlan_DomainKnownOnlyAtApply). An unknown is handled anyway, by
// the same rule, so a framework that skipped that re-plan could not make the
// provider send a guess.
func customDomainEnabledInput(planned types.Bool, configured bool, planDomain types.String, stateExists bool, stateDomain types.String, stateEnabled types.Bool) *bool {
	if planned.IsUnknown() {
		resolved, known := customDomainEnabledFor(planDomain, stateExists, stateDomain, stateEnabled)
		if !known {
			return nil
		}
		planned = resolved
	}
	if planned.IsNull() {
		return nil
	}
	clearsDomain := isKnown(planDomain) && railsBlank(planDomain.ValueString()) && !planned.ValueBool()
	if configured || clearsDomain || !stateExists || !planned.Equal(stateEnabled) {
		return boolPtr(planned)
	}
	return nil
}

// --- read-only custom domain state ---

// customDomainStateModifier plans custom_domain_status and
// custom_domain_verification as their stored values while the configuration
// changes neither custom_domain nor custom_domain_enabled.
//
// Left to the framework, every in-place update (a rename) plans both as
// "known after apply". The records in custom_domain_verification are meant to
// be fed to a DNS provider's resources, so that would plan a DNS change, or a
// record replacement where the provider forces one on a new name, for every
// unrelated edit of the page. A save that keeps the host keeps its TXT token
// and its CNAME target, so the stored records are still the right ones.
//
// The hourly verification job can still move verified_at, last_checked_at or
// the status between the plan and the apply. mapStatusPageToPlan keeps the
// planned values when that happens, and the next refresh reports the server's.
type customDomainStateModifier struct{}

func (m customDomainStateModifier) Description(_ context.Context) string {
	return "Keeps the stored value while custom_domain and custom_domain_enabled are unchanged."
}

func (m customDomainStateModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m customDomainStateModifier) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if m.keep(ctx, req.Config, req.State, &resp.Diagnostics) {
		resp.PlanValue = req.StateValue
	}
}

func (m customDomainStateModifier) PlanModifyObject(ctx context.Context, req planmodifier.ObjectRequest, resp *planmodifier.ObjectResponse) {
	if m.keep(ctx, req.Config, req.State, &resp.Diagnostics) {
		resp.PlanValue = req.StateValue
	}
}

// keep reports whether this plan leaves the page's custom domain as it is: an
// update whose configuration either omits custom_domain and
// custom_domain_enabled (neither is then sent) or repeats the stored values.
// It reads the configuration rather than the plan because the toggle's own
// modifier may not have run yet.
func (m customDomainStateModifier) keep(ctx context.Context, config tfsdk.Config, state tfsdk.State, diags *diag.Diagnostics) bool {
	if state.Raw.IsNull() {
		return false
	}
	var configDomain, stateDomain types.String
	var configEnabled, stateEnabled types.Bool
	diags.Append(config.GetAttribute(ctx, path.Root("custom_domain"), &configDomain)...)
	diags.Append(config.GetAttribute(ctx, path.Root("custom_domain_enabled"), &configEnabled)...)
	diags.Append(state.GetAttribute(ctx, path.Root("custom_domain"), &stateDomain)...)
	diags.Append(state.GetAttribute(ctx, path.Root("custom_domain_enabled"), &stateEnabled)...)
	if diags.HasError() {
		return false
	}
	domainKept := configDomain.IsNull() || (!configDomain.IsUnknown() && configDomain.Equal(stateDomain))
	enabledKept := configEnabled.IsNull() || (!configEnabled.IsUnknown() && configEnabled.Equal(stateEnabled))
	return domainKept && enabledKept
}

// CustomDomainStateFollowsDomain returns the plan modifier for the read-only
// custom domain attributes.
func CustomDomainStateFollowsDomain() interface {
	planmodifier.String
	planmodifier.Object
} {
	return customDomainStateModifier{}
}

// customDomainOrKeptBlank maps the response's custom_domain, keeping a blank
// value the plan or state holds where the server answers null. An organization
// without white-label has its domain dropped to null on every save
// (StatusPage#sanitize_white_label_features), so `custom_domain = ""`, the way
// to clear a domain, would otherwise fail the apply with "Provider produced
// inconsistent result" and then plan `null -> ""` on every run. Both mean "no
// domain" to the server.
func customDomainOrKeptBlank(p *string, current types.String) types.String {
	if p == nil && isKnown(current) && railsBlank(current.ValueString()) {
		return current
	}
	return optionalString(p)
}

// customDomainDroppedError reports a non-blank custom_domain the save came back
// without. An organization without white-label has its domain dropped to null
// on every save (StatusPage#sanitize_white_label_features); the controller
// refuses only a request turning the toggle on, so a save that sends the
// domain with the toggle off or omitted succeeds without it. The state takes
// the server's null, which an error lets Terraform accept, instead of failing
// with "Provider produced inconsistent result" and no reason.
func customDomainDroppedError(p *client.StatusPage, plan statusPageModel, diags *diag.Diagnostics) {
	if p.CustomDomain != nil || !isKnown(plan.CustomDomain) || railsBlank(plan.CustomDomain.ValueString()) {
		return
	}
	diags.AddAttributeError(path.Root("custom_domain"), "Custom Domain Dropped By The Server",
		fmt.Sprintf("The page was saved without its custom domain %q. Custom domains need a white-label plan, "+
			"and the server drops the domain on every save of a page whose organization does not have one. "+
			"Remove custom_domain from the configuration, or set it to \"\".", plan.CustomDomain.ValueString()))
}

// keptValuesTheServerMoved names the custom domain attributes whose planned
// value mapStatusPageToPlan kept although the save's response disagrees with
// it: the server can change them on a save that did not ask it to (dropping a
// domain the plan lost white-label for, normalizing a legacy row, the hourly
// check, a stale plan). Terraform requires the planned values in state, so the
// apply reports the difference instead of hiding it until the next refresh.
func keptValuesTheServerMoved(p *client.StatusPage, plan statusPageModel) []string {
	var moved []string
	if isKnown(plan.CustomDomainEnabled) && plan.CustomDomainEnabled.ValueBool() != p.CustomDomainEnabled {
		moved = append(moved, "custom_domain_enabled")
	}
	if isKnown(plan.CustomDomainStatus) && !plan.CustomDomainStatus.Equal(optionalString(p.CustomDomainStatus)) {
		moved = append(moved, "custom_domain_status")
	}
	if isKnown(plan.CustomDomainVerification) && !plan.CustomDomainVerification.Equal(customDomainVerificationObject(p.CustomDomainVerification)) {
		moved = append(moved, "custom_domain_verification")
	}
	return moved
}

// warnKeptValuesTheServerMoved adds the warning for keptValuesTheServerMoved.
func warnKeptValuesTheServerMoved(p *client.StatusPage, plan statusPageModel, diags *diag.Diagnostics) {
	moved := keptValuesTheServerMoved(p, plan)
	if len(moved) == 0 {
		return
	}
	diags.AddWarning("Status Page Changed By The Server",
		fmt.Sprintf("The server's response to this save disagrees with the plan for %s. Terraform keeps the planned "+
			"values in state for this apply; the next plan or `terraform apply -refresh-only` reads the server's.",
			strings.Join(moved, ", ")))
}

// --- read-only verification block ---

var statusPageDNSRecordAttrTypes = map[string]attr.Type{
	"name":  types.StringType,
	"value": types.StringType,
}

var statusPageCustomDomainVerificationAttrTypes = map[string]attr.Type{
	"cname_record":    types.ObjectType{AttrTypes: statusPageDNSRecordAttrTypes},
	"txt_record":      types.ObjectType{AttrTypes: statusPageDNSRecordAttrTypes},
	"verified_at":     types.StringType,
	"grace_until":     types.StringType,
	"last_checked_at": types.StringType,
	"last_error":      types.StringType,
}

func statusPageDNSRecordObject(r *client.StatusPageDNSRecord) types.Object {
	if r == nil {
		return types.ObjectNull(statusPageDNSRecordAttrTypes)
	}
	return types.ObjectValueMust(statusPageDNSRecordAttrTypes, map[string]attr.Value{
		"name":  types.StringValue(r.Name),
		"value": types.StringValue(r.Value),
	})
}

// customDomainVerificationObject maps the API's verification block, null when
// the API reports none.
func customDomainVerificationObject(v *client.StatusPageCustomDomainVerification) types.Object {
	if v == nil {
		return types.ObjectNull(statusPageCustomDomainVerificationAttrTypes)
	}
	return types.ObjectValueMust(statusPageCustomDomainVerificationAttrTypes, map[string]attr.Value{
		"cname_record":    statusPageDNSRecordObject(v.CNAMERecord),
		"txt_record":      statusPageDNSRecordObject(v.TXTRecord),
		"verified_at":     optionalString(v.VerifiedAt),
		"grace_until":     optionalString(v.GraceUntil),
		"last_checked_at": optionalString(v.LastCheckedAt),
		"last_error":      optionalString(v.LastError),
	})
}

func statusPageDNSRecordSchema() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"name": schema.StringAttribute{
			Description: "Record name.",
			Computed:    true,
		},
		"value": schema.StringAttribute{
			Description: "Record value.",
			Computed:    true,
		},
	}
}
