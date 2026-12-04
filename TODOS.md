# Terraform Provider TODOs

> API-parity work (the 2026-09 server catch-up) lives on GitHub — issues #5–#26,
> tracking in #27. Cross-cutting engineering debt is tracked in #29. This file
> keeps what neither of those owns.

## P0 — Must fix

### Unset semantics / nil vs empty
- `omitempty` + nil suppression means users can't reliably clear optional fields;
  reads normalize API null to `""` → plan drift
- The 2026-09 API made this contractual instead of incidental:
  - ~~Status page items~~: fixed in #29 and #12 — `UpdateStatusPageInput.Items` is
    `*[]StatusPageItemInput`, so a nil pointer omits the key while a pointer to an
    empty slice sends the explicit `[]` the API needs to empty a page; `Sections`
    follows the same shape. #12 added the per-item
    `display_label`/`description`/`section` as Optional+Computed attributes whose
    `,omitempty` tags leave a label curated in the dashboard alone
  - ~~`dns_expected_records`~~: fixed in #9 — the update input field is `*[]string`,
    so an explicit `[]` is sent and `mapToState` keeps the pinned empty list rather
    than flipping it to null. The pattern to copy for the rest
  - ~~Instance secrets: blank-means-keep + `_set` booleans~~: fixed in #7 — the last
    half of this item. The wire half was already the #31 tag convention (a write-only
    secret is `,omitempty`, so omission preserves — see the three SNMP credentials);
    #7 adds the ten `_set` booleans, following `fivenines_mqtt_broker` (#18). Beyond
    that pairing, `storedSecret` clears a credential from state when its `_set` reads
    false, so a secret the server no longer holds plans a re-send instead of reporting
    "No changes" forever — the reconciliation the `_set` contract exists for. The
    validators reject a blank (Rails `blank?` semantics, Unicode included), since
    blank-means-keep would otherwise record a credential the server discarded
- ~~Reads normalize API null to `""`~~: fixed in #29 — the nullable fields on
  `Instance`, `Task`, `Workflow`, `NetworkDevice` and `StatusPage` are pointers and
  map to `types.StringNull()`/`types.Int64Null()`. Attributes carrying a schema
  default keep the planned value on a null instead of wiping it, and `host_id` /
  `polling_host_id` / `snmp_username` follow the same no-`omitempty` convention #9
  established, so dropping them from a config clears them server-side
- ~~Protocol switches leave the old protocol's attributes stale~~: fixed in #9 — the
  seven protocol-scoped fields on `UpdateUptimeMonitorInput` lost `omitempty`, so a nil
  pointer marshals as JSON null and the server clears them. Residual: those attributes
  are Optional-only and cannot absorb a server-side null, so `protocolForbidden` rejects
  a leftover attribute at plan time rather than letting the apply fail with "Provider
  produced inconsistent result after apply". The create-side half of the asymmetry is
  still open under "Create and Update disagree about protocol-scoped fields" (P1)

## P1 — Should fix

### Acceptance tests (TF_ACC)
- Zero end-to-end coverage; unit fixtures encode API shapes and drift silently
  with the server
- Proof it matters: the pagination meta rename (#5) passed unit tests for months
  because the fixtures still spoke `count`/`total`/`offset`. #9 rewrote them, but
  nothing stops the next rename doing exactly the same thing
- The `UptimeMonitorStatus` payload shape landed in #9 unverified against a live
  API (no spec in-repo, no key in CI) — decoding is defensive, but only an
  acceptance test proves the field names
- The suite landed in #29: `internal/provider/*_test.go` drives full CRUD plus
  import for all six resources, and `.github/workflows/acceptance.yml` runs it
  nightly and on pushes to `main` (never on PRs — a fork must not see the key)
- ~~Residual: an organisation and its key as the `FIVENINES_API_KEY` secret~~:
  done in #74. The suite runs daily against a dedicated production organisation,
  fails closed on a missing key, reports a red run on `main` as an
  `acceptance-failure` issue, and `cmd/tf-acc-sweep` removes crashed runs'
  leftovers. CLAUDE.md, "Acceptance suite", has the operating notes

### Workflow: archived between plan and apply is reactivated
- Since #65, `Read` drops an archived workflow, so a refresh plans a fresh
  create. The window left is a workflow archived (deleted in the dashboard)
  after the plan and before its apply (`terraform plan -out`, or
  `-refresh=false`): `Update` PATCHes it and, under `active = true`,
  `reconcileActive` calls /activate, whose `Workflow#activate!` has no
  archived guard on the server, so the deleted alert runs again
- Fix: `reconcileActive` refuses a workflow whose status reads `archived`
  with an error asking for a new plan, with a plan test that archives the fake
  between plan and apply
- Found by: #65's /ship state-machines review, 2026-12-04

### Workflow: publishing activates a draft even under `active = false`
- POST /workflows/:id/publish runs `Workflows::Publisher` with its default
  `activate: true`, so a draft's first publish makes it evaluable at once.
  Since #74 the provider pauses it straight after, but a run that starts in
  that gap can still notify, and the server checks notification recipients as
  for an activation, so such a publish can 422 even under `active = false`
- Fix (server first): accept an `activate` parameter on the publish endpoint
  and forward it to the Publisher; the provider then publishes with
  `activate = active` and drops the pause
- Server issue: Five-Nines-io/fivenines_server#2786. The provider behaviour
  stays as it is until that ships
- `fivenines_alert` (#58) has the same gap: PUT /workflows/:id/alert activates
  a draft as POST /publish does, so its create publishes, then pauses under
  `active = false`. #2786's `activate` parameter is needed on the alert write
  too; then both resources write with `activate = active` and drop the pause
- Found by: #74's /ship state-machines review, 2026-12-03

### Uptime monitor update costs a round trip it cannot use
- `Update` re-GETs the monitor purely to harvest an ETag, discarding the body,
  while `Read` already receives that ETag from the same endpoint and discards it
- A plain config change is 3 round trips (refresh GET, ETag GET, PATCH); a
  pause-only change is 3 where a single POST /pause would do
- Because the GET and PATCH are microseconds apart, the If-Match window is
  effectively zero, so the precondition can almost never catch the concurrent
  modification it exists for
- Fix: persist the ETag from Read/Create in `resp.Private`, pass it straight to
  the PATCH, and keep the re-GET as the 412 recovery path only
- Found by: /ship performance specialist, 2026-09-01

### Create and Update disagree about protocol-scoped fields
- `UpdateUptimeMonitorInput` dropped `omitempty` on the seven protocol-scoped
  fields (#9) so they can be cleared; `CreateUptimeMonitorInput` still has it
- If the server DERIVES any of them on create (`content_type` from a POST body,
  `port` from a `https://host:8443/` URL) the value lands in state while the plan
  holds a known null — the same inconsistent-result error, on the first apply
- **Both named examples are disproven**, read out of the server 2026-09-04 rather
  than guessed at. `UptimeMonitor`'s entire write path is six callbacks
  (`normalize_expected_status_codes`, `normalize_dns_expected_records`,
  `stamp_dns_expected_records_provenance`, `truncate_last_error`,
  `reset_recovery_on_config_change`, `clear_body_unless_post`) plus the
  controller's `create`, and not one of them assigns `port` or `content_type`.
  The only create-side derivations are `probe_region_ids` (defaulted to every
  active region) and `confirmation_count` (clamped down to the region count),
  both Computed in the provider, so they absorb the server's value
- The failure mode is real but runs the OTHER way, and #9 fixed it:
  `clear_body_unless_post` NILS `custom_body` and `content_type` for any method
  but POST, so a config setting either beside the GET default planned a known
  value the apply dropped. `postOnly` in `ValidateConfig` now rejects that pair at
  plan time, the way `protocolForbidden` does for the protocol axis
- Residual: the create-side `omitempty` asymmetry is still there and is believed
  harmless (nothing derives those fields). The update side turned out NOT to be —
  see the next item, fixed in #9 — so do not close this one on "one live create"
  alone; the failing case was an update that removes an attribute
- Found by: /ship adversarial review, 2026-09-01

### ~~`nil` does not clear an array or hash key — strong params drops it~~
- Fixed in #9. `UpdateUptimeMonitorInput` now splits the protocol-scoped fields by
  type: the five SCALARS keep the no-`omitempty` convention (a nil pointer
  marshals as JSON null, and `NilClass` is a Rails permitted scalar, so the clear
  lands), while `dns_expected_records` and `custom_headers` regained `omitempty`
  and are ALWAYS assigned a real collection by `Update` — an empty one to clear
- Why the old shape was wrong: `monitor_params` permits those two as
  `dns_expected_records: []` and `custom_headers: {}`, and strong params'
  `hash_filter` skips a null on a collection key. The PATCH was accepted, the
  stored value survived, and the API kept echoing records the plan said were null
  → "Provider produced inconsistent result after apply". The server's swagger
  says it verbatim: "NOT nullable, which is the difference that matters on a
  PATCH; strong params drops an explicit null sent to an array key, so it is a
  silent no-op that leaves the stored expectation in place"
- The tag-policy test could not catch this — it classifies by JSON tag, and
  clear-with-empty-collection is the same tag shape as preserve-on-nil. It gained
  a `clearsEmpty` classification recording that, with the real assertion in
  `TestUptimeMonitorResource_Update` and `TestClient_UpdateUptimeMonitor_*`
- Found by: /ship red team, 2026-09-04

### `dns_expected_records` clears the probe's auto-seeded baseline
- Now that update sends `[]` rather than a null the server drops (fixed above), a
  dns monitor whose config omits `dns_expected_records` actively clears the pin
  on every apply — including the baseline `Uptime::ResultProcessorJob` auto-seeds
  after the monitor's first successful check. The seed is gated on
  `dns_record_events.none?`, so it is never written again
- It converges and is strictly better than the pre-fix behaviour (which failed the
  apply outright), and it is what Optional-only means in Terraform. But the
  operator sees a phantom "will be removed" diff once, and loses the auto-detect
- Option: make the attribute Optional+Computed, the shape `probe_region_ids` and
  `expected_status_codes` already use for server-derived values — an unset config
  would adopt the seed, with `[]` still meaning "clear". That trades away
  clear-on-remove, so it wants its own PR and its own drift tests
- Documented in the attribute description for now
- Found by: /ship api-contract + red team, 2026-09-04

### The ETag race is now destructive, not just loud
- The existing "Update costs a round trip it cannot use" item (above) notes the
  If-Match window is effectively zero. #9 changed what a lost update COSTS:
  before, a plan holding `custom_headers = null` sent a JSON null that strong
  params dropped, so a concurrent dashboard edit survived and the apply failed
  loudly with "inconsistent result after apply". Now the same race sends `{}`
  and deletes those headers silently
- If the deleted headers carried the monitored endpoint's Authorization value,
  the monitor starts getting 401s and pages as a false DOWN
- The fix is the one already written up above (persist the ETag from Read/Create
  in `resp.Private` and pass it to the PATCH), which gives the precondition a
  real window. This entry records why it matters more than it used to
- Found by: /ship adversarial review, 2026-09-04

### `postOnly` does not fire when either side is unknown at plan time
- `postOnlyAttributes` skips an unknown `http_method`, and `setAttributes` skips
  an unknown `custom_body` — correct for a plan-time rule (an unresolved
  reference may still be POST), but it means the guard is bypassed when either
  value comes from a reference. A known `custom_body` beside an `http_method`
  that resolves to GET during apply still produces "inconsistent result after
  apply", the error the rule exists to pre-empt
- Fix: repeat the check in Create/Update, after Terraform has resolved
  everything, so the failure is a named diagnostic instead of a generic one.
  Deliberately not done in #9: it duplicates the rule in a second place, and two
  copies of a cross-field rule drift
- Found by: /ship Codex adversarial pass, 2026-09-04

### ~~Sensitive attributes elsewhere still use value-echoing validators~~
- Fixed in #82. `instanceSecret()` refuses a blank with `notBlankValidator`
  (`internal/resources/validators.go`), built on `railsBlank`, the package's one
  blank check, and its diagnostic names the attribute, never the value. The
  `mongodb_*` settings use the same validator. The library validators still on
  Sensitive attributes print no value: `LengthAtLeast` / `LengthAtMost` report a
  length, and `custom_headers`' `KeysAre(RegexMatches(...))` echoes a header
  NAME, which is not the secret (the value is)
- Fixed in #89: `fivenines_mqtt_broker`'s `username` / `password` refused only
  `""` (`LengthAtLeast(1)`), while the server's `broker_params` drops any
  `blank?` credential, so one of only whitespace passed the plan and was
  discarded. Both now use `notBlankValidator` (`mqttCredentialNotBlank`)
- `stringvalidator.RegexMatches` (and every library string validator) formats its
  diagnostic through `validatordiag`, which appends `, got: <value>`. Terraform
  does NOT redact a Sensitive attribute inside a provider diagnostic, so any
  Sensitive attribute guarded by one can print a credential to stdout and CI logs
- #9 fixed the one live instance (`custom_headers`) with `NoControlCharacters`,
  which reports the offending character class and position and never the value
- Residual (until #82): `instanceSecret()` in `internal/resources/instance_resource.go`
  built all the Sensitive write-only instance credentials with `RegexMatches`. Not
  exploitable, since the pattern only rejected whitespace-only input, so the
  echoed value could never be a real secret, but tightening that pattern to a
  format check would have re-created the original bug
- Fix: a value-free `NotBlank()` in the `NoControlCharacters` style, applied to
  every Sensitive attribute in the provider
- The class is wider than Sensitive attributes: #66 fixed a diagnostic on the
  non-sensitive `fivenines_integration.name` that quoted the value, which leaked a
  webhook URL when the name was built from a sensitive variable. A diagnostic
  should name the problem, not the value, whichever attribute it guards
- Found by: /ship security specialist, 2026-09-04

### ~~`custom_body = ""` can never converge~~
- Fixed in #9. `mapToState` gained the `isKnownEmptyString` carve-out `keyword`
  already had, so a pinned empty string survives the round trip instead of
  flipping to null on the first apply
- Found by: /ship red team, 2026-09-04

### ~~A null element inside a string list applies a value the plan never promised~~
- Fixed in #9. `NoNullElements()` / `NoNullValues()` reject a null entry in
  `dns_expected_records` and `custom_headers` at plan time
- The framework's element validators all skip nulls by contract, so nothing else
  could catch it: a null passed every check and then marshalled as `""`, which the
  API stored and echoed back
- Extended in #97 to every list and set a resource's configuration can set
  (`NoNullEntries`): a null region id was sent as 0, a null target was dropped.
  `TestResourceSchemas_ConfigurableCollectionsRefuseANullElement` fails offline
  when a new one misses it. The data sources are still open: next entry
- Found by: /ship testing specialist, 2026-09-04

### Data sources accept a null element in their lists, and `fivenines_metric_query` sends one
- #97 refuses a null element at plan time in every resource list and set, not
  in the data sources. Two different failures remain there
- A null map VALUE in `fivenines_metric_query` `filters` / `exclude`
  (`filters = { device = null }`) is SENT: `labelFilters`
  (`internal/datasources/metrics.go`) decodes it with `ElementsAs` into
  `map[string][]string`, where a null list becomes a nil slice with no error,
  and `MetricsQuerySpec.Filters` marshals it as `"filters":{"device":null}`.
  Verified 2026-12-04 with the framework's own `ElementsAs`; what the API does
  with it is unchecked
- A null element inside a list fails in `Read` with the framework's "report
  this to the provider developer" conversion error, naming no attribute, and
  sends nothing: `hosts`, `monitors`, `tasks` (`fivenines_metric_query`,
  `fivenines_uptime`), `devices` (`fivenines_metric_query`), `monitors`
  (`fivenines_ssl_status`), `hosts` (`fivenines_cve_stats`) through
  `stringSlice`; `severity` (`fivenines_vulnerabilities`) through its own
  `ElementsAs`; a null inside a `filters` / `exclude` list value through
  `labelFilters`
- Fix: a `NoNullEntries` for the datasources package (the validators live in
  `internal/resources`, which the data sources do not import) on the lists, and
  for the two maps a `NoNullValues`-style validator plus a check for a null
  inside each list value; then extend the schema walk in
  `null_list_elements_test.go` to data sources
- Found by: #97's /ship red team and fix-check, 2026-12-04


### Index filters are trusted without verification
- The data source forwards `status`/`protocol`/`q`/`updated_since`/`order`/
  `direction` and consumes the result verbatim, and the result feeds `for_each`
- **The silent-superset premise this item was written on is false**, verified
  against the server while re-speccing #9. `Api::Concerns::Filtering` rejects any
  key outside the FilterSet with a 400 and the accepted list
  (`code: "unknown_parameter"`), and `IndexFilters::Since` 400s a `updated_since`
  it cannot parse rather than ignoring it. Both live in the shared filter
  machinery, so they hold for every index below, not just this one. A mistyped
  filter is a loud apply-time error, never "there are none"
- What is left is the narrower gap: an unrecognised value is a round trip and an
  opaque 400 where it could have been a plan-time message. `status` and
  `protocol` are present on every returned object, so the provider could also
  cheaply assert the server honoured the filters it did accept
- ~~The uptime monitors `order` is unenumerated~~: fixed in #9 — the server
  sortable set is `created_at`/`updated_at`/`name` (`IndexFilters::UPTIME_MONITORS`,
  and the swagger enum agrees), so it carries a `OneOf` like the rest. Its `q`
  description was wrong too: `Search.new("q", columns: %i[name])` matches the
  monitor NAME only, not the url or hostname the docs advertised
- `fivenines_host_groups` (#25) forwards `q`/`updated_since`/`order`/`direction`
  the same way. `order`/`direction` are enumerated so they are validated at plan
  time, but `q` and `updated_since` are not, and `name` is present on every
  returned group, so the same cheap server-honoured-it assertion is available
- `fivenines_incidents`, `fivenines_integrations` and `fivenines_workflow_runs`
  (#21) join the same pattern. Every enumerated argument (`status`, `type`,
  `order`, `direction`) is validated at plan time by a `OneOf` whose vocabulary is
  checked against the server enum, but `q`/`updated_since` are not, and neither is
  the incidents `from`/`to` active-window pair. The window was left to the API
  deliberately: `to` is exclusive and an inverted window is a 400, but parsing the
  timestamps client-side risks rejecting a format the server accepts, which turns a
  working config into a plan-time failure. `status` is present on every returned
  incident and run, so the server-honoured-it assertion is available there too
- `fivenines_tasks` (#8) joins on the same terms: `status`, `schedule_type`,
  `order` and `direction` carry `OneOf` validators built from `Task::STATUSES`,
  `Task::SCHEDULE_TYPES` and `IndexFilters::TASKS.sortable`, but `query` and
  `updated_since` are forwarded unchecked. `status` and `schedule_type` are on
  every returned task, so the server-honoured-it assertion is available here too
- The twenty collector inventories (#22) join it too, at twenty times the surface.
  Their enumerated arguments carry `OneOf` validators generated from the table, but
  `q`/`updated_since` do not, and neither does `instance_id` — a malformed UUID is a
  404 at apply rather than a plan-time error. The cheap assertion is available and
  unusually strong here: every row carries `host_id`, so the provider could check
  the rows it got back actually belong to the instance it asked about
- The #25 cluster and status data sources inherit it rather than repeat it: the
  three `fivenines_proxmox_cluster_*` inventories and
  `fivenines_organization_proxmox_guests` read the #22 collector filter tables
  verbatim, so `q`/`updated_since` arrive unvalidated for the same reason. The two
  cluster indexes and `fivenines_status_page_subscribers` do validate their
  enumerated arguments (`order`, `direction`, `status`) with `OneOf`, and their
  boolean filters (`stale`, `promoted`, `standalone`) cannot malform — but
  `q`/`updated_since` are unchecked there too, and `cluster_id` is a bare Required
  string, so a malformed uuid is an apply-time 404 rather than a plan-time error.
  That is the `instance_id` gap above, on four more data sources

### The list data sources have no result bound except `fivenines_tasks`
- `fivenines_tasks` (#8) took a `limit` argument after a /ship performance review
  measured the cost: an unbounded read is one request per 100 rows, the API
  throttles `/api/v1/*` at 20 requests per minute per IP
  (`config/initializers/rack_attack.rb`), and the client sleeps out the 60s
  `Retry-After` — so a single unfiltered refresh of a large organisation can spend
  the rate budget the rest of the apply needs. Data sources re-read on every plan,
  so this is per-plan, not per-apply
- `listAllPages` grew the `maxRows` parameter that makes this possible; the four
  other callers (ceph clusters, proxmox clusters, mongodb deployments, status page
  subscribers) pass 0
  and stay unbounded, as do `fivenines_uptime_monitors`, `fivenines_incidents`,
  `fivenines_integrations`, `fivenines_host_groups`, `fivenines_vulnerabilities`
  and the twenty collector inventories, which walk through `listRowPages`
- Fix: lift `limit` to every list data source, and give `listRowPages` the same
  `maxRows` parameter. Additive and non-breaking, so it can land in one pass
- Found by: /ship performance specialist, 2026-09-04

### Offset pagination: the DUPLICATE half is fixed, `listRowPages` still exposed
- The sibling of the skip below. The server pages with `ORDER BY <col>, id` +
  OFFSET and every list data source defaults to `created_at desc`, so a row
  INSERTED between two page requests pushes the last row of page N onto page N+1
  and is returned twice. A duplicate is worse in a data source than in a resource
  Read: it is invisible in a `count`, and `{ for t in data.fivenines_tasks.x.tasks
  : t.id => t }` — the idiomatic way to consume a list — fails the plan outright
  with "Duplicate object key", on every plan, nondeterministically
- ~~Fixed in #8 for `listAllPages`~~: rows implementing the new `rowIdentifier`
  interface are de-duplicated as they arrive, before the row cap, so a repeat does
  not consume a slot the caller asked for. Covers tasks, ceph clusters, proxmox
  clusters and status page subscribers
- **Residual:** `listRowPages` (the twenty collector inventories and the three
  Proxmox child routes) has no equivalent — its rows are `map[string]any` with no
  guaranteed id column, so it needs a per-collector key rather than an interface
- The DELETE half below is untouched and unfixable by de-duplication: a row
  removed mid-walk shifts the window and is never served at all. That needs cursor
  pagination server-side
- Found by: /ship performance specialist + both adversarial passes, 2026-09-04

### A bounded walk cannot tell a short read from a complete one
- `listAllPages` truncates to the row cap and returns. If the server serves an
  EMPTY middle page — which `morePages` tolerates by design, trusting a recognised
  `meta` — the walk skips that page's rows silently. Unbounded, the shortfall at
  least disagrees with `meta.total_count`; bounded, the caller asked for N and got
  N, so nothing looks wrong at all
- The `limit` path (#8) converts an already-silent gap into an undetectable one
- Fix: compare `len(all)` against `meta.total_count` before returning a truncated
  slice, and surface a diagnostic on a mismatch
- Found by: /ship Claude adversarial pass, 2026-09-04

### `limit` bounds rows, not response bytes
- The walker decodes the whole `rows` array the server sends before applying the
  cap, so a server that ignores `per_page` and answers with a million rows is
  still fully transferred and allocated. `limit = 1` does not protect against it
- Low priority: the server is the practitioner's own API and the failure needs a
  server-side regression, but the cap reads like a resource bound and is not one
- Fix: an `io.LimitedReader` on the response body, or decode rows incrementally
- Found by: /ship Codex adversarial pass, 2026-09-04

### The optional* mapping helpers are forked across two packages
- `optionalString`, `optionalInt64`, `optionalFloat64`, `optionalBool` and now
  `optionalNonEmptyString` (#8) exist twice: `internal/resources/mapping.go` and
  `internal/datasources/helpers.go`. The copies have already diverged — `mapping.go`
  grew `optionalNonEmptyStringOrKeep` with no datasources counterpart
- A rule stated in two places drifts, and these encode the provider's null-vs-empty
  contract, which is the thing #29 spent a release stabilising
- Fix: one shared package both import. Mechanical, no behaviour change
- Found by: /ship maintainability specialist, 2026-09-04

### `q` is spelled two ways in the published schema
- `query` in `fivenines_uptime_monitors`, `fivenines_host_groups`,
  `fivenines_services`, `fivenines_ceph_clusters`, `fivenines_proxmox_clusters`,
  `fivenines_mongodb_deployments`, `fivenines_status_page_subscribers` and
  `fivenines_tasks`; bare `q` in
  `fivenines_incidents`, `fivenines_integrations`,
  `fivenines_organization_docker_images` and `fivenines_vulnerabilities`
- Both spellings are published contract now, so neither side can simply be renamed.
  A practitioner who writes `q = "backup"` against `fivenines_tasks` gets "An
  argument named \"q\" is not expected here" with no hint the same filter exists
  under another name
- The `order`/`direction`/`updated_since` attribute bodies are likewise copy-pasted
  into eleven data sources and the PROSE has already drifted, which is visible to
  practitioners in the generated docs (`fivenines_uptime_monitors` omits the
  defaults that `fivenines_incidents` documents)
- Fix: accept `query` as an alias on the four `q` data sources, keeping `q` working;
  and extract `orderAttribute`/`directionAttribute`/`updatedSinceAttribute`
  constructors next to `configureClient` so the prose has one source
- Found by: /ship api-contract and maintainability specialists, 2026-09-04

### Task client code sits in client.go, not a topic file
- `clusters.go`, `status_page_subscribers.go` and `security.go` each self-contain
  their perPage const, options struct, `query()` and List function. Tasks are split
  across the 3000-line `client.go` and `models.go`, which is what let two doc
  comments about the same endpoint's blank-value handling contradict each other
  until a review caught it (#8)
- Fix: move `Task`, `TaskListOptions`, `taskPerPage`, `query()` and the task CRUD
  into `internal/client/tasks.go`. Pure code motion
- Found by: /ship maintainability specialist, 2026-09-04

### The same non-empty-query loop is copied ten times in internal/client
- `for key, value := range map[string]string{...} { if value != "" { q.Set(...) } }`
  appears in `status_page_subscribers.go`, twice in `clusters.go`, and seven times
  in `client.go` (including `TaskListOptions.query()` from #8)
- Fix: one `nonEmptyQuery(map[string]string) url.Values` beside `morePages`; each
  `query()` keeps only its typed extras (the `*bool` promoted/standalone/stale flags)
- Found by: /ship maintainability and simplification specialists, 2026-09-04

### monitors is an ordered List with a server-defined default order
- `order`/`direction` are optional, so default ordering is whatever the API
  returns. A server-side reordering shifts every index, causing spurious diffs in
  anything indexing positionally and unstable keys in an index-keyed `for_each`
- `fivenines_host_groups.host_groups` (#25) and `fivenines_services.services`
  (#63) have the same shape. Since the server's #2723 (2026-12-02) their default
  order is the name (case-insensitive, then id), no longer `position`, so a
  rename now moves a row, and a create or delete shifts every index below it
- `fivenines_tasks.tasks` (#8) shares the shape, defaulting to the API's
  `created_at desc`. That default is at least stable — unlike `position`, nothing
  renumbers `created_at` — so the exposure is the ordinary one: a task created or
  deleted shifts every index below it
- The twenty collector inventories (#22) share the shape and deliberately do NOT
  expose `order`/`direction`, so their order is entirely the server's default. The
  rows are agent-reported state rather than configuration, so `for_each` over them
  is already the wrong tool — but nothing in the schema says so
- Everything #25 added is a `ListNestedAttribute` too. `fivenines_ceph_clusters`,
  `fivenines_proxmox_clusters` and `fivenines_status_page_subscribers` at least
  expose `order`/`direction`; the three `fivenines_proxmox_cluster_*` inventories,
  `fivenines_organization_proxmox_guests` and the nested `reporters` blocks do not,
  so their order is entirely the server's default — the #22 shape again
- Fix: a Set, or make `order` mandatory

### Offset pagination skips a row when an earlier one is deleted mid-walk
- Every index walk (13 of them since #22 added `ListInventory`, the shared walk
  behind all twenty collector inventories, including the two that back a resource
  Read: `walkAPITokens` and `walkEnrollmentTokens`; #25 routed five more through
  the shared `listRowPages`/`listAllPages` pair, and re-flagged this) pages by
  `page`/`per_page`. Deleting
  a row sorted BEFORE the one being sought, between two page requests, re-slices
  the remaining rows and shifts the boundary row onto a page already read — so it
  is never served
- Confirmed empirically, 2026-09-02: page 1 = [1,2] of 4, row 1 deleted, page 2
  serves [4,5]. Row 3 exists and `GetEnrollmentToken(3)` reports 404
- Consequence for the two token resources specifically: a false 404 removes the
  resource from state, and the next apply mints a replacement while the ORIGINAL
  token stays live — a working credential Terraform no longer tracks
- `direction=asc` on the enrollment token walk (#17) closes the INSERTION half of
  this (a row created mid-walk is appended, not shifted) but not the deletion half
- Needs >100 rows of that type before any of it is reachable, since `per_page` is
  already at the API maximum
- No clean fix available client-side: the API has no cursor parameter and does not
  expose `id` as a sortable column, so keyset pagination cannot be expressed. A
  server-side cursor is the real fix. A cheaper partial one is to confirm a
  synthetic 404 with a second walk before removing a resource from state
- Found by: /ship adversarial review (Codex), 2026-09-02

### A malformed 200 envelope reads as an authoritative empty list
- Both shared walkers treat a MISSING or `null` rows key as zero rows, and a
  missing `meta` as the zero value: `listRowPages` and `listAllPages`
  (`internal/client/inventory.go`) decode `envelope[key]` only `if ok`, so an
  HTTP 200 carrying `null`, `{}`, `{"error":"temporarily unavailable"}`, or an
  envelope whose key the server renamed, terminates successfully with `[]`
- Every typed list walk has the same shape, so this is client-wide rather than a
  #25 regression. The consequence is worst on the data sources a practitioner
  feeds into `for_each`: an API or proxy failure presents as "everything was
  deleted" rather than as an error
- It is the same failure CLASS as the pagination-meta rename recorded above —
  an envelope the client no longer recognises decoding to a confident zero —
  which is why `morePages` already refuses to trust an unrecognised meta. The
  rows key has no equivalent guard
- Fix: require the expected collection key to be present AND a non-null array
  before accepting a page, and treat its absence as a decode error rather than
  as an empty page. `#25` deliberately left this alone: the guard belongs to
  every walk in the client, not to one feature branch, and changing termination
  semantics under 13 existing indexes deserves its own diff
- Found by: /ship adversarial review (Codex), 2026-09-03

### morePages trusts that the server honours `page`
- The unreadable-envelope fallback walks until an empty page. If an index ever
  returns no recognised meta AND ignores `page` — the shape `ListIntegrations`
  had at this same API until 2026-09-01 — the loop runs to `maxListPages` (1000)
  and appends the same rows 1000 times before erroring
- #16 makes this worth more than it was: `GetAPIToken` is the provider's first
  walk that runs per managed resource per refresh rather than once per data
  source read, so the cost multiplies by the number of tokens in the
  configuration. Its early exit caps the common case at one page, but only when
  the token is found
- Fix: a repeated-page guard in `morePages` (remember the first row of the
  previous page, stop when it repeats). Cheap, and it belongs in the shared
  helper rather than in one caller
- Found by: /ship performance specialist, 2026-09-02

### Member and invitation Read each walk the whole roster

- The organization API exposes no per-member and no per-invitation GET and no
  `id`/`email` filter on either index, so `organizationMemberResource.Read`
  resolves one membership by walking the entire paginated roster. With M managed
  members in an organization of N that is M x ceil(N/100) GETs per refresh: 900
  requests for 300 managed members in a 300-person organization
- Invitations pay it too — a pending one walks the invitation list, and one that
  is neither pending nor recorded accepted walks the roster as well
- Mitigated so far: an invitation recorded `accepted` is terminal and costs zero
  requests (#20), and `morePages` keeps `per_page` at the API maximum of 100
- Amplifier: `doRequest` retries a 429 five times with 2/4/8/16/32s backoff, so a
  rate-limited plan pays up to 62s per throttled request on top
- Fix options, cheapest first: (a) surface the documented `q`/`role` index filters
  on `ListOrganizationMembers` so a single-address lookup is one request, (b) a
  TTL'd roster memo on the shared `*client.Client`, invalidated on member writes —
  note the staleness risk, since a stale roster reads as drift, (c) a server-side
  per-member GET. (a) is the real fix and needs no new state
- Found by: /ship review army (performance) + Codex adversarial, 2026-09-02

### The dry-run pre-flight cannot verify the server honoured it

- `fivenines_organization_member` sends a real `DELETE`/`PATCH` during
  `terraform plan` and relies on `X-Dry-Run: true` making it non-destructive.
  `DeleteOrganizationMember` accepts a bare 204, and a 204 carries no channel
  through which the server can say "this was rolled back"
- So anything that drops the header turns `terraform plan` into a live
  offboarding: a proxy or WAF that strips unknown `X-` request headers, an API
  gateway that normalizes them, a `base_url` pointed at a shim, or a server
  predating dry-run support. `sanitizeETag` exists precisely because a reverse
  proxy rewrites headers on this API, so header-mangling intermediaries are
  demonstrably in the request path
- Also unverified: whether member deletion's side effects (offboarding email,
  webhook, audit entry) are genuinely inside the rolled-back transaction. The
  contract already concedes this class for invitations — "an email cannot be
  rolled back" — but says nothing about member removal
- Fix needs the server: echo `X-Dry-Run` on the response (or a `dry_run: true`
  body field) so the client can fail CLOSED when it is absent. Client-side
  alternative if that never lands: pre-flight the removal with a dry-run PATCH
  setting the member's CURRENT role, which exercises the same self/owner/scope
  refusals and is a harmless no-op even if the header is ignored
- `skip_plan_validation` (or `FIVENINES_SKIP_PLAN_VALIDATION`) turns the
  pre-flight off entirely for anyone who cannot accept the risk
- Found by: /ship adversarial review (Claude + Codex), 2026-09-02

### ImportState duplicates the same int64 parse seven times
- `host_group`, `status_page`, `workflow`, `api_token`, `dashboard`,
  `enrollment_token` and now `organization_invitation` each carry the same
  seven-line `strconv.ParseInt` + `SetAttribute` block
- Three of the names this entry used to carry are not copies at all:
  `network_device` and `task` use `resource.ImportStatePassthroughID`, and
  `maintenance_window` already routes through `parseCompositeInt64ID`. Checked
  against the code — do not "fix" those three
- `organization_member` (#20) is a near miss rather than a copy: it runs the same
  parse first and falls back to resolving the address off the roster, so the
  helper has to be callable as "parse, or tell me it was not a number"
- `enrollment_token` appends a warning diagnostic after the parse (an imported
  token has no value and never will), so the helper needs to return control rather
  than own the whole function body
- Fix: `importInt64ID(ctx, req, resp)` in `internal/resources/mapping.go`, where
  the other shared mapping helpers live. ~40 lines repo-wide
- Found by: /ship simplification specialist, 2026-09-02

### Unbounded rate-limit backoff
- `doRequest` derives the 429 wait from `X-RateLimit-Reset` via `time.Until` with
  a floor but no ceiling, so a skewed reset header parks a plan indefinitely
- `maxListPages` (1000) x `per_page` (100) also means up to 100k structs and 1000
  sequential 30s requests before the ceiling reports anything
- Fix: cap the backoff, and bound total records rather than pages

### Unit tests cannot see Terraform's plan validation
- Driving `Create`/`Update` directly, the way every `internal/resources/*_test.go`
  does, skips the step where Terraform compares the planned object to the
  configuration. A provider can be structurally unable to produce a valid plan
  while that entire suite stays green
- Proof: #13 shipped a plan modifier that set `position` to unknown whenever it
  changed. Every unit test passed. Real Terraform rejected it for every
  practitioner who configured a position, before the API was called at all —
  `planned value cty.UnknownVal(cty.Number) does not match config value
  cty.NumberIntVal(5)`. A provider may not plan unknown over a known config value,
  even for Optional+Computed
- #13 added `internal/provider/host_group_plan_test.go`: real Terraform against an
  httptest server, so it needs no organisation and no key and runs in `make test`
  wherever the terraform binary is
- #18 added the MQTT pair, and #16 added `api_token_plan_test.go` (17 cases) and
  extracted the harness the three had copied byte-for-byte into
  `internal/provider/plan_test_harness_test.go`. The remaining resources have no
  equivalent — their plan-time behaviour is only covered by the TF_ACC suite,
  which needs a live organisation (it runs daily in CI since #74, but not on PRs)
- #8 added `internal/provider/task_plan_test.go`, which pins the in-place
  `schedule_type` switch to `plancheck.ResourceActionUpdate` — a `RequiresReplace`
  reintroduced on that attribute would keep every unit test green while silently
  reissuing the ping key of every task a practitioner moves between cron and
  interval
- Fix: extend the hermetic pattern to the resources whose plan behaviour is still
  non-trivial and uncovered — uptime monitor (`protocolForbidden`), status page
  (items/sections semantics)
- Found by: /ship Codex structured review, 2026-09-02

### Required name attributes are overwritten from the API response
- `mapXToState` writes the API's `name` into state for instances, tasks, network
  devices, status pages, host groups and enrollment tokens, but `name` is
  `Required` (not Computed) on all of them, so Terraform pins the applied value
  to the exact config string
- If the API ever normalises a name — trims it, folds case, collapses whitespace —
  the apply aborts with "Provider produced inconsistent result after apply", and
  on a create the resource exists server-side against a failed apply
- Unverified either way: no evidence the API normalises today. Host groups make it
  more likely to matter, since their names are documented unique per organisation
  *case-insensitively*, which is the kind of constraint normalisation usually
  accompanies
- Enrollment tokens (#17) raise the stakes rather than the likelihood: `name` is
  `RequiresReplace` there, so a normalisation would not merely fail one apply — it
  would make every subsequent refresh propose replacing every token, revoking live
  fleet credentials and minting values nothing has deployed
- Fix, if confirmed: keep the planned name rather than the response value, the way
  #13 keeps the planned position
- Found by: /ship adversarial review, 2026-09-02

### The ETag retry loop retries instantly, three times, with no backoff
- Every resource does GET(ETag) then PATCH(If-Match), retrying a 412 immediately
  up to three times. All three attempts land inside the same contention window
  that caused the first failure
- Host groups make this sharper than the rest: any group's move renumbers every
  other group, so at parallelism 10 one group's PATCH invalidates the ETag a
  sibling just fetched. #13 added a 412-specific diagnostic telling the user to
  re-run, but the retries themselves are still unjittered
- Fix: jittered backoff and a higher attempt count, applied across all resources
  rather than one — this is the same call site copy-pasted eight times since #20
  added `organizationResource.updateName`, which follows the existing shape
  deliberately rather than fixing it in one place only
- Found by: /ship adversarial review, 2026-09-02

### sanitizeETag only understands nginx, and a stripped ETag silently disables If-Match
- `sanitizeETag` rewrites nginx's `-gzip` suffix and nothing else. A CDN that
  rewrites a strong ETag to `W/"..."` produces an If-Match that can never match
  under strong comparison: permanent 412, three wasted round trips, dead apply
- Worse, a proxy that drops `ETag` entirely leaves `etag == ""`, and every
  `Update*` skips the `If-Match` header when the ETag is empty — the write goes
  through unconditionally, with no warning, and the optimistic concurrency the
  whole retry loop exists to provide is silently gone
- Fix: treat a missing ETag as a condition worth surfacing rather than a reason to
  drop the precondition, and decide explicitly what a weak ETag should do
- Found by: /ship adversarial review, 2026-09-02

### API tokens are visible only to the user who minted them
- `GET /api/v1/api_tokens` is scoped to the calling user, and there is no show
  endpoint, so `fivenines_api_token` cannot distinguish "not mine" from "deleted"
- Rotating `FIVENINES_API_KEY` to a DIFFERENT user's token makes the next plan
  propose recreating every token in the configuration, while the originals stay
  live and unmanaged. Documented on the resource; there is nothing the provider
  can do about it from here
- Fix would have to be server-side: an org-scoped read, or a show endpoint that
  404s honestly
- Found by: /ship API contract specialist, 2026-09-02

### Dashboard sections write last-writer-wins, unlike every other resource

- Every other resource does GET(ETag) then PATCH(If-Match). Sections cannot: the
  API publishes no `GET /dashboards/{id}/sections/{id}`, so a section's ETag only
  ever comes back in the response to a PATCH that already happened. There is
  nothing to pass to `If-Match` on the first write of a plan
- `UpdateDashboardSection` therefore takes no etag argument at all — deliberately,
  because a parameter that is always `""` reads like an oversight. The cost is
  real: two concurrent renames, or a rename racing the resequencing that any
  sibling's `position` write triggers, and the later one wins silently. `Read`
  has the same hole, since it reconstructs the section from the dashboard
  definition rather than from a section endpoint
- This is the ONE resource in the provider whose concurrency semantics differ, so
  it is worth naming rather than burying
- Fix: carry the ETag from the previous PATCH response in private state, so the
  second and later writes of a session are protected even though the first cannot
  be — or ask the server for a section `GET`, which fixes it properly and also
  removes the whole-dashboard fetch `Read` currently pays for
- Found by: /ship, 2026-09-02

### Dashboard clone is an action with no Terraform surface

- `POST /dashboards/{id}/clone` is an action, not a resource, so #19 exposes
  it nowhere
- Share is resolved: `fivenines_dashboard_share` (#69) publishes and revokes the
  link, with `share_url` Sensitive; `shared` and `share_url` on
  `fivenines_dashboard` stay Computed, so sharing from the UI plans nothing
- Found by: /ship, 2026-09-02

## P2 — Nice to have

### Delete timeout is not operator-tunable
- `AsyncDeletionTimeout` (client.go) is a compile-time 5 minutes, passed straight
  through from instance and network device Delete. A backend slower than that
  fails `terraform destroy` where the old fire-and-forget delete succeeded, and
  there is no way to raise it
- Fix: a per-resource `timeouts { delete = "..." }` block via
  terraform-plugin-framework-timeouts, defaulting to the current 5 minutes
- Found by: /ship performance specialist, 2026-09-02

### The struct-tag policy table only guards structs someone remembered to list
- `TestUpdateInputTagsMatchTheirPolicy` is the guard that makes a `json` tag's
  clear-vs-preserve choice fail loudly, but its `specs` slice is a hand-written
  list of input types. A brand new `Create*Input`/`Update*Input` is not unclassified
  — it is invisible: the test never reflects over it, so it passes while the new
  struct has no policy at all
- Both maintenance window inputs escaped it that way in #14 until they were added
  by hand; `CreateIntegrationInput` escaped it the same way in #15 — the suite
  stayed green with the struct entirely unclassified, and it was added by hand
  again. #13 then made it three for three: `CreateHostGroupInput` and
  `UpdateHostGroupInput` were both invisible to the guard, and the whole suite was
  green with neither classified. Predicting the next one will escape is no longer
  a prediction
- Go cannot enumerate a package's types at runtime, so the fix is either a
  registry the inputs register into, or a small `go vet`-style check that greps
  `internal/client/models.go` for `Input struct` and fails on any name absent from
  the table
- Found by: /ship, 2026-09-02

### SNMP credentials can never be cleared
- `snmp_community` / `snmp_auth_password` / `snmp_priv_password` keep `omitempty`
  because the API treats blank as "keep", so no config the provider can produce
  clears a stored credential: removing the attribute, switching `snmp_version`,
  and importing all omit the key
- A rotated-out password stays live server-side and `terraform plan` shows nothing
- Fix: confirm whether an explicit null clears one. If it does, drive the
  omit/null choice off plan-vs-state rather than a fixed struct tag; if it cannot,
  document that replacing the device is the only revocation path
- Found by: /ship security specialist, 2026-09-02

### Acceptance workflow goes green while running zero tests
- `.github/workflows/acceptance.yml` skips the run step when `FIVENINES_API_KEY`
  is unset and the job still succeeds, so a permanently unconfigured nightly is
  indistinguishable from a passing one
- Fix: fail (or `::warning::`) on the `schedule` trigger, and record the number of
  tests actually executed in `$GITHUB_STEP_SUMMARY`
- Found by: /ship testing specialist, 2026-09-02

### CI actions are pinned to mutable tags
- `acceptance.yml` is the first workflow handed a live API key with create/destroy
  rights, and pins `actions/checkout@v4`, `actions/setup-go@v5`,
  `hashicorp/setup-terraform@v3` — `setup-terraform` installs the very binary that
  later runs with the key in its environment
- Fix: pin all `uses:` refs to full commit SHAs (repo-wide, not just this file) and
  add Dependabot's `github-actions` ecosystem
- Found by: /ship security specialist, 2026-09-02

### Network device import leaves defaulted attributes null if the API omits them
- `mapNetworkDeviceToState` uses `stringOrKeep` for the defaulted SNMP attributes,
  but import starts from an empty model (`ImportStatePassthroughID` sets only
  `id`), so there is nothing to keep and they fall back to whatever the API sends
- Harmless while the API returns them, and
  `TestMapNetworkDeviceToState_ImportStartsFromEmptyState` pins that assumption
- `snmp_version` is now Optional+Computed rather than Required (#11), so it is the
  one attribute here with no schema default to fall back to. `stringOrKeep`
  collapses an unknown plan value to null rather than echoing the unknown back,
  which is what an unconfigured create would otherwise fail on
- Only an acceptance run against a real v2c device settles it; if it fails, either
  add them to `ImportStateVerifyIgnore` or fall back to the schema default
- Found by: /ship testing specialist + red team, 2026-09-02

### Unescaped resource ids in request paths
- #9 applied `url.PathEscape` across the uptime monitor endpoints; instances,
  tasks, workflows, network devices and status pages still concatenate the raw id
- Ids normally come from state, but `terraform import <addr> '<arbitrary>'` feeds
  the CLI argument straight into the path — `mon-1?foo=bar` becomes a query, and
  `a/../../b` traverses
- Fix: a shared `resourcePath(base, id, suffix...)` helper so the escaping cannot
  drift per-resource again

### The list data sources have no limit — superseded, see P1
- **Superseded by "The list data sources have no result bound except
  `fivenines_tasks`" (P1).** #8 built the mechanism this entry asks for:
  `listAllPages` takes a `maxRows` cap, shrinks `per_page` to `min(100, limit)` and
  stops at `len(all) >= limit`, which is the Fix below. `fivenines_tasks` is the
  only caller that passes one, so every data source enumerated here is still
  unbounded and `listRowPages` still has no equivalent. Kept for that enumeration,
  which the P1 entry does not repeat
- `fivenines_uptime_monitors` exposes `order`/`direction` but no `limit`/`per_page`,
  and the client always walks to the last page. "The 5 most recently updated
  monitors" still pulls every monitor in the org on every plan and refresh
- `fivenines_host_groups` (#25) is the same, though it costs less: a host group
  list is small and its `q` filter narrows server-side before the walk
- `fivenines_incidents` and `fivenines_workflow_runs` (#21) are the worst case:
  both back unbounded, append-only histories, so "the last 10 failed runs" walks
  every run the workflow has ever had on every plan. Their server-side filters
  narrow the walk but do not bound it
- The five index walks #25 added inherit it by construction, since `listAllPages`
  and `listRowPages` walk to the last page: `fivenines_ceph_clusters`,
  `fivenines_proxmox_clusters`, the three `fivenines_proxmox_cluster_*` child
  inventories (one call site), `fivenines_organization_proxmox_guests` and
  `fivenines_status_page_subscribers`. `fivenines_organization_proxmox_guests` is
  the one that matters: it scales with the whole fleet rather than with one
  cluster, so "the 10 most recently updated guests" walks every guest in the
  organization on every plan. Its `proxmox_cluster_id` filter narrows the walk
  server-side, exactly as the #21 filters do, but does not bound it either
- Fix: optional `limit`, threaded into the ListXOptions struct, stopping the walk
  once `len(all) >= limit` and sizing per_page as `min(100, limit)`

### ~~dns monitors may also require hostname~~
- Fixed in #9. `protocolRequirements` maps dns to `{hostname, dns_record_type}`,
  confirmed against the server rather than guessed: `validates :hostname,
  presence: true, if: :dns?` runs on every dns write, so omitting it only moved
  the failure from plan time to a 422 on apply. The open question about `url`
  resolved the same way — dns validates `hostname`, never `url`

## Recently closed

- **JSON `execution_graph` canonicalization** — fixed in #29. `execution_graph_json`
  is a `jsontypes.Normalized` and the "did the graph change?" check in Update goes
  through semantic comparison instead of a byte compare, so reformatting the graph
  no longer publishes a new workflow version. Note what this does NOT do yet: the
  attribute is Optional-only and the framework does not apply semantic equality
  during PlanResourceChange, so a reformat still shows an in-place update in the
  plan. That goes away when #10 makes Read populate the graph and the attribute
  becomes Optional+Computed — which is why this had to land first

- **Async 202 deletes dropped state early** — fixed in #29. `DeleteInstance` and
  `DeleteNetworkDevice` report whether the API took the async path, and the resources
  poll `GET` until it 404s (backing off, five minute cap, cancellation propagating)
  before releasing state. Destroying a host and recreating it under the same name in
  one apply used to race the backend

- **ping_key security model** — decided in #29: it stays in state, documented rather
  than engineered away. It is a Computed value, and Terraform's write-only arguments
  cover practitioner-supplied values, not server-generated ones; an ephemeral value
  could not back a usable `ping_url` either. The blast radius is one task's heartbeat
  — no read access, no configuration change. `ping_url` embeds the key verbatim and is
  now `Sensitive` too, and README gained a "Secrets in state" section

- **`description = ""` was impossible to set on a workflow** (the create half of
  #6) — fixed in #48. `CreateWorkflowInput.Description` was the last create-side
  `description` still a plain `string` with `,omitempty`, so the empty string was
  dropped from the POST body, the nullable column stored NULL, and the read
  answered null against a config that said `""`. Every such apply aborted with
  "Provider produced inconsistent result after apply". `CreateStatusPageInput`
  had the identical bug and was pointerised for it; this was the one left behind.
  The field is now `*string`, the call site is the uniform `stringPtr(plan.X)`,
  and the guard table reclassifies it `dropsZero` → `preserves`. Covered by plan
  tests on both the create and the update path — the whole unit suite stayed
  green with `workflowUpdateInput`'s description mutated to nil, because a
  direct-call test never runs Terraform's consistency check.
  Found by: /ship rebase onto v0.21.0, 2026-09-02

- **Pagination truncated every list at 100** (most of #5) — fixed in #9.
  `PaginationMeta` now decodes the real envelope (`current_page` / `total_pages` /
  `total_count` / `per_page`); all 8 list loops route through one `morePages`
  helper that trusts the counters only when `total_pages > 0` and otherwise walks
  until an empty page, so an unreadable envelope over-fetches by one page instead
  of silently dropping rows. Fixtures were rewritten to the real shape — the old
  ones encoded the old envelope, which is how this stayed green for months.
  ~~Still open in #5: `ListIntegrations` is a single un-paginated GET~~ — fixed in
  #15, which routes it through the same `morePages` helper. The index went
  25-per-page on 2026-09-01, so `fivenines_integrations` had been silently
  returning at most 25 channels; it arrived as a separate bug because this was
  the one loop with no meta to misread.
  Found by: Codex structured review + /ship red team, 2026-09-01

- **Uptime monitor pause/resume discards the API response** — fixed in #9.
  `PauseUptimeMonitor`/`ResumeUptimeMonitor` now return `(*UptimeMonitor, error)`
  and the resource assigns the response instead of hand-patching `Status` to a
  value (`"active"`) that isn't in the API's enum
- **Cross-field validation** — tasks in #8 (`ValidateConfig` enforces cron ⇒
  `schedule`, interval ⇒ `interval_seconds`), uptime monitors in #9
  (`ValidateConfig` + the `protocolRequirements` table: https ⇒ `url`, tcp ⇒
  `hostname`+`port`, icmp ⇒ `hostname`, dns ⇒ `hostname`+`dns_record_type`, plus
  the `postOnly` rule on the second axis: `custom_body`/`content_type` ⇒
  `http_method = "POST"`), status pages in
  #12 (`ValidateConfig` enforces items[].section ⇒ declared in `sections`), and
  integrations in #15 (`ValidateConfig` + the `integrationRules` table: webhook ⇒
  `url`, pagerduty ⇒ `name`+`routing_key`, pushover ⇒ `name`+`user_key`+
  `app_token`, plus a rejection for the five types the API cannot create at all).
  It matters more here than elsewhere: an apply that reached the API for a
  `pagerduty` channel would already have fired a live test alert before failing
