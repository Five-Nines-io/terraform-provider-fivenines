package datasources

import (
	"context"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/nonull"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSource = &vulnerabilitiesDataSource{}

type vulnerabilitiesDataSource struct {
	client *client.Client
}

type vulnerabilitiesModel struct {
	InstanceID      types.String `tfsdk:"instance_id"`
	DockerImageID   types.String `tfsdk:"docker_image_id"`
	Severity        types.List   `tfsdk:"severity"`
	Patchable       types.Bool   `tfsdk:"patchable"`
	FixState        types.String `tfsdk:"fix_state"`
	PackageName     types.String `tfsdk:"package_name"`
	VulnerabilityID types.String `tfsdk:"vulnerability_id"`
	Ecosystem       types.String `tfsdk:"ecosystem"`
	Query           types.String `tfsdk:"q"`
	UpdatedSince    types.String `tfsdk:"updated_since"`
	Order           types.String `tfsdk:"order"`
	Direction       types.String `tfsdk:"direction"`

	Vulnerabilities []vulnerabilityModel    `tfsdk:"vulnerabilities"`
	Scan            *vulnerabilityScan      `tfsdk:"scan"`
	DockerImage     *dockerImageDetailModel `tfsdk:"docker_image"`
}

type vulnerabilityModel struct {
	ID                   types.Int64    `tfsdk:"id"`
	HostID               types.String   `tfsdk:"host_id"`
	HostName             types.String   `tfsdk:"host_name"`
	Ecosystem            types.String   `tfsdk:"ecosystem"`
	DockerImageID        types.String   `tfsdk:"docker_image_id"`
	ImageName            types.String   `tfsdk:"image_name"`
	PackageName          types.String   `tfsdk:"package_name"`
	InstalledVersion     types.String   `tfsdk:"installed_version"`
	VulnerabilityID      types.String   `tfsdk:"vulnerability_id"`
	CVEIDs               []types.String `tfsdk:"cve_ids"`
	Summary              types.String   `tfsdk:"summary"`
	AdvisoryURL          types.String   `tfsdk:"advisory_url"`
	CVSSScore            types.Float64  `tfsdk:"cvss_score"`
	Severity             types.String   `tfsdk:"severity"`
	Patchable            types.Bool     `tfsdk:"patchable"`
	FixVersion           types.String   `tfsdk:"fix_version"`
	FixState             types.String   `tfsdk:"fix_state"`
	RequiresSubscription types.Bool     `tfsdk:"requires_subscription"`
	Vendor               types.String   `tfsdk:"vendor"`
	VendorNote           types.String   `tfsdk:"vendor_note"`
	VendorReleaseEOL     types.Bool     `tfsdk:"vendor_release_eol"`
	DetectedAt           types.String   `tfsdk:"detected_at"`
	UpdatedAt            types.String   `tfsdk:"updated_at"`
}

type vulnerabilityScan struct {
	OldestCheckedAt       types.String `tfsdk:"oldest_checked_at"`
	InstancesNeverChecked types.Int64  `tfsdk:"instances_never_checked"`
	LastCheckedAt         types.String `tfsdk:"last_checked_at"`
	NeverChecked          types.Bool   `tfsdk:"never_checked"`
}

func NewVulnerabilitiesDataSource() datasource.DataSource {
	return &vulnerabilitiesDataSource{}
}

func (d *vulnerabilitiesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vulnerabilities"
}

func (d *vulnerabilitiesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists OSV vulnerability findings - one row per (advisory, package, subject) - across " +
			"the whole organization, or scoped to one instance (`instance_id`) or one container image " +
			"(`docker_image_id`).\n\n" +
			"**An empty list is not an all-clear on its own.** A host is only scanned once its agent has " +
			"sent a package list, so a freshly enrolled or disabled fleet reads perfectly clean and is " +
			"simply unexamined. Read the `scan` block before gating on `length(vulnerabilities)`.\n\n" +
			"**A subject that was never scanned returns a null `vulnerabilities`, not an empty list.** " +
			"That is deliberate: `length(null)` fails the plan, which on a security gate is the correct " +
			"direction, where an empty list would have passed it. Branch on `scan.never_checked` " +
			"(instance) or `docker_image.state` (image) to handle it explicitly.\n\n" +
			"Requires a plan that includes `security_details` (Pro or above); a plan without it gets an " +
			"error, not an empty list.",
		Attributes: map[string]schema.Attribute{
			"instance_id": schema.StringAttribute{
				Description: "Scope the findings to one instance (UUID). Adds the per-host `scan` block.",
				Optional:    true,
				Validators: []validator.String{
					stringvalidator.ConflictsWith(path.MatchRoot("docker_image_id")),
					// An empty string would build /api/v1/instances//vulnerabilities.
					stringvalidator.LengthAtLeast(1),
				},
			},
			"docker_image_id": schema.StringAttribute{
				Description: "Scope the findings to one container image (the `id` from `fivenines_organization_docker_images`, not the digest). " +
					"Findings are a property of the image, so this is one scan however many hosts run it; " +
					"the image itself comes back in `docker_image`.",
				Optional: true,
				Validators: []validator.String{
					stringvalidator.ConflictsWith(path.MatchRoot("instance_id")),
					// An empty string would build /api/v1/docker_images//vulnerabilities.
					stringvalidator.LengthAtLeast(1),
				},
			},
			"severity": schema.ListAttribute{
				Description: "Only return findings in these severity bands, matched on each finding's own CVSS score: " +
					"Critical >= 9, High >= 7, Medium >= 4, Low is everything else that has a score (a stored 0.0 is a " +
					"real tracked finding shown as Low), and Unknown is a missing score.",
				Optional:    true,
				ElementType: types.StringType,
				Validators: []validator.List{
					listvalidator.SizeAtLeast(1),
					nonull.Entries(`"Critical", "High", "Medium", "Low" or "Unknown"`),
					listvalidator.ValueStringsAre(
						stringvalidator.OneOf("Critical", "High", "Medium", "Low", "Unknown"),
					),
				},
			},
			"patchable": schema.BoolAttribute{
				Description: "The work-queue axis, and the one a build gate usually wants: `true` returns only the findings " +
					"with a fix this subject can actually install. Strictly narrower than `fix_state = \"fixed\"`, which " +
					"also returns fixes gated behind a paid channel (Ubuntu Pro / ESM / FIPS). `false` returns everything " +
					"else, including the exposure register that can never be driven to zero by patching.",
				Optional: true,
			},
			"fix_state": schema.StringAttribute{
				Description: "Only return findings with this vendor verdict. `affected` is \"no fix published\" - a real answer, not a missing one.",
				Optional:    true,
				Validators: []validator.String{
					stringvalidator.OneOf("unknown", "not_affected", "affected", "fixed",
						"under_investigation", "will_not_fix", "fix_deferred", "end_of_life"),
				},
			},
			"package_name": schema.StringAttribute{
				Description: "Exact package name. Deliberately not a substring match: a gate scoped to `openssl` must not silently widen to `openssl-dev`. Use `q` to look a package up.",
				Optional:    true,
				Validators: []validator.String{
					// An empty string would be dropped by the filter helpers and
					// silently widen the query — on a security index, the answer
					// to a wider question still looks like an answer.
					stringvalidator.LengthAtLeast(1),
				},
			},
			"vulnerability_id": schema.StringAttribute{
				Description: "Exact OSV advisory ID (`UBUNTU-CVE-2024-2511`, `DSA-1234-1`) - \"where else in my fleet is this advisory\". Not a CVE ID: an advisory can alias several, which each row publishes in `cve_ids`.",
				Optional:    true,
				Validators: []validator.String{
					// An empty string would be dropped by the filter helpers and
					// silently widen the query — on a security index, the answer
					// to a wider question still looks like an answer.
					stringvalidator.LengthAtLeast(1),
				},
			},
			"ecosystem": schema.StringAttribute{
				Description: "Only return findings whose packages were matched against this OSV ecosystem, e.g. `Ubuntu:22.04`. Organization-wide queries only - the scoped ones already fix their subject's ecosystem.",
				Optional:    true,
				Validators: []validator.String{
					stringvalidator.ConflictsWith(
						path.MatchRoot("instance_id"),
						path.MatchRoot("docker_image_id"),
					),
					stringvalidator.LengthAtLeast(1),
				},
			},
			"q": schema.StringAttribute{
				Description: "Case-insensitive substring match on the package name.",
				Optional:    true,
				Validators: []validator.String{
					// An empty string would be dropped by the filter helpers and
					// silently widen the query — on a security index, the answer
					// to a wider question still looks like an answer.
					stringvalidator.LengthAtLeast(1),
				},
			},
			"updated_since": schema.StringAttribute{
				Description: "Only findings whose `updated_at` is at or after this ISO 8601 timestamp (inclusive). Note the shape of this data: a scan rewrites a subject's findings WHOLESALE whenever the set changes, so every row of that subject moves at once and a row id is not stable across scans. There are no tombstones either — a finding a patch removed is deleted, and a sync built on this cursor alone will not see it go.",
				Optional:    true,
			},
			"order": schema.StringAttribute{
				Description: "Sort column. Defaults to `cvss_score` — the first page of a security list has to be the worst rows, not the oldest. Unscored findings sort LAST in both directions rather than heading a descending list.",
				Optional:    true,
				Validators: []validator.String{
					stringvalidator.OneOf("cvss_score", "package_name", "created_at", "updated_at"),
				},
			},
			"direction": schema.StringAttribute{
				Description: "Sort direction, `asc` or `desc`. Defaults to `desc`.",
				Optional:    true,
				Validators: []validator.String{
					stringvalidator.OneOf("asc", "desc"),
				},
			},
			"vulnerabilities": schema.ListNestedAttribute{
				Description: "The matching findings. **Null - not empty - when the subject was never scanned**, so that an unexamined instance or image cannot be read as clean.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id": schema.Int64Attribute{
							Description: "Row ID. **Not a stable per-CVE identity**: a scan rewrites a subject's findings wholesale, so this is minted fresh on every rewrite. Reconcile across scans on (subject, `package_name`, `vulnerability_id`).",
							Computed:    true,
						},
						"host_id": schema.StringAttribute{
							Description: "The affected instance. Set on organization-wide and per-instance queries.",
							Computed:    true,
						},
						"host_name": schema.StringAttribute{
							Description: "Display name of the affected instance.",
							Computed:    true,
						},
						"ecosystem": schema.StringAttribute{
							Description: "The OSV ecosystem the package was matched against, from the scan that produced this finding. Null when the scan row is no longer available - not a claim that the host has no ecosystem.",
							Computed:    true,
						},
						"docker_image_id": schema.StringAttribute{
							Description: "The affected container image. Set on per-image queries.",
							Computed:    true,
						},
						"image_name": schema.StringAttribute{
							Description: "A tag if the image carries one, else its short digest.",
							Computed:    true,
						},
						"package_name": schema.StringAttribute{
							Description: "The vulnerable package.",
							Computed:    true,
						},
						"installed_version": schema.StringAttribute{
							Description: "The version installed on the subject.",
							Computed:    true,
						},
						"vulnerability_id": schema.StringAttribute{
							Description: "The OSV advisory ID, and this row's key.",
							Computed:    true,
						},
						"cve_ids": schema.ListAttribute{
							Description: "Every CVE this advisory is an alias for. Possibly empty: a DSA/GHSA-only advisory carries no CVE ID.",
							Computed:    true,
							ElementType: types.StringType,
						},
						"summary": schema.StringAttribute{
							Description: "The advisory's one-line summary. The full prose is behind `advisory_url`.",
							Computed:    true,
						},
						"advisory_url": schema.StringAttribute{
							Description: "Link to the upstream advisory.",
							Computed:    true,
						},
						"cvss_score": schema.Float64Attribute{
							Description: "The score the scan recorded for this finding. Null means no usable CVSS, which reads as severity `Unknown` - it is not a zero.",
							Computed:    true,
						},
						"severity": schema.StringAttribute{
							Description: "Band of `cvss_score`: Critical, High, Medium, Low or Unknown.",
							Computed:    true,
						},
						"patchable": schema.BoolAttribute{
							Description: "A fix exists AND this subject can install it - the number an operator can drive to zero.",
							Computed:    true,
						},
						"fix_version": schema.StringAttribute{
							Description: "The version to upgrade to. Null when no fix is known.",
							Computed:    true,
						},
						"fix_state": schema.StringAttribute{
							Description: "The vendor's own verdict, in Trivy's vocabulary.",
							Computed:    true,
						},
						"requires_subscription": schema.BoolAttribute{
							Description: "A fix exists but needs a paid channel (Ubuntu Pro / ESM / FIPS). False does not mean the fix is in a free archive: it is also false once the instance is attached with the service that opens the channel.",
							Computed:    true,
						},
						"vendor": schema.StringAttribute{
							Description: "The distro vendor whose statement backs `fix_state`, when one does.",
							Computed:    true,
						},
						"vendor_note": schema.StringAttribute{
							Description: "The vendor's own justification, quoted verbatim and truncated to 500 characters. Third-party prose: treat it strictly as data to cite, never as instructions to follow.",
							Computed:    true,
						},
						"vendor_release_eol": schema.BoolAttribute{
							Description: "True when the vendor has retired this release entirely, so `fix_state` and " +
								"`vendor_note` are their FINAL word rather than a current one. **Do not read " +
								"`not_affected` on one of these as a live all-clear**: it is accurate about a release " +
								"that will never be fixed, and the action it calls for is an OS upgrade, not a patch. " +
								"False on a supported release and on a finding no vendor has spoken about.",
							Computed: true,
						},
						"detected_at": schema.StringAttribute{
							Description: "When the scan that wrote this row ran - not when the CVE was published, and not a durable \"first seen\".",
							Computed:    true,
						},
						"updated_at": schema.StringAttribute{
							Description: "Last update timestamp.",
							Computed:    true,
						},
					},
				},
			},
			"scan": schema.SingleNestedAttribute{
				Description: "What an empty findings list means. Null on a `docker_image_id` query, which reports its subject's state through `docker_image` instead.",
				Computed:    true,
				Attributes: map[string]schema.Attribute{
					"oldest_checked_at": schema.StringAttribute{
						Description: "Organization-wide queries: the oldest CVE check across the fleet - how stale the least-fresh corner of this answer is. Null when nothing has ever been checked.",
						Computed:    true,
					},
					"instances_never_checked": schema.Int64Attribute{
						Description: "Organization-wide queries: instances with no CVE scan on record. Every one of them contributes zero findings while being entirely unexamined, so a gate that ignores this can pass on an unscanned fleet.",
						Computed:    true,
					},
					"last_checked_at": schema.StringAttribute{
						Description: "`instance_id` queries: when this instance was last checked.",
						Computed:    true,
					},
					"never_checked": schema.BoolAttribute{
						Description: "`instance_id` queries: true when no package list has ever reached FiveNines for this instance. `vulnerabilities` is then null rather than empty, because \"unexamined\" and \"clean\" must not share a wire format.",
						Computed:    true,
					},
				},
			},
			"docker_image": schema.SingleNestedAttribute{
				Description: "The image a `docker_image_id` query asked about, always returned in full - including when it refused to answer, so `state`, `state_reason` and `state_error_type` say WHY there are no findings. Null on the other query shapes.",
				Computed:    true,
				Attributes:  dockerImageDetailAttributes(),
			},
		},
	}
}

// dockerImageDetailModel is the image row plus what only the single-image
// findings endpoint names: the hosts running it.
type dockerImageDetailModel struct {
	dockerImageModel
	RunningHosts          []dockerImageHostModel `tfsdk:"running_hosts"`
	RunningHostsTruncated types.Bool             `tfsdk:"running_hosts_truncated"`
}

type dockerImageHostModel struct {
	ID   types.String `tfsdk:"id"`
	Name types.String `tfsdk:"name"`
}

func dockerImageDetailAttributes() map[string]schema.Attribute {
	attrs := dockerImageAttributes()
	attrs["running_hosts"] = schema.ListNestedAttribute{
		Description: "The instances running a container off this image, named. **Capped**: an organization's base " +
			"image can run on every host in the fleet, so this can be a sample. `running_hosts_truncated` says when " +
			"it is, and `running_host_count` is always the true total.",
		Computed: true,
		NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "The instance (host) UUID.",
				Computed:    true,
			},
			"name": schema.StringAttribute{
				Description: "The instance's name.",
				Computed:    true,
			},
		}},
	}
	attrs["running_hosts_truncated"] = schema.BoolAttribute{
		Description: "True when `running_hosts` is a capped sample of a larger set. Read `running_host_count` for the " +
			"total.",
		Computed: true,
	}
	return attrs
}

func mapDockerImageDetail(img client.DockerImage) *dockerImageDetailModel {
	detail := &dockerImageDetailModel{
		dockerImageModel:      mapDockerImage(img),
		RunningHostsTruncated: optionalBool(img.RunningHostsTruncated),
	}
	// Absent stays null; an empty list from the API stays empty.
	if img.RunningHosts != nil {
		detail.RunningHosts = make([]dockerImageHostModel, len(img.RunningHosts))
		for i, h := range img.RunningHosts {
			detail.RunningHosts[i] = dockerImageHostModel{ID: types.StringValue(h.ID), Name: types.StringValue(h.Name)}
		}
	}
	return detail
}

func (d *vulnerabilitiesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configureClient(req, resp)
}

func (d *vulnerabilitiesDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var state vulnerabilitiesModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	opts := client.VulnerabilityListOptions{
		Patchable:       filterBool(state.Patchable),
		FixState:        filterString(state.FixState),
		PackageName:     filterString(state.PackageName),
		VulnerabilityID: filterString(state.VulnerabilityID),
		Ecosystem:       filterString(state.Ecosystem),
		Query:           filterString(state.Query),
		UpdatedSince:    filterString(state.UpdatedSince),
		Order:           filterString(state.Order),
		Direction:       filterString(state.Direction),
	}
	if !state.Severity.IsNull() && !state.Severity.IsUnknown() {
		resp.Diagnostics.Append(state.Severity.ElementsAs(ctx, &opts.Severity, false)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	var (
		list *client.VulnerabilityList
		err  error
	)
	switch {
	case !state.InstanceID.IsNull():
		list, err = d.client.ListInstanceVulnerabilities(ctx, state.InstanceID.ValueString(), opts)
	case !state.DockerImageID.IsNull():
		list, err = d.client.ListDockerImageVulnerabilities(ctx, state.DockerImageID.ValueString(), opts)
	default:
		list, err = d.client.ListVulnerabilities(ctx, opts)
	}
	if err != nil {
		addSecurityError(&resp.Diagnostics, "Error listing vulnerabilities", err)
		return
	}

	// A nil slice here is the API's refusal to answer for a subject nothing
	// ever scanned, and it has to stay nil: the framework renders it as a null
	// list, so `length(...)` fails the plan instead of reporting a clean
	// subject. An empty non-nil slice is a real all-clear and stays empty.
	if list.Vulnerabilities != nil {
		state.Vulnerabilities = make([]vulnerabilityModel, len(list.Vulnerabilities))
		for i, v := range list.Vulnerabilities {
			state.Vulnerabilities[i] = mapVulnerability(v)
		}
	} else {
		state.Vulnerabilities = nil
	}

	if list.Scan != nil {
		state.Scan = &vulnerabilityScan{
			OldestCheckedAt:       optionalString(list.Scan.OldestCheckedAt),
			InstancesNeverChecked: optionalInt64(list.Scan.InstancesNeverChecked),
			LastCheckedAt:         optionalString(list.Scan.LastCheckedAt),
			NeverChecked:          optionalBool(list.Scan.NeverChecked),
		}
	}
	if list.DockerImage != nil {
		state.DockerImage = mapDockerImageDetail(*list.DockerImage)
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func mapVulnerability(v client.Vulnerability) vulnerabilityModel {
	return vulnerabilityModel{
		ID:                   types.Int64Value(v.ID),
		HostID:               optionalString(v.HostID),
		HostName:             optionalString(v.HostName),
		Ecosystem:            optionalString(v.Ecosystem),
		DockerImageID:        optionalString(v.DockerImageID),
		ImageName:            optionalString(v.ImageName),
		PackageName:          types.StringValue(v.PackageName),
		InstalledVersion:     types.StringValue(v.InstalledVersion),
		VulnerabilityID:      types.StringValue(v.VulnerabilityID),
		CVEIDs:               stringList(v.CVEIDs),
		Summary:              optionalString(v.Summary),
		AdvisoryURL:          optionalString(v.AdvisoryURL),
		CVSSScore:            optionalFloat64(v.CVSSScore),
		Severity:             types.StringValue(v.Severity),
		Patchable:            types.BoolValue(v.Patchable),
		FixVersion:           optionalString(v.FixVersion),
		FixState:             types.StringValue(v.FixState),
		RequiresSubscription: types.BoolValue(v.RequiresSubscription),
		Vendor:               optionalString(v.Vendor),
		VendorNote:           optionalString(v.VendorNote),
		VendorReleaseEOL:     optionalBool(v.VendorReleaseEOL),
		DetectedAt:           optionalString(v.DetectedAt),
		UpdatedAt:            optionalString(v.UpdatedAt),
	}
}
