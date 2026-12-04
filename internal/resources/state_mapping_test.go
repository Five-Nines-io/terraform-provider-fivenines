package resources

import (
	"testing"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// --- mapNetworkDeviceToState ---

func TestMapNetworkDeviceToState_NullsFromTheAPI(t *testing.T) {
	// A v2c device leaves every SNMPv3 field null, and reports nothing about
	// itself until the first successful poll.
	device := &client.NetworkDevice{
		ID:        "dev-uuid",
		Name:      "core-sw",
		IPAddress: "192.0.2.1",
		CreatedAt: "2026-01-01T00:00:00Z",
		UpdatedAt: "2026-01-01T00:00:00Z",
	}

	// The plan carries the schema defaults; a null from the API must not wipe them.
	state := &networkDeviceModel{
		DeviceType:        types.StringValue("other"),
		SNMPVersion:       types.StringValue("v2c"),
		SNMPSecurityLevel: types.StringValue("no_auth_no_priv"),
		SNMPAuthProtocol:  types.StringValue("md5"),
		SNMPPrivProtocol:  types.StringValue("des"),
	}
	mapNetworkDeviceToState(device, state)

	for name, got := range map[string]types.String{
		"device_type":         state.DeviceType,
		"snmp_version":        state.SNMPVersion,
		"snmp_security_level": state.SNMPSecurityLevel,
		"snmp_auth_protocol":  state.SNMPAuthProtocol,
		"snmp_priv_protocol":  state.SNMPPrivProtocol,
	} {
		if got.IsNull() {
			t.Errorf("expected %s to keep its planned default, got null", name)
		}
	}
	for name, got := range map[string]types.String{
		"polling_host_id": state.PollingHostID,
		"status":          state.Status,
		"vendor":          state.Vendor,
		"model":           state.Model,
		"sys_name":        state.SysName,
		"last_polled_at":  state.LastPolledAt,
	} {
		if !got.IsNull() {
			t.Errorf("expected %s to be null, got %q", name, got.ValueString())
		}
	}
}

// snmp_username has no schema default and is not Computed, so the config owns
// it: an out-of-band clear has to show up as drift, not be papered over.
func TestMapNetworkDeviceToState_SNMPUsernameReportsDrift(t *testing.T) {
	state := &networkDeviceModel{SNMPUsername: types.StringValue("admin")}
	mapNetworkDeviceToState(&client.NetworkDevice{ID: "dev-uuid"}, state)
	if !state.SNMPUsername.IsNull() {
		t.Errorf("expected a cleared username to read back as null, got %q", state.SNMPUsername.ValueString())
	}

	state = &networkDeviceModel{SNMPUsername: types.StringValue("admin")}
	mapNetworkDeviceToState(&client.NetworkDevice{ID: "dev-uuid", SNMPUsername: ptr("monitor")}, state)
	if state.SNMPUsername.ValueString() != "monitor" {
		t.Errorf("expected the API value to win, got %q", state.SNMPUsername.ValueString())
	}
}

// The reachability fields are the whole point of reading a device back: the API
// runs no pre-save credential test, so status/consecutive_failures/last_error_*
// after a poll is the only signal that the SNMP credentials actually work.
func TestMapNetworkDeviceToState_ReachabilityFromTheAPI(t *testing.T) {
	device := &client.NetworkDevice{
		ID: "dev-uuid", Name: "core-sw", IPAddress: "192.0.2.1",
		Status:              ptr("unreachable"),
		ConsecutiveFailures: 3,
		LastErrorType:       ptr("timeout"),
		LastErrorMessage:    ptr("No SNMP response from 192.0.2.1:161"),
		LastPolledAt:        ptr("2026-01-01T00:05:00Z"),
		CreatedAt:           "2026-01-01T00:00:00Z",
		UpdatedAt:           "2026-01-01T00:00:00Z",
	}

	// Computed attributes arrive unknown, which is what Create really passes in.
	// Seeding the zero value instead would make every assertion below pass with
	// the mapper body deleted, since a zero-value types.String is already null.
	state := &networkDeviceModel{
		Status:              types.StringUnknown(),
		ConsecutiveFailures: types.Int64Unknown(),
		LastErrorType:       types.StringUnknown(),
		LastErrorMessage:    types.StringUnknown(),
	}
	mapNetworkDeviceToState(device, state)

	if got := state.ConsecutiveFailures; got.ValueInt64() != 3 {
		t.Errorf("expected consecutive_failures 3, got %d (unknown=%v)", got.ValueInt64(), got.IsUnknown())
	}
	if got := state.LastErrorType; got.ValueString() != "timeout" {
		t.Errorf("expected last_error_type timeout, got %q", got.ValueString())
	}
	if got := state.LastErrorMessage; got.ValueString() != "No SNMP response from 192.0.2.1:161" {
		t.Errorf("expected the agent's error detail, got %q", got.ValueString())
	}
	if got := state.Status; got.ValueString() != "unreachable" {
		t.Errorf("expected status unreachable, got %q", got.ValueString())
	}
}

// The API clears last_error_type/message on the next successful poll. The prior
// values are seeded as KNOWN strings so this asserts the mapper overwrites them:
// against a zero-value model both fields would already be null.
func TestMapNetworkDeviceToState_ReachabilityClearedOnSuccess(t *testing.T) {
	state := &networkDeviceModel{
		ConsecutiveFailures: types.Int64Value(3),
		LastErrorType:       types.StringValue("timeout"),
		LastErrorMessage:    types.StringValue("No SNMP response"),
	}
	mapNetworkDeviceToState(&client.NetworkDevice{
		ID: "dev-uuid", Status: ptr("up"), ConsecutiveFailures: 0,
	}, state)

	if !state.LastErrorType.IsNull() {
		t.Errorf("expected last_error_type cleared to null, got %q", state.LastErrorType.ValueString())
	}
	if !state.LastErrorMessage.IsNull() {
		t.Errorf("expected last_error_message cleared to null, got %q", state.LastErrorMessage.ValueString())
	}
	if state.ConsecutiveFailures.ValueInt64() != 0 {
		t.Errorf("expected consecutive_failures reset to 0, got %d", state.ConsecutiveFailures.ValueInt64())
	}
}

// not_polled_reason is set while nothing polls the device and cleared to null
// once polling resumes; both directions overwrite what state held.
func TestMapNetworkDeviceToState_NotPolledReason(t *testing.T) {
	state := &networkDeviceModel{NotPolledReason: types.StringUnknown()}
	mapNetworkDeviceToState(&client.NetworkDevice{ID: "dev-uuid", NotPolledReason: ptr("host_not_reporting")}, state)
	if got := state.NotPolledReason; got.ValueString() != "host_not_reporting" {
		t.Errorf("expected host_not_reporting, got %q (unknown=%v)", got.ValueString(), got.IsUnknown())
	}

	mapNetworkDeviceToState(&client.NetworkDevice{ID: "dev-uuid", Status: ptr("up")}, state)
	if !state.NotPolledReason.IsNull() {
		t.Errorf("expected not_polled_reason cleared to null once polled, got %q", state.NotPolledReason.ValueString())
	}
}

// snmp_version is Optional+Computed with no schema default, so an unconfigured
// create plans it as unknown. The API documents only name and ip_address as
// required and need not echo it back; leaving the unknown in state fails the
// apply with "Provider produced inconsistent result after apply".
func TestMapNetworkDeviceToState_SNMPVersionUnknownOnCreate(t *testing.T) {
	state := &networkDeviceModel{SNMPVersion: types.StringUnknown()}
	mapNetworkDeviceToState(&client.NetworkDevice{ID: "dev-uuid", Name: "core-sw"}, state)
	if state.SNMPVersion.IsUnknown() {
		t.Fatal("snmp_version left unknown in state: the apply would fail as an inconsistent result")
	}
	if !state.SNMPVersion.IsNull() {
		t.Errorf("expected null when neither plan nor API has a value, got %q", state.SNMPVersion.ValueString())
	}

	// A configured value still survives an API that omits the field.
	state = &networkDeviceModel{SNMPVersion: types.StringValue("v3")}
	mapNetworkDeviceToState(&client.NetworkDevice{ID: "dev-uuid"}, state)
	if state.SNMPVersion.ValueString() != "v3" {
		t.Errorf("expected the configured v3 to survive, got %q", state.SNMPVersion.ValueString())
	}
}

// --- mapStatusPageToState ---

func statusPageItems(t *testing.T, items ...client.StatusPageItem) types.List {
	t.Helper()
	values := make([]attr.Value, len(items))
	for i, item := range items {
		obj, diags := types.ObjectValue(statusPageItemAttrTypes, map[string]attr.Value{
			"item_type":     types.StringValue(item.ItemType),
			"item_id":       types.StringValue(item.ItemID),
			"display_label": optionalString(item.DisplayLabel),
			"description":   optionalString(item.Description),
			"section":       optionalString(item.Section),
		})
		if diags.HasError() {
			t.Fatalf("building item: %v", diags)
		}
		values[i] = obj
	}
	list, diags := types.ListValue(types.ObjectType{AttrTypes: statusPageItemAttrTypes}, values)
	if diags.HasError() {
		t.Fatalf("building list: %v", diags)
	}
	return list
}

func TestMapStatusPageToState_Items(t *testing.T) {
	itemType := types.ObjectType{AttrTypes: statusPageItemAttrTypes}

	tests := []struct {
		name    string
		api     []client.StatusPageItem
		planned types.List
		check   func(*testing.T, types.List)
	}{
		{
			name: "items from the API are mapped in order",
			api: []client.StatusPageItem{
				{ItemType: "UptimeMonitor", ItemID: "mon-1", Position: 0},
				{ItemType: "Host", ItemID: "host-1", Position: 1},
			},
			planned: types.ListNull(itemType),
			check: func(t *testing.T, got types.List) {
				if len(got.Elements()) != 2 {
					t.Fatalf("expected 2 items, got %d", len(got.Elements()))
				}
			},
		},
		{
			// `items = []` must survive the round trip or the plan re-proposes
			// it forever and the apply fails as an inconsistent result.
			name:    "an explicitly empty list survives an empty response",
			api:     nil,
			planned: statusPageItems(t),
			check: func(t *testing.T, got types.List) {
				if got.IsNull() || len(got.Elements()) != 0 {
					t.Errorf("expected the pinned empty list to survive, got %v", got)
				}
			},
		},
		{
			name:    "an unmanaged list stays null",
			api:     nil,
			planned: types.ListNull(itemType),
			check: func(t *testing.T, got types.List) {
				if !got.IsNull() {
					t.Errorf("expected null, got %v", got)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			state := &statusPageModel{Items: tt.planned}
			mapStatusPageToState(&client.StatusPage{ID: 1, Name: "Status", Items: tt.api}, state)
			tt.check(t, state.Items)
		})
	}
}

func TestMapStatusPageToState_Nulls(t *testing.T) {
	state := &statusPageModel{ThemeVariant: types.StringValue("system")}
	mapStatusPageToState(&client.StatusPage{ID: 1, Name: "Status"}, state)

	for name, got := range map[string]types.String{
		"description":   state.Description,
		"custom_domain": state.CustomDomain,
		"custom_footer": state.CustomFooter,
	} {
		if !got.IsNull() {
			t.Errorf("expected %s to be null, got %q", name, got.ValueString())
		}
	}
	// theme_variant carries a schema default, so a null must not wipe it.
	if state.ThemeVariant.ValueString() != "system" {
		t.Errorf("expected theme_variant to keep its default, got %v", state.ThemeVariant)
	}
}

// --- planItemsToUpdateInput ---

func TestPlanItemsToUpdateInput(t *testing.T) {
	itemType := types.ObjectType{AttrTypes: statusPageItemAttrTypes}

	// A config that never mentions items must not touch them: the API spec warns
	// Go clients specifically about wiping dashboard-curated content.
	if got := planItemsToUpdateInput(types.ListNull(itemType)); got != nil {
		t.Errorf("expected an absent list to omit the key, got %v", *got)
	}
	if got := planItemsToUpdateInput(types.ListUnknown(itemType)); got != nil {
		t.Errorf("expected an unknown list to omit the key, got %v", *got)
	}

	// `items = []` is the explicit way to empty a page, and has to reach the
	// API as [] rather than being swallowed by omitempty.
	got := planItemsToUpdateInput(statusPageItems(t))
	if got == nil {
		t.Fatal("expected an explicitly empty list to send []")
	}
	if len(*got) != 0 || *got == nil {
		t.Errorf("expected a non-nil empty slice, got %v", *got)
	}

	got = planItemsToUpdateInput(statusPageItems(t,
		client.StatusPageItem{ItemType: "UptimeMonitor", ItemID: "mon-1"},
		client.StatusPageItem{ItemType: "Host", ItemID: "host-1"},
	))
	if got == nil || len(*got) != 2 {
		t.Fatalf("expected 2 items, got %v", got)
	}
	// Position is gone from the input: the array order IS the display order, so
	// the only thing to assert is that the order survived the conversion.
	if (*got)[0].ItemID != "mon-1" || (*got)[1].ItemID != "host-1" {
		t.Errorf("expected order to be preserved, got %+v", *got)
	}
}

// --- mapTaskToState / mapInstanceToState null cases ---

func TestMapTaskToState_Nulls(t *testing.T) {
	state := &taskModel{TimeZone: types.StringValue("UTC")}
	mapTaskToState(&client.Task{ID: "task-uuid", Name: "backup", ScheduleType: "interval"}, state)

	if !state.Schedule.IsNull() {
		t.Errorf("expected a nil schedule to be null, got %q", state.Schedule.ValueString())
	}
	if !state.HostID.IsNull() {
		t.Errorf("expected host_id to be null, got %q", state.HostID.ValueString())
	}
	// time_zone carries a schema default; a null must not wipe it.
	if state.TimeZone.ValueString() != "UTC" {
		t.Errorf("expected time_zone to keep its default, got %v", state.TimeZone)
	}

	state = &taskModel{TimeZone: types.StringValue("UTC")}
	mapTaskToState(&client.Task{ID: "task-uuid", TimeZone: ptr("Europe/Paris")}, state)
	if state.TimeZone.ValueString() != "Europe/Paris" {
		t.Errorf("expected the API time_zone to win, got %v", state.TimeZone)
	}
}

// The failure report (#67). fail_url is never null server-side; the two
// failure fields are null until the first /fail, and the reason is mapped
// verbatim: it is the job's own text, so no trimming and no blank-to-null.
func TestMapTaskToState_FailureFields(t *testing.T) {
	state := &taskModel{TimeZone: types.StringValue("UTC")}
	mapTaskToState(&client.Task{
		ID: "task-uuid", Name: "backup", ScheduleType: "cron",
		MonitoringStatus: "waiting",
		PingURL:          "https://app.fivenines.io/ping/pk",
		FailURL:          "https://app.fivenines.io/ping/pk/fail",
		LastOutcome:      "unreported",
	}, state)
	if state.FailURL.ValueString() != "https://app.fivenines.io/ping/pk/fail" {
		t.Errorf("unexpected fail_url: %v", state.FailURL)
	}
	if state.LastOutcome.ValueString() != "unreported" {
		t.Errorf("expected last_outcome unreported, got %v", state.LastOutcome)
	}
	if !state.LastFailureAt.IsNull() || !state.LastFailureReason.IsNull() {
		t.Errorf("expected null failure fields before the first failure, got at=%v reason=%v",
			state.LastFailureAt, state.LastFailureReason)
	}

	reason := "rsync: connection unexpectedly closed\n\tcode 12"
	mapTaskToState(&client.Task{
		ID: "task-uuid", Name: "backup", ScheduleType: "cron",
		MonitoringStatus:  "failed",
		FailURL:           "https://app.fivenines.io/ping/pk/fail",
		LastOutcome:       "failure",
		LastFailureAt:     ptr("2026-09-21T03:00:04Z"),
		LastFailureReason: &reason,
	}, state)
	if state.MonitoringStatus.ValueString() != "failed" || state.LastOutcome.ValueString() != "failure" {
		t.Errorf("expected a failed task, got monitoring_status=%v last_outcome=%v", state.MonitoringStatus, state.LastOutcome)
	}
	if state.LastFailureAt.ValueString() != "2026-09-21T03:00:04Z" {
		t.Errorf("unexpected last_failure_at: %v", state.LastFailureAt)
	}
	if state.LastFailureReason.ValueString() != reason {
		t.Errorf("expected the reason verbatim, got %q", state.LastFailureReason.ValueString())
	}

	// A bodyless /fail is the normal case: the reason goes back to null while
	// last_outcome still says failure.
	mapTaskToState(&client.Task{
		ID: "task-uuid", Name: "backup", ScheduleType: "cron",
		LastOutcome: "failure", LastFailureAt: ptr("2026-09-22T03:00:04Z"),
	}, state)
	if !state.LastFailureReason.IsNull() {
		t.Errorf("expected a bodyless failure to clear the reason, got %q", state.LastFailureReason.ValueString())
	}
}

// The resource half of TestTasksDataSourceSchema_PingFieldsAreSensitive:
// ping_key, ping_url and fail_url carry the task's ping key and
// last_failure_reason a job's log tail, so each must be Sensitive or it prints
// in plan output and CI logs. No plan test can
// catch a dropped flag: an output declared `sensitive = true` accepts a
// non-sensitive value without complaint. Nothing else may be Sensitive without
// being listed here, which keeps the README's state-secrets table honest.
//
// Added by the /ship coverage audit (#67).
// Value: protects=fivenines_task's ping_key, ping_url and fail_url are Sensitive
// and nothing else is; fails_when=fail_url (or another ping URL) loses Sensitive,
// so the ping key prints in plan output; why_new=only the data source row had
// this check; the resource schema's flags were pinned by no test; seam=none;
// no_claim=schema flags only: says nothing about the state file, which holds
// the key in clear either way.
func TestTaskSchema_PingFieldsAreSensitive(t *testing.T) {
	s := taskSchemaForTest(t)

	// last_failure_reason is the other kind of secret: a job's log tail.
	secrets := map[string]bool{"ping_key": true, "ping_url": true, "fail_url": true, "last_failure_reason": true}
	for name, a := range s.Attributes {
		switch {
		case secrets[name] && !a.IsSensitive():
			t.Errorf("%s must be Sensitive: it carries the ping key or a job's log tail", name)
		case !secrets[name] && a.IsSensitive():
			t.Errorf("%s is marked Sensitive but is not in the documented secret set", name)
		}
	}
	for name := range secrets {
		if _, ok := s.Attributes[name]; !ok {
			t.Errorf("expected the schema to carry %s", name)
		}
	}
}

func TestMapInstanceToState_NullNumbers(t *testing.T) {
	// A host that has never synced reports null for everything the agent fills
	// in, including the numbers — 0 CPUs would be a lie.
	state := &instanceModel{}
	mapInstanceToState(&client.Instance{ID: "uuid-1", DisplayName: "web-1"}, state)

	if !state.CPUCount.IsNull() {
		t.Errorf("expected cpu_count to be null, got %d", state.CPUCount.ValueInt64())
	}
	if !state.MemorySize.IsNull() {
		t.Errorf("expected memory_size to be null, got %d", state.MemorySize.ValueInt64())
	}
	if !state.Source.IsNull() {
		t.Errorf("expected source to be null, got %q", state.Source.ValueString())
	}
}

// Import starts from an empty model — ImportStatePassthroughID puts only `id`
// in state — so stringOrKeep has nothing to keep and every defaulted attribute
// falls back to whatever the API sends. This pins that behaviour: it is fine
// while the API returns these stored fields (snmp_version is Required, and
// device_type is stored with its default), and this test is what fails if that
// assumption ever stops holding.
func TestMapNetworkDeviceToState_ImportStartsFromEmptyState(t *testing.T) {
	state := &networkDeviceModel{}
	mapNetworkDeviceToState(&client.NetworkDevice{
		ID:                "dev-uuid",
		Name:              "core-sw",
		IPAddress:         "192.0.2.10",
		DeviceType:        ptr("switch"),
		SNMPVersion:       ptr("v2c"),
		SNMPSecurityLevel: ptr("no_auth_no_priv"),
		SNMPAuthProtocol:  ptr("md5"),
		SNMPPrivProtocol:  ptr("des"),
	}, state)

	for name, got := range map[string]types.String{
		"device_type":         state.DeviceType,
		"snmp_version":        state.SNMPVersion,
		"snmp_security_level": state.SNMPSecurityLevel,
		"snmp_auth_protocol":  state.SNMPAuthProtocol,
		"snmp_priv_protocol":  state.SNMPPrivProtocol,
	} {
		if got.IsNull() {
			t.Errorf("%s is null after import; a defaulted attribute reading back null "+
				"makes ImportStateVerify diff against the schema default", name)
		}
	}

	// The same call with an API that omits them would yield nulls. That is the
	// failure the acceptance suite's ImportStateVerify exists to catch.
	empty := &networkDeviceModel{}
	mapNetworkDeviceToState(&client.NetworkDevice{ID: "dev-uuid"}, empty)
	if !empty.DeviceType.IsNull() {
		t.Error("expected the no-prior-state, no-API-value case to be null — " +
			"if this changed, revisit the import path")
	}
}

// --- status page items: the full state space ---
//
// This attribute took three fix cycles, and each cycle's fix introduced the next
// cycle's defect, so the grid is enumerated exhaustively rather than sampled.
// The two paths have opposite obligations and the same API response:
//
//	plan-backed (Create/Update) — Terraform requires the applied value to equal
//	  a KNOWN planned value. The plan wins; only an unknown takes the API's.
//	state-backed (Read) — the server is the truth, or a page edited in the
//	  dashboard never shows as drift.

func statusPageItemA() client.StatusPageItem {
	return client.StatusPageItem{ItemType: "Host", ItemID: "a"}
}

func statusPageItemB() client.StatusPageItem {
	return client.StatusPageItem{ItemType: "Host", ItemID: "b"}
}

// A known plan must survive whatever the API echoes back, or the apply fails
// with "Provider produced inconsistent result after apply".
func TestMapStatusPageToPlan_KnownPlanAlwaysSurvives(t *testing.T) {
	itemType := types.ObjectType{AttrTypes: statusPageItemAttrTypes}
	a, b := statusPageItemA(), statusPageItemB()

	planned := []struct {
		name string
		list types.List
	}{
		{"null (no items block, nothing in state)", types.ListNull(itemType)},
		{"empty (items = [])", statusPageItems(t)},
		{"populated (items = [A])", statusPageItems(t, a)},
	}
	responses := []struct {
		name  string
		items []client.StatusPageItem
	}{
		{"none", nil},
		{"[A]", []client.StatusPageItem{a}},
		{"[A,B] (B added in the dashboard)", []client.StatusPageItem{a, b}},
	}

	for _, p := range planned {
		for _, r := range responses {
			t.Run(p.name+" / api "+r.name, func(t *testing.T) {
				plan := &statusPageModel{Items: p.list}
				mapStatusPageToPlan(&client.StatusPage{ID: 1, Name: "x", Items: r.items}, plan)
				if !plan.Items.Equal(p.list) {
					t.Errorf("planned %v became %v — Terraform rejects the apply", p.list, plan.Items)
				}
			})
		}
	}
}

// An unknown plan is the one case the API may fill in: Terraform allows an
// unknown to resolve to anything, and on create that is the only way the
// server's items reach state at all.
func TestMapStatusPageToPlan_UnknownTakesTheAPIValue(t *testing.T) {
	itemType := types.ObjectType{AttrTypes: statusPageItemAttrTypes}
	a := statusPageItemA()

	plan := &statusPageModel{Items: types.ListUnknown(itemType)}
	mapStatusPageToPlan(&client.StatusPage{ID: 1, Name: "x", Items: []client.StatusPageItem{a}}, plan)
	if plan.Items.IsUnknown() || len(plan.Items.Elements()) != 1 {
		t.Errorf("expected the API value to fill an unknown plan, got %v", plan.Items)
	}

	plan = &statusPageModel{Items: types.ListUnknown(itemType)}
	mapStatusPageToPlan(&client.StatusPage{ID: 1, Name: "x"}, plan)
	if !plan.Items.IsNull() {
		t.Errorf("expected an unknown plan with no API items to resolve to null, got %v", plan.Items)
	}
}

// Read is the other master: it must report what the server says, or items
// deleted or added in the dashboard never surface as drift.
func TestMapStatusPageToState_ReadReportsTheServer(t *testing.T) {
	itemType := types.ObjectType{AttrTypes: statusPageItemAttrTypes}
	a, b := statusPageItemA(), statusPageItemB()

	tests := []struct {
		name  string
		prior types.List
		api   []client.StatusPageItem
		want  string
	}{
		{"item added out of band", types.ListNull(itemType), []client.StatusPageItem{a}, "[A]"},
		{"item added to a managed list", statusPageItems(t, a), []client.StatusPageItem{a, b}, "[A,B]"},
		{"all items deleted out of band", statusPageItems(t, a), nil, "null"},
		{"pinned empty survives", statusPageItems(t), nil, "empty"},
		{"nothing anywhere", types.ListNull(itemType), nil, "null"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			state := &statusPageModel{Items: tt.prior}
			mapStatusPageToState(&client.StatusPage{ID: 1, Name: "x", Items: tt.api}, state)

			var got string
			switch {
			case state.Items.IsNull():
				got = "null"
			case len(state.Items.Elements()) == 0:
				got = "empty"
			case len(state.Items.Elements()) == 1:
				got = "[A]"
			default:
				got = "[A,B]"
			}
			if got != tt.want {
				t.Errorf("got %s, want %s — Read must report the server", got, tt.want)
			}
		})
	}
}

// itemsUpdate decides whether the update writes items at all.
func TestItemsUpdate_WriteDecision(t *testing.T) {
	itemType := types.ObjectType{AttrTypes: statusPageItemAttrTypes}
	a, b := statusPageItemA(), statusPageItemB()

	tests := []struct {
		name          string
		planned       types.List
		stored        types.List
		wantSent      bool
		wantSentCount int
	}{
		{"unchanged populated list is not written", statusPageItems(t, a), statusPageItems(t, a), false, 0},
		{"unchanged empty list is not written", statusPageItems(t), statusPageItems(t), false, 0},
		{"null plan is never written", types.ListNull(itemType), types.ListNull(itemType), false, 0},
		{"emptying a page is written as []", statusPageItems(t), statusPageItems(t, a), true, 0},
		{"adding an item is written", statusPageItems(t, a, b), statusPageItems(t, a), true, 2},
		{"first items on a page with none", statusPageItems(t, a), types.ListNull(itemType), true, 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := itemsUpdate(tt.planned, tt.stored)
			if tt.wantSent != (got != nil) {
				t.Fatalf("sent=%v, want sent=%v", got != nil, tt.wantSent)
			}
			if got != nil && len(*got) != tt.wantSentCount {
				t.Errorf("sent %d items, want %d", len(*got), tt.wantSentCount)
			}
		})
	}
}

// --- csvOrKeep / storedSecret ---

// The server parses logs_units_csv but re-renders it ", "-joined, so any
// non-canonical spelling read back verbatim would fail the apply as an
// inconsistent result. Equivalent spellings keep the configured form;
// genuinely different lists report the server.
func TestCSVOrKeep(t *testing.T) {
	canonical := "nginx.service, ssh.service"
	tests := []struct {
		name    string
		api     *string
		current types.String
		want    types.String
	}{
		{"natural spelling kept against the canonical rendering",
			&canonical, types.StringValue("nginx.service,ssh.service"), types.StringValue("nginx.service,ssh.service")},
		{"duplicates and blank segments still name the same list",
			&canonical, types.StringValue("nginx.service,, ssh.service, nginx.service"), types.StringValue("nginx.service,, ssh.service, nginx.service")},
		{"a different list reports the server",
			&canonical, types.StringValue("nginx.service"), types.StringValue(canonical)},
		{"a dashboard-set value lands on an unmanaging config",
			&canonical, types.StringNull(), types.StringValue(canonical)},
		{"unknown on create resolves to the server value",
			&canonical, types.StringUnknown(), types.StringValue(canonical)},
		{"null from the API stays null", nil, types.StringNull(), types.StringNull()},
		{"a configured empty-list spelling survives a null rendering",
			nil, types.StringValue(" , "), types.StringValue(" , ")},
		{"the canonical empty rendering keeps a configured empty spelling",
			ptr(""), types.StringValue(" , "), types.StringValue(" , ")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := csvOrKeep(tt.api, tt.current); !got.Equal(tt.want) {
				t.Errorf("csvOrKeep() = %v, want %v", got, tt.want)
			}
		})
	}
}

// A write-only credential follows the API's only readable signal about it:
// kept exactly while `_set` reports it stored, cleared when it does not —
// that null is what turns a secret the server no longer holds (or refused)
// into a visible diff instead of a permanent silent "No changes".
func TestStoredSecret(t *testing.T) {
	if got := storedSecret(types.StringValue("s3cret"), true); got.ValueString() != "s3cret" {
		t.Errorf("a stored secret must keep the configured value, got %v", got)
	}
	if got := storedSecret(types.StringValue("s3cret"), false); !got.IsNull() {
		t.Errorf("a secret the API reports unstored must clear, got %v", got)
	}
	if got := storedSecret(types.StringNull(), true); !got.IsNull() {
		t.Errorf("a secret managed outside Terraform stays null, got %v", got)
	}
	if got := storedSecret(types.StringUnknown(), true); !got.IsNull() {
		t.Errorf("an unknown must not be echoed into state, got %v", got)
	}
}
