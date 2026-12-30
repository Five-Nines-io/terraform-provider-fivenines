package resources

import (
	"context"
	"fmt"
	"regexp"
	"slices"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/uptimeattr"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

var (
	_ resource.Resource                   = &uptimeMonitorResource{}
	_ resource.ResourceWithImportState    = &uptimeMonitorResource{}
	_ resource.ResourceWithValidateConfig = &uptimeMonitorResource{}
	_ resource.ResourceWithModifyPlan     = &uptimeMonitorResource{}
)

// protocolRequirements lists the attributes each protocol needs. It mirrors the
// server-side validation so a bad combination fails at plan time instead of
// costing a round trip, and it is enforced on update too now that the protocol
// itself can change in place.
var protocolRequirements = map[string][]string{
	"https": {"url"},
	"tcp":   {"hostname", "port"},
	"icmp":  {"hostname"},
	// dns needs the hostname as well as the record type: it is the name being
	// resolved, and the server validates its presence on every write
	// (`validates :hostname, presence: true, if: :dns?`), so omitting it here
	// only moved the failure from plan time to a 422 on apply.
	"dns": {"hostname", "dns_record_type"},
}

// protocolForbidden is the inverse: the protocol-scoped attributes each protocol
// does not use. Update sends these as explicit nulls to clear them, so leaving
// one in the configuration would plan a KNOWN value that the apply then nulls —
// "Provider produced inconsistent result after apply", with no in-band way for
// the user to see it coming. Catching it here turns that into a plan-time message
// that names the attribute to delete.
//
// The six attributes Update clears are listed, and dns_expected_records. url
// and hostname are Computed and are never cleared, so they cannot produce that
// error.
//
// How the clear reaches the API differs by type: the five SCALARS go as an
// explicit JSON null (NilClass is a Rails permitted scalar), while
// custom_headers goes as an empty map, because strong params silently drops a
// null sent to a collection key. See the UpdateUptimeMonitorInput comment.
//
// dns_expected_records is the exception: Optional+Computed since #108, it is
// sent only when configured and never cleared by its absence, so leaving it
// out of a non-dns monitor keeps the records written while it was a dns one (the
// server clears those a check filled in, #114). A list
// is refused because no other protocol reads it (dnsExpectedRecordsNotUsed);
// [] is accepted on any protocol, as the clear (forbiddenProtocolAttributes).
var protocolForbidden = map[string][]string{
	"https": {"port", "dns_record_type", "dns_expected_records"},
	"tcp":   {"keyword", "dns_record_type", "dns_expected_records", "custom_headers", "custom_body", "content_type"},
	"icmp":  {"port", "keyword", "dns_record_type", "dns_expected_records", "custom_headers", "custom_body", "content_type"},
	"dns":   {"port", "keyword", "custom_headers", "custom_body", "content_type"},
}

// headerNamePattern is the server's own header-NAME rule from
// custom_headers_format: an RFC-shaped token. The matching value rule lives in
// NoControlCharacters rather than in a pattern here, deliberately — a regex
// validator echoes the offending value into the diagnostic, and header values
// are where an Authorization header goes.
var headerNamePattern = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// lowercaseUUIDPattern is the API's UUID_FORMAT without its /i: the API
// accepts an uppercase host id but downcases it, so one written in uppercase
// would read back different from the plan and fail the apply as an
// inconsistent result. Refusing it at plan time names the fix instead.
var lowercaseUUIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// postOnly lists the attributes the API stores only for a POST request. Its
// `clear_body_unless_post` callback nils BOTH of them whenever http_method is
// anything else, so leaving either beside a GET or a HEAD plans a known value
// that the apply nulls out — the same "Provider produced inconsistent result
// after apply" protocolForbidden exists to prevent, and easier to hit: omitting
// http_method entirely means GET, because that is the schema default.
var postOnly = []string{"custom_body", "content_type"}

type uptimeMonitorResource struct {
	client *client.Client
}

type uptimeMonitorModel struct {
	ID                  types.String `tfsdk:"id"`
	Name                types.String `tfsdk:"name"`
	Protocol            types.String `tfsdk:"protocol"`
	Paused              types.Bool   `tfsdk:"paused"`
	URL                 types.String `tfsdk:"url"`
	Hostname            types.String `tfsdk:"hostname"`
	Port                types.Int64  `tfsdk:"port"`
	HTTPMethod          types.String `tfsdk:"http_method"`
	IPVersion           types.String `tfsdk:"ip_version"`
	IPFamilies          types.Set    `tfsdk:"ip_families"`
	Families            types.List   `tfsdk:"families"`
	IntervalSeconds     types.Int64  `tfsdk:"interval_seconds"`
	TimeoutSeconds      types.Int64  `tfsdk:"timeout_seconds"`
	ConfirmationCount   types.Int64  `tfsdk:"confirmation_count"`
	Keyword             types.String `tfsdk:"keyword"`
	KeywordAbsent       types.Bool   `tfsdk:"keyword_absent"`
	FollowRedirects     types.Bool   `tfsdk:"follow_redirects"`
	ExpectedStatusCodes types.List   `tfsdk:"expected_status_codes"`
	ProbeRegionIDs      types.List   `tfsdk:"probe_region_ids"`
	HostIDs             types.Set    `tfsdk:"host_ids"`
	Status              types.String `tfsdk:"status"`
	SSLExpiresAt        types.String `tfsdk:"ssl_expires_at"`
	SSLIssuedAt         types.String `tfsdk:"ssl_issued_at"`
	SSLCertificate      types.Object `tfsdk:"ssl_certificate"`
	LastError           types.String `tfsdk:"last_error"`
	NextCheckAt         types.String `tfsdk:"next_check_at"`
	LastCheckAt         types.String `tfsdk:"last_check_at"`
	// DNS fields
	DNSRecordType      types.String `tfsdk:"dns_record_type"`
	DNSExpectedRecords types.List   `tfsdk:"dns_expected_records"`
	// Custom HTTP fields
	CustomHeaders types.Map    `tfsdk:"custom_headers"`
	CustomBody    types.String `tfsdk:"custom_body"`
	ContentType   types.String `tfsdk:"content_type"`
	// Recovery
	RecoveryCount types.Int64  `tfsdk:"recovery_count"`
	CreatedAt     types.String `tfsdk:"created_at"`
	UpdatedAt     types.String `tfsdk:"updated_at"`
}

func NewUptimeMonitorResource() resource.Resource {
	return &uptimeMonitorResource{}
}

func (r *uptimeMonitorResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_uptime_monitor"
}

func (r *uptimeMonitorResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a FiveNines uptime monitor.\n\n" +
			"Running a check on demand is deliberately outside Terraform's scope: it is a one-off " +
			"action with no desired state to converge on. Use `POST /api/v1/uptime_monitors/{id}/check_now` " +
			"(the same endpoint as the dashboard's \"Check now\" button) for that. It returns 202, runs " +
			"asynchronously, and is rate limited to one call per monitor per 60 seconds and ten per " +
			"organization per minute.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "Unique identifier (UUID).",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Description: "Name of the uptime monitor.",
				Required:    true,
			},
			"protocol": schema.StringAttribute{
				Description: `Protocol: "https", "tcp", "icmp", or "dns". Can be changed in place; ` +
					`the attributes the new protocol requires must be set in the same plan. Switching ` +
					`clears the attributes the new protocol does not use (port, keyword, ` +
					`dns_record_type, custom_headers, custom_body, content_type), and the ` +
					`dns_expected_records that a check filled in. url and hostname are computed and are ` +
					`retained across the switch.`,
				Required: true,
				Validators: []validator.String{
					stringvalidator.OneOf("https", "tcp", "icmp", "dns"),
				},
			},
			"paused": schema.BoolAttribute{
				Description: "Whether the monitor is paused.",
				Optional:    true,
				Computed:    true,
			},
			"url": schema.StringAttribute{
				Description: "URL to monitor (required for https protocol).",
				Optional:    true,
				Computed:    true,
			},
			"hostname": schema.StringAttribute{
				Description: "Hostname to monitor (required for tcp, icmp and dns protocols).",
				Optional:    true,
				Computed:    true,
			},
			"port": schema.Int64Attribute{
				Description: "Port to monitor (required for tcp protocol). 1-65535.",
				Optional:    true,
				Validators: []validator.Int64{
					int64validator.Between(1, 65535),
				},
			},
			"http_method": schema.StringAttribute{
				Description: `HTTP method: "GET", "HEAD", or "POST". Defaults to "GET"; custom_body and ` +
					`content_type are stored only when this is "POST".`,
				Optional: true,
				Computed: true,
				Default:  stringdefault.StaticString("GET"),
				Validators: []validator.String{
					stringvalidator.OneOf("GET", "HEAD", "POST"),
				},
			},
			"ip_version": schema.StringAttribute{
				Description: `Deprecated alias of ip_families: "auto" (every version the monitor can check), ` +
					`"ipv4" or "ipv6" (that one alone). Sent only when the configuration changes it, never ` +
					`beside ip_families (the two conflict). Left out, the monitor keeps the server's value ` +
					`and this attribute reads it back: the API reads back the word last written while it ` +
					`still names the versions on, else a word derived from them. Set, it is also sent with a ` +
					`move into dns, whose monitor reads it from the stored setting rather than the dashboard's ` +
					`switches. A move out of dns can take two applies, as for ip_families (the plan warns). ` +
					`Configuration generated ` +
					`at import (terraform plan -generate-config-out) writes both attributes: delete ` +
					`ip_version from it.`,
				DeprecationMessage: "Use ip_families instead. ip_version is the API's deprecated alias of it, " +
					"and on a monitor that checks IPv4 and IPv6 separately \"auto\" does not turn back on a " +
					"version whose rollout trial failed. Remove ip_version from the configuration (the " +
					"monitor keeps its versions) and set ip_families only if you want to pin them.",
				Optional: true,
				Computed: true,
				PlanModifiers: []planmodifier.String{
					ipVersionsFollowState{},
				},
				Validators: []validator.String{
					stringvalidator.OneOf("auto", "ipv4", "ipv6"),
					stringvalidator.ConflictsWith(path.MatchRoot("ip_families")),
				},
			},
			"ip_families": schema.SetAttribute{
				Description: `The IP versions the monitor checks: "ipv4", "ipv6", or both. Left out, the ` +
					`provider sends nothing and the monitor keeps the versions it has (the server's choice, ` +
					`or what the dashboard switched), read back here without planning a change. Set, it is ` +
					`sent whenever it differs from the monitor's and with every change of protocol, url or ` +
					`hostname (so the API refuses a move the list does not allow, rather than turning a ` +
					`version off under it), and it is strict once the monitor checks ` +
					`each version separately (see families): ["ipv4", "ipv6"] turns back on a version whose ` +
					`rollout trial failed, and answers 422 at every apply on a host with no address of one ` +
					`version (no AAAA record, say). A version the target cannot use (an IP-literal url or ` +
					`hostname of the other version) is refused too. The API takes a move out of dns and the IP ` +
					`versions in two requests: leave ip_families out for the apply that changes the ` +
					`protocol from dns, then set it again (a plan that moves out of dns with it set warns; ` +
					`the API takes the two together on a monitor that never checked versions separately). ` +
					`Conflicts with ip_version.`,
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				PlanModifiers: []planmodifier.Set{
					ipVersionsFollowState{},
				},
				Validators: []validator.Set{
					setvalidator.SizeAtLeast(1),
					NoNullEntries(`"ipv4" or "ipv6"`),
					setvalidator.ValueStringsAre(stringvalidator.OneOf("ipv4", "ipv6")),
				},
			},
			"families": schema.ListNestedAttribute{
				Description: "One entry per IP version, IPv4 first, on a monitor that checks IPv4 and IPv6 " +
					"separately; empty on a monitor that runs a single check (every monitor before the " +
					"server moves it, and while its per-version checks are on hold), which is the test for " +
					"\"not checked separately yet\" rather than ip_families. Refreshed on every read " +
					"without planning a change.",
				Computed: true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: computedNestedAttributes(uptimeattr.FamilyFields),
				},
			},
			"interval_seconds": schema.Int64Attribute{
				Description: "Check interval in seconds. The organization's plan sets the floor, " +
					"which only the API knows, so a too-frequent interval is rejected at apply time.",
				Optional: true,
				Computed: true,
				Default:  int64default.StaticInt64(300),
				Validators: []validator.Int64{
					int64validator.AtLeast(1),
				},
			},
			"timeout_seconds": schema.Int64Attribute{
				Description: "Timeout in seconds. 1-15.",
				Optional:    true,
				Computed:    true,
				Default:     int64default.StaticInt64(15),
				Validators: []validator.Int64{
					int64validator.Between(1, 15),
				},
			},
			"confirmation_count": schema.Int64Attribute{
				Description: "Number of probe regions that must fail for the monitor to read down (quorum). " +
					"At least 1, and at most the number of probe regions the monitor checks from. Going " +
					"above that does NOT silently reduce: the API clamps on create, which fails the apply " +
					"with an inconsistent-result error, and rejects the same value with a 422 on every later " +
					"update. Keep it at or below `length(probe_region_ids)`: when both are known at plan time, " +
					"a larger value is refused there. Left out on create, the server " +
					"sets it to the number of regions the monitor checks from (every one must fail). Left " +
					"out later, the stored value is kept: it is not recomputed when probe_region_ids " +
					"changes, so a smaller region list can make it too large, which the plan refuses. A " +
					"region list known only at apply (another resource's output) is checked when Terraform " +
					"plans the monitor again during the apply: a refusal there stops an update or a create before " +
					"its request, and comes after the old monitor is deleted in a destroy-first replacement (an " +
					"omitted count there takes the server's default and is not refused). A plan that replaces " +
					"the monitor (-replace, replace_triggered_by) is checked against the stored value too, " +
					"before Terraform plans the replacement: set confirmation_count in such a plan if it also " +
					"narrows a region list known at plan time. Monitors created by " +
					"provider releases that defaulted it to 1 keep that 1 until you set another value.",
				Optional: true,
				Computed: true,
				PlanModifiers: []planmodifier.Int64{
					int64planmodifier.UseStateForUnknown(),
				},
				Validators: []validator.Int64{
					int64validator.AtLeast(1),
				},
			},
			"keyword": schema.StringAttribute{
				Description: "Keyword that must be present in the response body. https only: the other protocols reject it at plan time.",
				Optional:    true,
			},
			"keyword_absent": schema.BoolAttribute{
				Description: "If true, alert when the keyword IS found (absent check).",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
			},
			"follow_redirects": schema.BoolAttribute{
				Description: "Whether to follow HTTP redirects.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(true),
			},
			"expected_status_codes": schema.ListAttribute{
				Description: "Expected HTTP status codes. 1-50 codes, each between 100 and 599. " +
					"An empty list is rejected because it would match nothing. Defaults to [200] on " +
					"create; because the value is computed, removing it later keeps the last applied " +
					"codes rather than resetting to the default.",
				Optional:    true,
				Computed:    true,
				ElementType: types.Int64Type,
				Validators: []validator.List{
					listvalidator.SizeBetween(1, 50),
					NoNullEntries("an HTTP status code"),
					listvalidator.ValueInt64sAre(int64validator.Between(100, 599)),
				},
			},
			"probe_region_ids": schema.ListAttribute{
				Description: "Probe region IDs to check from, each at most once. Left out on create, the " +
					"monitor checks from every active region; because the value is computed, removing it " +
					"later keeps the current regions. An empty list is rejected: the API reads [] on create " +
					"as every active region, and on an update it would leave a monitor no region checks. " +
					"Any order: a list holding the same regions as the API's keeps the order it was written in.",
				Optional:    true,
				Computed:    true,
				ElementType: types.Int64Type,
				Validators: []validator.List{
					NotEmptyList(probeRegionIDsEmptyDetail),
					NoNullEntries("a probe region id, such as an id from the fivenines_probe_regions data source"),
					NoRepeatedIDs(),
				},
			},
			"host_ids": schema.SetAttribute{
				Description: "IDs of the instances (`fivenines_instance`) this monitor is linked to, for " +
					"context only: probes never read it. Up to 1000 lowercase UUIDs. Left out, the provider " +
					"sends nothing and links made in the dashboard are read back without planning a change; " +
					"because the value is computed, removing the attribute later keeps the current links. " +
					"Set it to [] to unlink every instance. A newly linked id must be an instance the API " +
					"token can read.",
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				PlanModifiers: []planmodifier.Set{
					setplanmodifier.UseStateForUnknown(),
				},
				Validators: []validator.Set{
					setvalidator.SizeAtMost(1000),
					NoNullEntries("an instance id, such as fivenines_instance.<name>.id"),
					setvalidator.ValueStringsAre(stringvalidator.RegexMatches(lowercaseUUIDPattern,
						"must be a lowercase UUID, such as fivenines_instance.<name>.id")),
				},
			},
			"dns_record_type": schema.StringAttribute{
				Description: `DNS record type to query (required for dns protocol): "A", "AAAA", "CNAME", "MX", "TXT", "NS".`,
				Optional:    true,
				Validators: []validator.String{
					stringvalidator.OneOf("A", "AAAA", "CNAME", "MX", "TXT", "NS"),
				},
			},
			"dns_expected_records": schema.ListAttribute{
				Description: "Expected DNS record values. Up to 50 records of at most 2048 characters each, " +
					"and at most 8192 characters in total once joined with CRLF line endings. A record may " +
					"not contain a NUL byte or a line break, and must not be blank or carry leading or " +
					"trailing whitespace: the API accepts those and then never matches them. " +
					"Left out, the provider sends nothing and reads back what the monitor holds, without " +
					"planning a change: on a new dns monitor that is the baseline the probe auto-seeds " +
					"from its first successful check, and removing the attribute later keeps the current " +
					"records. That baseline goes with the name it was read from: a change of hostname, " +
					"dns_record_type or protocol clears it, and the next successful dns check fills in the " +
					"new one. A list set here stays as written: set the new records in the same change. " +
					"Set it to [] to expect no record in particular: the records are cleared, and no check " +
					"fills them in. A monitor of another protocol may still hold records set while it was a dns " +
					"monitor (only dns checks read them): [] is accepted on any protocol and clears them, in " +
					"the protocol change or later. " +
					"Configuration generated at import (terraform plan -generate-config-out) for such a " +
					"monitor writes the records it holds, which the plan refuses on a protocol other than " +
					"dns: delete the generated line, or write [] to clear them.",
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				PlanModifiers: []planmodifier.List{
					dnsExpectedRecordsFollowState{},
				},
				Validators: []validator.List{
					listvalidator.SizeAtMost(50),
					NoNullEntries(`an expected record, such as "192.0.2.10"`),
					listvalidator.ValueStringsAre(
						// Characters, not bytes: the API caps `record.length`, a
						// Ruby String#length, so UTF8LengthAtMost is the match and
						// LengthAtMost would reject an accepted multi-byte record.
						stringvalidator.UTF8LengthAtMost(2048),
						NoControlCharacters(),
						// Not a server rule — the API accepts these and then never
						// matches them. See NoBlankOrPadded.
						NoBlankOrPadded(),
					),
					CRLFJoinedLengthAtMost(8192),
				},
			},
			"custom_headers": schema.MapAttribute{
				Description: "Custom HTTP headers as key-value pairs. Up to 20 headers; names may contain " +
					"only ASCII letters, digits, hyphens and underscores, and values may not contain " +
					"a NUL byte, carriage return or line feed, or exceed 4KB. https only: the other protocols " +
					"reject it at plan time. Marked sensitive: this is where an Authorization " +
					"header for the monitored endpoint goes.",
				Optional:    true,
				Sensitive:   true,
				ElementType: types.StringType,
				Validators: []validator.Map{
					mapvalidator.SizeAtMost(20),
					NoNullValues(),
					mapvalidator.KeysAre(stringvalidator.RegexMatches(headerNamePattern,
						"must contain only ASCII letters, digits, hyphens and underscores")),
					mapvalidator.ValueStringsAre(
						// NoControlCharacters, not stringvalidator.RegexMatches: the
						// library helper echoes the offending value into the
						// diagnostic, and Terraform does not redact a Sensitive
						// attribute there. A bearer token with a trailing newline
						// would print itself on every plan.
						NoControlCharacters(),
						stringvalidator.LengthAtMost(4096),
					),
				},
			},
			"custom_body": schema.StringAttribute{
				Description: `Request body for POST requests, up to 64KB. Stored only when http_method is ` +
					`"POST" — the API clears it otherwise, so setting it beside a GET or HEAD is rejected ` +
					`at plan time. https only: the other protocols reject it at plan time too.`,
				Optional:  true,
				Sensitive: true,
				Validators: []validator.String{
					// Bytes, like the API's `custom_body.bytesize`: LengthAtMost
					// measures single-byte character length, not runes.
					stringvalidator.LengthAtMost(65536),
					// The API has no NUL guard on this column, so a NUL gets past
					// its validations and dies in Postgres as a 500 rather than a
					// 422. Newlines stay legal — this is a request body.
					NoNulBytes(),
				},
			},
			"content_type": schema.StringAttribute{
				Description: `Content-Type header: "application/json", "application/x-www-form-urlencoded", or "text/plain". ` +
					`Stored only when http_method is "POST" — the API clears it otherwise, so setting it ` +
					`beside a GET or HEAD is rejected at plan time. https only: the other protocols ` +
					`reject it at plan time too.`,
				Optional: true,
				Validators: []validator.String{
					stringvalidator.OneOf("application/json", "application/x-www-form-urlencoded", "text/plain"),
				},
			},
			"recovery_count": schema.Int64Attribute{
				Description: "Number of consecutive passing check rounds before a down monitor reads up " +
					"again. 1-10. Left out on create, the server's default applies (3). Left out later, the " +
					"stored value is kept: monitors created by provider releases that defaulted it to 1 keep " +
					"that 1 until you set another value.",
				Optional: true,
				Computed: true,
				PlanModifiers: []planmodifier.Int64{
					int64planmodifier.UseStateForUnknown(),
				},
				Validators: []validator.Int64{
					int64validator.Between(1, 10),
				},
			},
			"status": schema.StringAttribute{
				Description: `Current status: "unknown", "up", "down", "paused", "recovering" or ` +
					`"degraded" (the monitor checks IPv4 and IPv6 separately and one of them fails while ` +
					`the other does not).`,
				Computed: true,
			},
			"ssl_expires_at": schema.StringAttribute{
				Description: "SSL certificate expiration date.",
				Computed:    true,
			},
			"ssl_issued_at": schema.StringAttribute{
				Description: "When the certificate whose expiry ssl_expires_at reports was issued (its " +
					"`notBefore`); null until a check has read it. Refreshed on every read without planning " +
					"a change, so a certificate rotation shows up here and not as a diff.",
				Computed: true,
			},
			"ssl_certificate": schema.SingleNestedAttribute{
				Description: "The details of the certificate whose expiry ssl_expires_at reports, as the " +
					"checks read it. Null for a monitor that has only ever run a single check (its " +
					"certificate's details are not kept), before a certificate is seen, and for a non-TLS " +
					"monitor. Refreshed on every read without planning a change.",
				Computed:   true,
				Attributes: computedNestedAttributes(uptimeattr.CertificateFields),
			},
			"last_error": schema.StringAttribute{
				Description: "Last error message.",
				Computed:    true,
			},
			"next_check_at": schema.StringAttribute{
				Description: "Next scheduled check time.",
				Computed:    true,
			},
			"last_check_at": schema.StringAttribute{
				Description: "Last check time.",
				Computed:    true,
			},
			"created_at": schema.StringAttribute{
				Description: "Creation timestamp.",
				Computed:    true,
			},
			"updated_at": schema.StringAttribute{
				Description: "Last update timestamp.",
				Computed:    true,
			},
		},
	}
}

// ValidateConfig enforces the three cross-field rule families this resource has:
// the protocol-scoped ones (protocolRequirements and its inverse
// protocolForbidden) and the http_method-scoped one (postOnly).
func (r *uptimeMonitorResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config uptimeMonitorModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The nine protocol-scoped attribute values, built once and shared by all
	// three rule functions below.
	values := protocolScopedValues(config)

	// Checked BEFORE the protocol guard, because this rule reads http_method and
	// nothing else. Gating it on a resolvable protocol would silently disable it
	// for `protocol = <unresolved reference>` — a config that still applies a
	// GET, and still has its body dropped.
	postOnlyNames := postOnlyAttributes(values, config.HTTPMethod)

	if config.Protocol.IsNull() || config.Protocol.IsUnknown() {
		r.addPostOnlyErrors(resp, postOnlyNames, nil, config.HTTPMethod)
		return
	}

	protocol := config.Protocol.ValueString()
	for _, name := range missingProtocolAttributes(values, config.Protocol) {
		resp.Diagnostics.AddAttributeError(
			path.Root(name),
			"Missing required attribute",
			fmt.Sprintf("%q monitors require %q to be set.", protocol, name),
		)
	}
	forbidden := forbiddenProtocolAttributes(values, config.Protocol)
	for _, name := range forbidden {
		detail := fmt.Sprintf("%q monitors do not use %q, and updating clears it server-side. "+
			"Remove it from the configuration.", protocol, name)
		if name == "dns_expected_records" {
			detail = fmt.Sprintf(dnsExpectedRecordsNotUsed, protocol)
		}
		resp.Diagnostics.AddAttributeError(path.Root(name), "Attribute not used by this protocol", detail)
	}

	r.addPostOnlyErrors(resp, postOnlyNames, forbidden, config.HTTPMethod)
}

// dnsExpectedRecordsNotUsed is the protocolForbidden detail for
// dns_expected_records, which, unlike the others, is not cleared when it is
// left out (#108).
const dnsExpectedRecordsNotUsed = "%q monitors do not use \"dns_expected_records\": only dns checks read it. " +
	"Remove it from the configuration, or set dns_expected_records = [] to clear any records the monitor " +
	"still holds from when it was a dns monitor."

// addPostOnlyErrors reports the post-only attributes that are not already
// covered by a protocol diagnostic. On a non-https protocol both of them are
// forbidden outright, and two diagnostics on one path would bury the actionable
// one.
func (r *uptimeMonitorResource) addPostOnlyErrors(resp *resource.ValidateConfigResponse, names, forbidden []string, httpMethod types.String) {
	if len(names) == 0 {
		return
	}
	method := effectiveHTTPMethod(httpMethod)
	for _, name := range names {
		if slices.Contains(forbidden, name) {
			continue
		}
		resp.Diagnostics.AddAttributeError(
			path.Root(name),
			"Attribute requires a POST request",
			fmt.Sprintf("The API stores %q only for POST requests and clears it for %s, so this "+
				"value would not survive the apply. Set http_method = \"POST\", or remove %q.",
				name, method, name),
		)
	}
}

// effectiveHTTPMethod names the method that will actually be applied, for the
// diagnostic. A config that omits http_method still gets one: the schema
// default. Correct standalone rather than relying on its caller having
// short-circuited the unknown case first.
func effectiveHTTPMethod(httpMethod types.String) string {
	switch {
	case httpMethod.IsUnknown():
		return "a method that is not known until apply"
	case httpMethod.IsNull():
		return `GET (the default, since http_method is unset)`
	default:
		return fmt.Sprintf("%q", httpMethod.ValueString())
	}
}

// postOnlyAttributes returns the attributes set in config that the API keeps
// only on a POST. See postOnly.
func postOnlyAttributes(values map[string]attr.Value, httpMethod types.String) []string {
	// An unresolved reference may still turn out to be POST, so only a config
	// that definitely is not one can forbid anything. A NULL method does count:
	// it takes the schema default, which is GET.
	if httpMethod.IsUnknown() || httpMethod.ValueString() == "POST" {
		return nil
	}
	return setAttributes(values, postOnly)
}

// protocolScopedValues is the name -> value table the three rule functions
// index into. Built once per ValidateConfig and passed down, so the tables and
// the model cannot drift apart in one place and not another.
func protocolScopedValues(config uptimeMonitorModel) map[string]attr.Value {
	return map[string]attr.Value{
		"url":                  config.URL,
		"hostname":             config.Hostname,
		"port":                 config.Port,
		"keyword":              config.Keyword,
		"dns_record_type":      config.DNSRecordType,
		"dns_expected_records": config.DNSExpectedRecords,
		"custom_headers":       config.CustomHeaders,
		"custom_body":          config.CustomBody,
		"content_type":         config.ContentType,
	}
}

// missingProtocolAttributes returns the attributes that the protocol requires but
// the config leaves unset, in schema order.
func missingProtocolAttributes(values map[string]attr.Value, protocol types.String) []string {
	var missing []string
	for _, name := range protocolRequirements[protocol.ValueString()] {
		// Comma-ok: protocolRequirements and values are two tables that have to
		// stay in step, and indexing a missing name would hand .IsNull() a nil
		// interface and panic the provider mid-plan. Report it as missing instead.
		v, ok := values[name]
		// An unknown value comes from a reference that has not been resolved yet
		// and may well turn out to be set, so only a null is a genuine omission.
		if !ok || v.IsNull() {
			missing = append(missing, name)
			continue
		}
		// A known empty string is not set either. These rules mirror Rails
		// `presence: true`, which rejects "" as well as nil, so treating `hostname
		// = var.name` with an unset variable as satisfied would put the failure
		// back on the apply as a 422 — the round trip the rule exists to remove.
		// IsUnknown guard: ValueString() is "" for an unknown too, and an
		// unresolved reference may still turn out to be set.
		if str, isString := v.(types.String); isString && !str.IsUnknown() && str.ValueString() == "" {
			missing = append(missing, name)
		}
	}
	return missing
}

// setAttributes returns the subset of names the config actually set, in the
// order given. Only a value the user wrote can be a known plan value, so
// unknowns and nulls are both skipped; the comma-ok keeps a name that is in a
// rule table but missing from values from handing .IsNull() a nil interface and
// panicking the provider mid-plan.
func setAttributes(values map[string]attr.Value, names []string) []string {
	var found []string
	for _, name := range names {
		if v, ok := values[name]; ok && !v.IsNull() && !v.IsUnknown() {
			found = append(found, name)
		}
	}
	return found
}

// forbiddenProtocolAttributes returns the attributes set in config that its
// protocol does not use, in schema order. dns_expected_records = [] is not
// one of them: it clears the records a monitor kept from its time as a dns
// monitor (#108), which only a write can do.
func forbiddenProtocolAttributes(values map[string]attr.Value, protocol types.String) []string {
	found := setAttributes(values, protocolForbidden[protocol.ValueString()])
	if records, ok := values["dns_expected_records"].(types.List); ok && isEmptyList(records) {
		found = slices.DeleteFunc(found, func(name string) bool { return name == "dns_expected_records" })
	}
	return found
}

// ModifyPlan holds the checks that need the prior state, which ValidateConfig
// never sees: the quorum against the regions (an omitted confirmation_count
// keeps the stored one) and the move out of dns.
func (r *uptimeMonitorResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return // destroy
	}
	var plan, config uptimeMonitorModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var state *uptimeMonitorModel
	if !req.State.Raw.IsNull() {
		state = &uptimeMonitorModel{}
		resp.Diagnostics.Append(req.State.Get(ctx, state)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	// A plan that changes nothing sends nothing, so it is never refused: a
	// monitor the server already holds in that state (a region removed under
	// it) must not block every plan of the configuration.
	if state == nil || !req.Plan.Raw.Equal(req.State.Raw) {
		checkQuorumWithinRegions(plan, config, state, &resp.Diagnostics)
	}
	warnIPVersionsOnMoveOutOfDNS(config, state, &resp.Diagnostics)
}

// probeRegionIDsEmptyDetail explains the refusal of `probe_region_ids = []`.
// The API's create reads an empty list as no list (assign_create_defaults:
// every active region), so the apply failed as an inconsistent result; its
// update stores it, and a monitor with no region is never checked. Leaving the
// attribute out means every active region only on a create: on an existing
// monitor it keeps the stored regions, which for one an older provider cleared
// with [] are none, so the detail says to name them there.
const probeRegionIDsEmptyDetail = "probe_region_ids = [] does not mean \"no region\": on a create the API " +
	"reads an empty list as every active region, and on an update it would leave a monitor that no " +
	"region ever checks. On a new monitor, leave probe_region_ids out to check from every active " +
	"region. On an existing monitor, name its regions (for example " +
	"data.fivenines_probe_regions.all.regions[*].id for all of them): leaving the attribute out keeps " +
	"the regions it has. A module that passes a variable through can send null for no choice, such as " +
	"length(var.regions) > 0 ? var.regions : null."

// checkQuorumWithinRegions refuses a confirmation_count above the number of
// probe regions, when both are known at plan time. The API refuses it with a
// 422 on an update and lowers it to the region count on a create, which then
// reads back different from the plan (an inconsistent result).
//
// The count is the planned one: the configuration's, or on an update the
// stored one it keeps when the configuration leaves it out (#60's
// UseStateForUnknown). The regions are the configuration's, or on an update
// the stored ones when the configuration leaves them out: Update does not send
// an omitted list, so the server keeps the stored regions, though the plan
// shows the computed attribute unknown. Anything unknown (a region list from
// another resource) waits for the apply: Terraform plans the resource again
// once it is known, and this check refuses it then, before any request (a
// destroy-first replacement has deleted the old monitor by then). A create
// that omits the regions (every active region, a number only the server
// knows) is left to the server, and so is an empty list, which can only be a
// stored [] written before the schema refused `probe_region_ids = []` (#92).
func checkQuorumWithinRegions(plan, config uptimeMonitorModel, state *uptimeMonitorModel, diags *diag.Diagnostics) {
	count := plan.ConfirmationCount
	if count.IsNull() || count.IsUnknown() {
		return
	}
	regions := config.ProbeRegionIDs
	if regions.IsNull() && state != nil {
		regions = state.ProbeRegionIDs
	}
	if regions.IsNull() || regions.IsUnknown() {
		return
	}
	distinct := map[int64]bool{}
	for _, elem := range regions.Elements() {
		v, ok := elem.(types.Int64)
		// A null element never gets here from a configuration: probe_region_ids'
		// NoNullEntries refuses it at validation, before the plan (#97). Should
		// one get through, it is no region id (read as one it would be id 0),
		// so it is not counted and the check stands aside.
		if !ok || v.IsUnknown() || v.IsNull() {
			return
		}
		distinct[v.ValueInt64()] = true
	}
	n := int64(len(distinct))
	if n == 0 || count.ValueInt64() <= n {
		return
	}

	kept := ""
	if config.ConfirmationCount.IsNull() {
		kept = fmt.Sprintf(" confirmation_count is not in the configuration, so the monitor keeps its "+
			"stored %d.", count.ValueInt64())
	}
	diags.AddAttributeError(
		path.Root("confirmation_count"),
		"confirmation_count is above the number of probe regions",
		fmt.Sprintf("confirmation_count is %d, but probe_region_ids names %d region(s), and a monitor "+
			"cannot need more failing regions than it checks from: the API refuses it (422) on an update, "+
			"and lowers it on a create, which fails the apply.%s Set confirmation_count to %d or less, or "+
			"add regions to probe_region_ids.", count.ValueInt64(), n, kept, n),
	)
}

// warnIPVersionsOnMoveOutOfDNS warns on the plan that changes the protocol
// from dns with ip_families or ip_version set. On a monitor that has version
// rows (it checked IPv4 and IPv6 separately before it became a dns monitor),
// the API refuses either attribute in the request that takes it out of dns
// ("in two requests", UptimeMonitor#read_api_ip_versions), so Update does not
// resend an unchanged value on that move, and a changed one is refused: either
// way the value is settled by a second apply. The provider cannot see whether
// the monitor has those rows (a dns monitor reads families as []), so the
// warning says when it applies. A warning, not an error: the move itself is
// valid, and on a monitor without rows the API takes the value at once.
func warnIPVersionsOnMoveOutOfDNS(config uptimeMonitorModel, state *uptimeMonitorModel, diags *diag.Diagnostics) {
	if state == nil || state.Protocol.ValueString() != "dns" {
		return
	}
	if config.Protocol.IsNull() || config.Protocol.IsUnknown() || config.Protocol.ValueString() == "dns" {
		return
	}
	// ip_version and ip_families conflict, so at most one is set.
	name := "ip_families"
	if config.IPFamilies.IsNull() {
		if config.IPVersion.IsNull() {
			return
		}
		name = "ip_version"
	}
	diags.AddAttributeWarning(
		path.Root(name),
		"Moving out of dns can take a second apply for "+name,
		fmt.Sprintf("This plan changes the protocol from \"dns\" to %[1]q with %[2]s set. If the monitor "+
			"checked IPv4 and IPv6 separately before it became a dns monitor, the API refuses the IP "+
			"versions in the request that moves it out of dns, so this apply cannot set them: a value that "+
			"differs from the monitor's is refused (422), and an unchanged one is not sent, so if the "+
			"versions the monitor checks once it leaves dns differ from it, this apply ends with an "+
			"inconsistent-result error and the next one sends the value. To move in two clean steps, "+
			"remove %[2]s from the configuration for this apply (the monitor keeps its IP versions), then "+
			"set it again and apply once more. A plan that replaces the monitor (-replace, "+
			"replace_triggered_by) creates it with %[2]s at once and needs neither step.",
			config.Protocol.ValueString(), name),
	)
}

func (r *uptimeMonitorResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected Resource Configure Type",
			"Expected *client.Client, got unexpected type.")
		return
	}
	r.client = c
}

func (r *uptimeMonitorResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan uptimeMonitorModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	input := client.CreateUptimeMonitorInput{
		Name:     plan.Name.ValueString(),
		Protocol: plan.Protocol.ValueString(),
	}
	if !plan.URL.IsNull() && !plan.URL.IsUnknown() {
		input.URL = plan.URL.ValueString()
	}
	if !plan.Hostname.IsNull() && !plan.Hostname.IsUnknown() {
		input.Hostname = plan.Hostname.ValueString()
	}
	if !plan.Port.IsNull() && !plan.Port.IsUnknown() {
		v := int(plan.Port.ValueInt64())
		input.Port = &v
	}
	if !plan.HTTPMethod.IsNull() && !plan.HTTPMethod.IsUnknown() {
		input.HTTPMethod = plan.HTTPMethod.ValueString()
	}
	if !plan.IPVersion.IsNull() && !plan.IPVersion.IsUnknown() {
		input.IPVersion = plan.IPVersion.ValueString()
	}
	// Known only when the configuration sets it: with no default, an omitted
	// list is unknown on create and the server picks.
	if families, ok := knownStrings(plan.IPFamilies); ok {
		input.IPFamilies = families
	}
	if !plan.IntervalSeconds.IsNull() && !plan.IntervalSeconds.IsUnknown() {
		v := int(plan.IntervalSeconds.ValueInt64())
		input.IntervalSeconds = &v
	}
	if !plan.TimeoutSeconds.IsNull() && !plan.TimeoutSeconds.IsUnknown() {
		v := int(plan.TimeoutSeconds.ValueInt64())
		input.TimeoutSeconds = &v
	}
	if !plan.ConfirmationCount.IsNull() && !plan.ConfirmationCount.IsUnknown() {
		v := int(plan.ConfirmationCount.ValueInt64())
		input.ConfirmationCount = &v
	}
	// An empty set needs no key on create: a new monitor links nothing.
	if hostIDs, ok := knownStrings(plan.HostIDs); ok {
		input.HostIDs = hostIDs
	}
	if !plan.Keyword.IsNull() && !plan.Keyword.IsUnknown() {
		input.Keyword = plan.Keyword.ValueString()
	}
	if !plan.KeywordAbsent.IsNull() && !plan.KeywordAbsent.IsUnknown() {
		v := plan.KeywordAbsent.ValueBool()
		input.KeywordAbsent = &v
	}
	if !plan.FollowRedirects.IsNull() && !plan.FollowRedirects.IsUnknown() {
		v := plan.FollowRedirects.ValueBool()
		input.FollowRedirects = &v
	}
	if !plan.ExpectedStatusCodes.IsNull() && !plan.ExpectedStatusCodes.IsUnknown() {
		var codes []int
		for _, elem := range plan.ExpectedStatusCodes.Elements() {
			if v, ok := elem.(types.Int64); ok {
				codes = append(codes, int(v.ValueInt64()))
			}
		}
		input.ExpectedStatusCodes = codes
	}
	if !plan.ProbeRegionIDs.IsNull() && !plan.ProbeRegionIDs.IsUnknown() {
		var ids []int64
		for _, elem := range plan.ProbeRegionIDs.Elements() {
			if v, ok := elem.(types.Int64); ok {
				ids = append(ids, v.ValueInt64())
			}
		}
		input.ProbeRegionIDs = ids
	}
	if !plan.DNSRecordType.IsNull() && !plan.DNSRecordType.IsUnknown() {
		input.DNSRecordType = plan.DNSRecordType.ValueString()
	}
	// Known only when the configuration sets it (Optional+Computed, #108): an
	// omitted list is unknown on create and sends nothing, so the probe's first
	// check can seed it. [] goes as [], which the API stores as no records.
	if records, ok := knownStrings(plan.DNSExpectedRecords); ok {
		input.DNSExpectedRecords = &records
	}
	if !plan.CustomHeaders.IsNull() && !plan.CustomHeaders.IsUnknown() {
		headers := make(map[string]string)
		for k, v := range plan.CustomHeaders.Elements() {
			if sv, ok := v.(types.String); ok {
				headers[k] = sv.ValueString()
			}
		}
		input.CustomHeaders = headers
	}
	if !plan.CustomBody.IsNull() && !plan.CustomBody.IsUnknown() {
		input.CustomBody = plan.CustomBody.ValueString()
	}
	if !plan.ContentType.IsNull() && !plan.ContentType.IsUnknown() {
		input.ContentType = plan.ContentType.ValueString()
	}
	if !plan.RecoveryCount.IsNull() && !plan.RecoveryCount.IsUnknown() {
		v := int(plan.RecoveryCount.ValueInt64())
		input.RecoveryCount = &v
	}

	tflog.Debug(ctx, "Creating uptime monitor", map[string]interface{}{"name": input.Name})

	monitor, err := r.client.CreateUptimeMonitor(ctx, input)
	if err != nil {
		resp.Diagnostics.AddError("Error creating uptime monitor", err.Error())
		return
	}

	// Monitors are created running, so an explicit paused = true is a follow-up call.
	if !plan.Paused.IsNull() && !plan.Paused.IsUnknown() && plan.Paused.ValueBool() {
		paused, err := r.client.PauseUptimeMonitor(ctx, monitor.ID)
		if err != nil {
			// The monitor already exists server-side. Terraform taints a resource whose
			// Create errors with state set, so the next apply replaces it — that still
			// beats writing no state, which would leak this monitor and create a second
			// one on the next apply.
			r.mapToState(ctx, monitor, &plan, &resp.Diagnostics)
			resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
			resp.Diagnostics.AddError("Error pausing uptime monitor after creation",
				"The monitor was created but could not be paused. It is recorded as tainted, so the next apply "+
					"will destroy and recreate it (losing its check history).\n\n"+err.Error())
			return
		}
		monitor = paused
	}

	r.mapToState(ctx, monitor, &plan, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *uptimeMonitorResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state uptimeMonitorModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	monitor, _, err := r.client.GetUptimeMonitor(ctx, state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading uptime monitor", err.Error())
		return
	}

	r.mapToState(ctx, monitor, &state, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *uptimeMonitorResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan uptimeMonitorModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var state uptimeMonitorModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.ID.ValueString()

	input := client.UpdateUptimeMonitorInput{}
	if !plan.Name.IsNull() && !plan.Name.IsUnknown() {
		v := plan.Name.ValueString()
		input.Name = &v
	}
	if !plan.Protocol.IsNull() && !plan.Protocol.IsUnknown() {
		v := plan.Protocol.ValueString()
		input.Protocol = &v
	}
	if !plan.URL.IsNull() && !plan.URL.IsUnknown() {
		v := plan.URL.ValueString()
		input.URL = &v
	}
	if !plan.Hostname.IsNull() && !plan.Hostname.IsUnknown() {
		v := plan.Hostname.ValueString()
		input.Hostname = &v
	}
	if !plan.HTTPMethod.IsNull() && !plan.HTTPMethod.IsUnknown() {
		v := plan.HTTPMethod.ValueString()
		input.HTTPMethod = &v
	}
	// The IP versions and the instance links go only when the plan changes
	// them. The provider used to send its ip_version default ("auto") on every
	// apply, and on a monitor that checks each version separately that turns
	// back on a version switched off in the dashboard. A value the
	// configuration leaves out is the prior state (see ipVersionsFollowState
	// and UseStateForUnknown), so it never differs and is never sent; and
	// whichever IP attribute the configuration changes, the plan modifier
	// leaves the other unknown, so the two are never sent together.
	//
	// A configured ip_version also goes with a move into dns, unchanged or
	// not, as ip_families does below: a dns monitor reads its versions from
	// the ip_version column, which the dashboard's switches never write, so on
	// a monitor whose switches moved since the column was last written the
	// alias would read back the stale column, not the value planned. The API
	// takes it there: once the request makes the monitor dns its versions are
	// not switches (UptimeMonitor#ip_versions_switched? is false for dns), and
	// an ip_version sent alone is written to the column. A plan that changes
	// the protocol holds ip_version only from the configuration
	// (ipVersionsFollowState leaves an omitted one unknown).
	entersDNS := state.Protocol.ValueString() != "dns" && plan.Protocol.ValueString() == "dns"
	if !plan.IPVersion.IsNull() && !plan.IPVersion.IsUnknown() && (!plan.IPVersion.Equal(state.IPVersion) || entersDNS) {
		v := plan.IPVersion.ValueString()
		input.IPVersion = &v
	}
	// A configured list also goes with a target move, unchanged or not. On a
	// monitor that checks each version separately, moving the target to an IP
	// address turns the other version off server-side, so a list naming both
	// that stayed home would read back shorter than planned ("inconsistent
	// result after apply", after the move landed). Sent, the API refuses the
	// move with the reason instead. The move is read from the configuration,
	// as the plan modifier reads it: the plan holds unknowns for the computed
	// hostname. A list the configuration leaves out is unknown in such a plan
	// (ipVersionsFollowState), so it is never sent here. A move into dns
	// needs it as much: a dns monitor reads its versions from the ip_version
	// column, which the dashboard's switches never write, so the list is what
	// keeps them as planned. Only a move out of dns goes without it: on a
	// monitor that checked each version separately before it became a dns
	// monitor, the API refuses any list in that request ("in two requests"),
	// as the ip_families description tells, and an unchanged list needs no
	// sending on any monitor.
	leavesDNS := state.Protocol.ValueString() == "dns" && plan.Protocol.ValueString() != "dns"
	if families, ok := knownStrings(plan.IPFamilies); ok &&
		(!plan.IPFamilies.Equal(state.IPFamilies) ||
			(!leavesDNS && ipVersionsMayMove(ctx, req.Config, req.State, &resp.Diagnostics))) {
		input.IPFamilies = &families
	}
	if resp.Diagnostics.HasError() {
		return
	}
	if hostIDs, ok := knownStrings(plan.HostIDs); ok && !plan.HostIDs.Equal(state.HostIDs) {
		// knownStrings returns a non-nil slice, so host_ids = [] travels as the
		// explicit [] that unlinks: the API drops a null on this key.
		input.HostIDs = &hostIDs
	}
	if !plan.IntervalSeconds.IsNull() && !plan.IntervalSeconds.IsUnknown() {
		v := int(plan.IntervalSeconds.ValueInt64())
		input.IntervalSeconds = &v
	}
	if !plan.TimeoutSeconds.IsNull() && !plan.TimeoutSeconds.IsUnknown() {
		v := int(plan.TimeoutSeconds.ValueInt64())
		input.TimeoutSeconds = &v
	}
	if !plan.ConfirmationCount.IsNull() && !plan.ConfirmationCount.IsUnknown() {
		v := int(plan.ConfirmationCount.ValueInt64())
		input.ConfirmationCount = &v
	}
	if !plan.KeywordAbsent.IsNull() && !plan.KeywordAbsent.IsUnknown() {
		v := plan.KeywordAbsent.ValueBool()
		input.KeywordAbsent = &v
	}
	if !plan.FollowRedirects.IsNull() && !plan.FollowRedirects.IsUnknown() {
		v := plan.FollowRedirects.ValueBool()
		input.FollowRedirects = &v
	}
	if !plan.ExpectedStatusCodes.IsNull() && !plan.ExpectedStatusCodes.IsUnknown() {
		var codes []int
		for _, elem := range plan.ExpectedStatusCodes.Elements() {
			if v, ok := elem.(types.Int64); ok {
				codes = append(codes, int(v.ValueInt64()))
			}
		}
		input.ExpectedStatusCodes = codes
	}
	if !plan.ProbeRegionIDs.IsNull() && !plan.ProbeRegionIDs.IsUnknown() {
		// Never empty here: the schema refuses `probe_region_ids = []`.
		ids := make([]int64, 0, len(plan.ProbeRegionIDs.Elements()))
		for _, elem := range plan.ProbeRegionIDs.Elements() {
			if v, ok := elem.(types.Int64); ok {
				ids = append(ids, v.ValueInt64())
			}
		}
		input.ProbeRegionIDs = &ids
	}
	if !plan.RecoveryCount.IsNull() && !plan.RecoveryCount.IsUnknown() {
		v := int(plan.RecoveryCount.ValueInt64())
		input.RecoveryCount = &v
	}

	// Protocol-scoped attributes are assigned unconditionally: a null plan value
	// becomes a nil pointer, which serialises as JSON null and clears the stored
	// value. Omitting them instead would leave the previous protocol's settings
	// behind, and the API would keep echoing values the plan says are null —
	// "Provider produced inconsistent result after apply" on the next apply.
	if !plan.Port.IsNull() && !plan.Port.IsUnknown() {
		v := int(plan.Port.ValueInt64())
		input.Port = &v
	}
	if !plan.Keyword.IsNull() && !plan.Keyword.IsUnknown() {
		v := plan.Keyword.ValueString()
		input.Keyword = &v
	}
	if !plan.DNSRecordType.IsNull() && !plan.DNSRecordType.IsUnknown() {
		v := plan.DNSRecordType.ValueString()
		input.DNSRecordType = &v
	}
	// dns_expected_records is Optional+Computed (#108): it goes only when the
	// configuration sets it, [] included, which clears the records. A
	// configuration that leaves it out plans the prior state or unknown
	// (dnsExpectedRecordsFollowState) and sends no key, so the records are the
	// server's to keep or to forget. Whether to send is read from the configuration (a
	// planned prior state looks the same as a configured list, and re-sending
	// it would overwrite a seed that landed after the refresh); what to send
	// is the plan's value, which under `ignore_changes` is the prior state,
	// not the configuration as written.
	var configRecords types.List
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("dns_expected_records"), &configRecords)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !configRecords.IsNull() {
		if records, ok := knownStrings(plan.DNSExpectedRecords); ok {
			input.DNSExpectedRecords = &records
		}
	}
	// custom_headers never sends a JSON null, unlike the scalars above.
	// `monitor_params` permits it as `custom_headers: {}`, and Rails strong
	// params drops a null on a collection key: the PATCH is accepted, the
	// stored value survives, and the API keeps echoing headers the plan says
	// are null. An empty hash is the clear the permit list actually accepts:
	// the server stores it as {} (the column default), which its serializer
	// renders identically to null.
	headers := make(map[string]string)
	if !plan.CustomHeaders.IsUnknown() {
		for k, v := range plan.CustomHeaders.Elements() {
			if sv, ok := v.(types.String); ok {
				headers[k] = sv.ValueString()
			}
		}
		input.CustomHeaders = &headers
	}
	if !plan.CustomBody.IsNull() && !plan.CustomBody.IsUnknown() {
		v := plan.CustomBody.ValueString()
		input.CustomBody = &v
	}
	if !plan.ContentType.IsNull() && !plan.ContentType.IsUnknown() {
		v := plan.ContentType.ValueString()
		input.ContentType = &v
	}

	var monitor *client.UptimeMonitor
	for attempt := 0; attempt < 3; attempt++ {
		_, etag, err := r.client.GetUptimeMonitor(ctx, id)
		if err != nil {
			resp.Diagnostics.AddError("Error reading uptime monitor for update", err.Error())
			return
		}
		monitor, err = r.client.UpdateUptimeMonitor(ctx, id, etag, input)
		if err != nil {
			if client.IsPreconditionFailed(err) && attempt < 2 {
				tflog.Debug(ctx, "ETag mismatch on uptime monitor update, retrying", map[string]interface{}{"attempt": attempt + 1})
				continue
			}
			resp.Diagnostics.AddError("Error updating uptime monitor", err.Error())
			return
		}
		break
	}

	// pause/resume are separate endpoints, and both echo back the monitor.
	//
	// Deciding whether to call them from the echoed `status` alone is unsafe:
	// status is probe-derived, so a monitor that is paused server-side can report
	// "unknown" and make the check conclude it is already running — the resume is
	// skipped, state says the monitor is live, and alerting stays off. Prior state
	// records the intent instead. Act unless BOTH signals agree we are already in
	// the target state; the endpoints are idempotent, so a redundant call is free.
	if !plan.Paused.IsNull() && !plan.Paused.IsUnknown() {
		wantPaused := plan.Paused.ValueBool()
		// Prior state records what the last apply or refresh established, so it is
		// the authoritative signal. The echoed status is only the fallback (import,
		// first apply): it is probe-derived, so a monitor that is paused
		// server-side can report "unknown", and believing that would skip the
		// resume and leave alerting off while state claims the monitor is live.
		isPaused := monitor.Status == client.StatusPaused
		if !state.Paused.IsNull() && !state.Paused.IsUnknown() {
			isPaused = state.Paused.ValueBool()
		}

		if isPaused != wantPaused {
			action, verb := r.client.ResumeUptimeMonitor, "resuming"
			if wantPaused {
				action, verb = r.client.PauseUptimeMonitor, "pausing"
			}
			updated, err := action(ctx, id)
			if err != nil {
				// The PATCH above already landed, so the monitor's configuration has
				// changed server-side. An Update that errors does NOT taint the
				// resource, so returning without writing state would leave Terraform
				// holding the pre-update values with no marker that they are stale.
				r.mapToState(ctx, monitor, &plan, &resp.Diagnostics)
				resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
				resp.Diagnostics.AddError("Error "+verb+" uptime monitor",
					"The monitor's configuration was updated but its paused state was not changed. "+
						"State reflects the update; re-apply to retry.\n\n"+err.Error())
				return
			}
			monitor = updated
		}
	}

	planned := plan.DNSExpectedRecords
	r.mapToState(ctx, monitor, &plan, &resp.Diagnostics)
	if configRecords.IsNull() && !planned.IsUnknown() {
		// Terraform expects back what it planned, which under ignore_changes is
		// the prior records whatever this apply moves. Sending them instead would
		// hold a new name to the former one's; the next refresh reads the server's.
		plan.DNSExpectedRecords = planned
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *uptimeMonitorResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state uptimeMonitorModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Deleting uptime monitor", map[string]interface{}{"id": state.ID.ValueString()})

	err := r.client.DeleteUptimeMonitor(ctx, state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			return
		}
		resp.Diagnostics.AddError("Error deleting uptime monitor", err.Error())
	}
}

func (r *uptimeMonitorResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func (r *uptimeMonitorResource) mapToState(ctx context.Context, m *client.UptimeMonitor, state *uptimeMonitorModel, diags *diag.Diagnostics) {
	state.ID = types.StringValue(m.ID)
	state.Name = types.StringValue(m.Name)
	state.Protocol = types.StringValue(m.Protocol)
	state.Paused = types.BoolValue(m.Status == client.StatusPaused)
	state.URL = types.StringValue(m.URL)
	state.Hostname = types.StringValue(m.Hostname)
	if m.Port != nil {
		state.Port = types.Int64Value(int64(*m.Port))
	} else {
		state.Port = types.Int64Null()
	}
	state.HTTPMethod = types.StringValue(m.HTTPMethod)
	state.IPVersion = types.StringValue(m.IPVersion)
	state.IPFamilies = stringSet(m.IPFamilies)
	state.Families = uptimeattr.FamiliesValue(m.Families)
	state.IntervalSeconds = types.Int64Value(int64(m.IntervalSeconds))
	state.TimeoutSeconds = types.Int64Value(int64(m.TimeoutSeconds))
	state.ConfirmationCount = types.Int64Value(int64(m.ConfirmationCount))
	switch {
	case m.Keyword != "":
		state.Keyword = types.StringValue(m.Keyword)
	case isKnownEmptyString(state.Keyword):
		// `keyword = ""` is a legal config; keep the pinned empty string rather
		// than flipping it to null, exactly as for empty lists and maps.
	default:
		state.Keyword = types.StringNull()
	}
	state.KeywordAbsent = types.BoolValue(m.KeywordAbsent)
	state.FollowRedirects = types.BoolValue(m.FollowRedirects)

	// Convert expected_status_codes ([]int → []int64 for ListValueFrom)
	codes64 := make([]int64, len(m.ExpectedStatusCodes))
	for i, c := range m.ExpectedStatusCodes {
		codes64[i] = int64(c)
	}
	codesList, d := types.ListValueFrom(ctx, types.Int64Type, codes64)
	diags.Append(d...)
	state.ExpectedStatusCodes = codesList

	// Convert probe_region_ids
	switch {
	case len(m.ProbeRegionIDs) > 0:
		regionsList, d := types.ListValueFrom(ctx, types.Int64Type, m.ProbeRegionIDs)
		diags.Append(d...)
		// The API reads the regions through a join with no ORDER BY, so their
		// order is the database's, not the one written. The same regions keep
		// the order the plan or the state held; a changed set takes the API's.
		state.ProbeRegionIDs = keepListOrder(regionsList, state.ProbeRegionIDs)
	case isEmptyList(state.ProbeRegionIDs):
		// A state of [] written before the schema refused `probe_region_ids =
		// []` (an update could clear the regions) stays [] while the API reads
		// none, rather than turning null on a refresh.
	default:
		state.ProbeRegionIDs = types.ListNull(types.Int64Type)
	}

	// Always a known set, empty when nothing is linked: a configuration of []
	// reads back as [], and one that leaves the attribute out holds whatever
	// the dashboard linked.
	state.HostIDs = stringSet(m.HostIDs)

	// DNS fields
	if m.DNSRecordType != "" {
		state.DNSRecordType = types.StringValue(m.DNSRecordType)
	} else {
		state.DNSRecordType = types.StringNull()
	}
	// Always a known list, empty when the monitor holds none (the API reads its
	// null as []): a configuration of [] reads back as [], and one that leaves
	// the attribute out holds whatever the server has, the probe's seed
	// included.
	state.DNSExpectedRecords = stringListValue(m.DNSExpectedRecords)

	// Custom HTTP fields
	switch {
	case len(m.CustomHeaders) > 0:
		headersMap, d := types.MapValueFrom(ctx, types.StringType, m.CustomHeaders)
		diags.Append(d...)
		state.CustomHeaders = headersMap
	case isEmptyMap(state.CustomHeaders):
		// A config of {} must not come back null, or the plan re-proposes {}
		// and every apply fails.
	default:
		state.CustomHeaders = types.MapNull(types.StringType)
	}
	switch {
	case m.CustomBody != "":
		state.CustomBody = types.StringValue(m.CustomBody)
	case isKnownEmptyString(state.CustomBody):
		// `custom_body = ""` is a legal config, and CreateUptimeMonitorInput
		// drops it via omitempty, so the API answers null on the first apply.
		// Keep the pinned empty string rather than flipping it to null — the
		// same carve-out `keyword` has above, for the same reason.
	default:
		state.CustomBody = types.StringNull()
	}
	if m.ContentType != "" {
		state.ContentType = types.StringValue(m.ContentType)
	} else {
		state.ContentType = types.StringNull()
	}

	state.RecoveryCount = types.Int64Value(int64(m.RecoveryCount))

	state.Status = types.StringValue(m.Status)
	state.SSLExpiresAt = optionalString(m.SSLExpiresAt)
	state.SSLIssuedAt = optionalString(m.SSLIssuedAt)
	state.SSLCertificate = uptimeattr.CertificateValue(m.SSLCertificate)
	state.LastError = optionalString(m.LastError)
	state.NextCheckAt = optionalString(m.NextCheckAt)
	state.LastCheckAt = optionalString(m.LastCheckAt)
	state.CreatedAt = types.StringValue(m.CreatedAt)
	state.UpdatedAt = types.StringValue(m.UpdatedAt)
}

// isEmptyList reports whether v is a known, non-null list with no elements.
func isEmptyList(v types.List) bool {
	return !v.IsNull() && !v.IsUnknown() && len(v.Elements()) == 0
}

// isEmptyMap reports whether v is a known, non-null map with no elements.
func isEmptyMap(v types.Map) bool {
	return !v.IsNull() && !v.IsUnknown() && len(v.Elements()) == 0
}

// isKnownEmptyString reports whether v is a known, non-null empty string.
func isKnownEmptyString(v types.String) bool {
	return !v.IsNull() && !v.IsUnknown() && v.ValueString() == ""
}
