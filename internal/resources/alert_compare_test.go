package resources

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
)

func mustAlert(t *testing.T, s string) map[string]any {
	t.Helper()
	v, err := decodeAlertJSON(s)
	if err != nil {
		t.Fatalf("decoding %s: %v", s, err)
	}
	return v
}

// A realistic read back: what the server answers for the configured alert
// below (ids filled in, defaults written, destinations sorted by id).
const (
	readBackAlert = `{
	  "schema_version": 1, "kind": "incident",
	  "trigger": {"id": "t", "type": "host_status", "data": {}},
	  "scope": {"id": "c", "data": {"condition_type": "all_hosts"}},
	  "confirm": null, "filters": [],
	  "incident": {"id": "ic", "data": {}},
	  "levels": [
	    {"start": {"kind": "with_alert"}, "routing": {"kind": "always", "gates": [], "alert_gate_ids": [], "reminder_gate_ids": []},
	     "routes": [{"alert": [
	        {"id": "a1", "type": "email_alert", "data": {"integration_id": 7}},
	        {"id": "b2", "type": "slack_notification", "data": {"integration_id": 9}}
	     ], "reminder": []}]},
	    {"start": {"kind": "after", "delay": {"id": "d1", "data": {"duration_seconds": 900}},
	               "gate": {"id": "g1", "data": {"mode": "start", "level_key": "g1", "level": 2}}},
	     "routing": {"kind": "always", "gates": []},
	     "routes": [{"alert": [{"id": "p1", "type": "pagerduty_notification", "data": {"integration_id": 3}}], "reminder": []}]}
	  ],
	  "reminders": {"id": "r", "mode": "loop", "data": {"schedule_type": "backoff"}},
	  "recovery": {"close": {"id": "close", "data": {}},
	               "ack_gate": {"id": "ack", "data": {"mode": "unacknowledged"}},
	               "destinations": [
	                 {"id": "rec1", "type": "slack_notification", "data": {"integration_id": 9}},
	                 {"id": "rec2", "type": "email_alert", "data": {"integration_id": 7}, "only_if_unacknowledged": true}
	               ]}
	}`

	configuredAlert = `{
	  "kind": "incident",
	  "trigger": {"type": "host_status"},
	  "scope": {"data": {"condition_type": "all_hosts"}},
	  "levels": [
	    {"start": {"kind": "with_alert"},
	     "routes": [{"alert": [
	        {"type": "slack_notification", "data": {"integration_id": 9}},
	        {"type": "email_alert", "data": {"integration_id": 7}}
	     ]}]},
	    {"start": {"kind": "after", "delay": {"data": {"duration_seconds": 900}}},
	     "routes": [{"alert": [{"type": "pagerduty_notification", "data": {"integration_id": 3}}]}]}
	  ],
	  "recovery": {"destinations": [
	    {"type": "email_alert", "data": {"integration_id": 7}, "only_if_unacknowledged": true},
	    {"type": "slack_notification", "data": {"integration_id": 9}, "only_if_unacknowledged": false}
	  ]}
	}`
)

func TestAlertKept_ConfiguredAlertIsKeptInItsReadBack(t *testing.T) {
	if at, kept := alertKept(mustAlert(t, configuredAlert), mustAlert(t, readBackAlert)); !kept {
		t.Fatalf("the configured alert should be kept in its read back, missing at %q", at)
	}
}

func TestAlertKept_ReadBackIsKeptInItself(t *testing.T) {
	read := mustAlert(t, readBackAlert)
	if at, kept := alertKept(read, read); !kept {
		t.Fatalf("a read back pasted as configuration must be kept, missing at %q", at)
	}
}

func TestAlertKept(t *testing.T) {
	cases := []struct {
		name string
		sent string
		read string
		kept bool
		path string
	}{
		// Objects: configured keys only.
		{"a key the read back adds is ignored", `{"a": 1}`, `{"a": 1, "b": 2}`, true, ""},
		{"a configured key missing from the read back", `{"a": 1, "b": 2}`, `{"a": 1}`, false, "b"},
		{"a changed scalar", `{"kind": "incident"}`, `{"kind": "no_incident"}`, false, "kind"},
		{"nested object, configured keys only", `{"scope": {"data": {"condition_type": "all_hosts"}}}`,
			`{"scope": {"id": "c", "data": {"condition_type": "all_hosts", "service_ids": [1]}}}`, true, ""},
		{"an object where the read back holds a scalar", `{"a": {"b": 1}}`, `{"a": 1}`, false, "a"},

		// Empty values say nothing either way.
		{"null configured", `{"confirm": null}`, `{"confirm": {"delay": 1}}`, true, ""},
		{"empty list configured", `{"filters": []}`, `{"filters": [{"type": "x"}]}`, true, ""},
		{"empty object configured", `{"incident": {}}`, `{}`, true, ""},
		{"object of empties configured", `{"incident": {"data": {}}, "x": [[], {}]}`, `{}`, true, ""},
		{"an empty configured alert", `{}`, `{"kind": "incident"}`, true, ""},

		// Ids and derived keys are never compared.
		{"ids differ", `{"trigger": {"id": "mine", "type": "t"}}`, `{"trigger": {"id": "theirs", "type": "t"}}`, true, ""},
		{"gate id lists", `{"routing": {"alert_gate_ids": ["x"], "reminder_gate_ids": ["y"]}}`, `{"routing": {"kind": "always"}}`, true, ""},
		{"host_group_ids is derived", `{"scope": {"data": {"host_group_ids": [5], "service_ids": [1]}}}`,
			`{"scope": {"data": {"host_group_ids": [6], "service_ids": [1]}}}`, true, ""},
		{"a later level's number is its place", `{"levels": [{"start": {"gate": {"data": {"level": 7, "level_key": "k"}}}}]}`,
			`{"levels": [{"start": {"gate": {"data": {"level": 2, "level_key": "k"}}}}]}`, true, ""},
		{"level elsewhere is compared", `{"x": {"data": {"level": 7}}}`, `{"x": {"data": {"level": 2}}}`, false, "x.data.level"},
		{"level_key is compared", `{"levels": [{"start": {"gate": {"data": {"level_key": "a"}}}}]}`,
			`{"levels": [{"start": {"gate": {"data": {"level_key": "b"}}}}]}`, false, "levels[0].start.gate.data.level_key"},

		// #59: only_if_unacknowledged is absent-means-false.
		{"false configured, absent read", `{"recovery": {"destinations": [{"type": "email_alert", "data": {"i": 1}, "only_if_unacknowledged": false}]}}`,
			`{"recovery": {"destinations": [{"id": "r", "type": "email_alert", "data": {"i": 1}}]}}`, true, ""},
		{"true configured, absent read", `{"recovery": {"destinations": [{"type": "email_alert", "data": {"i": 1}, "only_if_unacknowledged": true}]}}`,
			`{"recovery": {"destinations": [{"id": "r", "type": "email_alert", "data": {"i": 1}}]}}`, false, "recovery.destinations[0].only_if_unacknowledged"},
		{"absent configured, true read", `{"recovery": {"destinations": [{"type": "email_alert", "data": {"i": 1}}]}}`,
			`{"recovery": {"destinations": [{"type": "email_alert", "data": {"i": 1}, "only_if_unacknowledged": true}]}}`, false, "recovery.destinations[0]"},
		{"true configured, true read", `{"recovery": {"destinations": [{"type": "e", "only_if_unacknowledged": true}]}}`,
			`{"recovery": {"destinations": [{"id": "r", "type": "e", "only_if_unacknowledged": true}]}}`, true, ""},
		{"a non-boolean is compared", `{"recovery": {"destinations": [{"type": "e", "only_if_unacknowledged": "no"}]}}`,
			`{"recovery": {"destinations": [{"type": "e"}]}}`, false, "recovery.destinations[0].only_if_unacknowledged"},

		// Numbers: an integer and a float are two values, as on the server.
		{"same integer", `{"d": 900}`, `{"d": 900}`, true, ""},
		{"integer against float", `{"d": 900}`, `{"d": 900.0}`, false, "d"},
		{"same float spelled differently", `{"d": 1.5}`, `{"d": 1.50}`, true, ""},
		{"big integers", `{"d": 2147483647000000000000}`, `{"d": 2147483647000000000000}`, true, ""},
		{"a number against its digits", `{"d": 900}`, `{"d": "900"}`, false, "d"},
		{"false is a value", `{"enabled": false}`, `{"enabled": true}`, false, "enabled"},
		{"false read as absent", `{"enabled": false}`, `{"kind": "incident"}`, false, "enabled"},

		// Steps (objects with a type) match only an equal element, in any order.
		{"steps reordered", `{"l": [{"type": "a", "data": {"x": 1}}, {"type": "b", "data": {"x": 2}}]}`,
			`{"l": [{"id": "1", "type": "b", "data": {"x": 2}}, {"id": "2", "type": "a", "data": {"x": 1}}]}`, true, ""},
		{"a step the read back extends", `{"l": [{"type": "a", "data": {"x": 1}}]}`,
			`{"l": [{"type": "a", "data": {"x": 1, "y": 2}}]}`, false, "l[0]"},
		{"a step changed", `{"l": [{"type": "a", "data": {"x": 1}}]}`, `{"l": [{"type": "a", "data": {"x": 2}}]}`, false, "l[0]"},
		{"a step of another type", `{"l": [{"type": "a"}]}`, `{"l": [{"type": "b"}]}`, false, "l[0]"},
		{"a step removed", `{"l": [{"type": "a"}, {"type": "b"}]}`, `{"l": [{"type": "a"}]}`, false, "l[1]"},
		{"a step the read back adds", `{"l": [{"type": "a"}]}`, `{"l": [{"type": "a"}, {"type": "b"}]}`, true, ""},
		{"duplicates need distinct matches", `{"l": [{"type": "a"}, {"type": "a"}]}`, `{"l": [{"type": "a"}]}`, false, "l[1]"},
		{"duplicates matched", `{"l": [{"type": "a"}, {"type": "a"}]}`, `{"l": [{"id": "1", "type": "a"}, {"id": "2", "type": "a"}]}`, true, ""},

		// Other objects (levels, routes) match an element that keeps them.
		{"routes keep their place in a matching", `{"r": [{"alert": [{"type": "a"}]}, {"alert": [{"type": "b"}]}]}`,
			`{"r": [{"alert": [{"type": "b"}], "reminder": []}, {"alert": [{"type": "a"}], "reminder": []}]}`, true, ""},
		{"a level the read back extends", `{"levels": [{"start": {"kind": "with_alert"}}]}`,
			`{"levels": [{"start": {"kind": "with_alert"}, "routing": {"kind": "always"}}]}`, true, ""},
		{"objects matched out of order", `{"l": [{"k": 1}, {"k": 1, "m": 2}]}`,
			`{"l": [{"k": 1, "m": 2}, {"k": 1, "n": 3}]}`, true, ""},
		{"a hole keeps its place", `{"l": [{}, {"k": 1}]}`, `{"l": [{"k": 1}]}`, true, ""},
		{"scalars in a list", `{"ids": [1, 2]}`, `{"ids": [2, 1, 3]}`, true, ""},
		{"a scalar missing from a list", `{"ids": [1, 4]}`, `{"ids": [2, 1, 3]}`, false, "ids[1]"},
		{"nested lists must be equal", `{"l": [[1]]}`, `{"l": [[1, 2]]}`, false, "l[0]"},
		{"a list where the read back holds an object", `{"l": [1]}`, `{"l": {"a": 1}}`, false, "l"},
		{"a list where the read back holds nothing", `{"l": [1]}`, `{"kind": "incident"}`, false, "l"},
		{"an empty read back", `{"l": [1]}`, `{}`, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			at, kept := alertKept(mustAlert(t, tc.sent), mustAlert(t, tc.read))
			if kept != tc.kept {
				t.Fatalf("kept = %v (at %q), want %v", kept, at, tc.kept)
			}
			if !kept && at != tc.path {
				t.Errorf("path = %q, want %q", at, tc.path)
			}
		})
	}
}

func TestAlertKept_DashboardEditsAreNotKept(t *testing.T) {
	configured := mustAlert(t, configuredAlert)
	edits := map[string]func(string) string{
		"a destination's integration changed": func(s string) string {
			return strings.Replace(s, `"pagerduty_notification", "data": {"integration_id": 3}`, `"pagerduty_notification", "data": {"integration_id": 4}`, 1)
		},
		"the escalation delay changed": func(s string) string {
			return strings.Replace(s, `"duration_seconds": 900`, `"duration_seconds": 1800`, 1)
		},
		"only_if_unacknowledged unset": func(s string) string {
			return strings.Replace(s, `, "only_if_unacknowledged": true`, ``, 1)
		},
		"the kind changed": func(s string) string {
			return strings.Replace(s, `"kind": "incident"`, `"kind": "no_incident"`, 1)
		},
	}
	for name, edit := range edits {
		t.Run(name, func(t *testing.T) {
			edited := edit(readBackAlert)
			if edited == readBackAlert {
				t.Fatal("the edit changed nothing: fix the fixture")
			}
			if _, kept := alertKept(configured, mustAlert(t, edited)); kept {
				t.Error("an edit of a configured value must not read as kept")
			}
		})
	}
}

func TestAlertReadsAlike(t *testing.T) {
	read := mustAlert(t, readBackAlert)
	reordered := mustAlert(t, strings.Replace(strings.Replace(readBackAlert, `"a1"`, `"z9"`, 1), `"b2"`, `"a0"`, 1))
	if !alertReadsAlike(read, reordered) {
		t.Error("new ids alone must not read as a different alert")
	}
	added := mustAlert(t, strings.Replace(readBackAlert,
		`{"id": "p1", "type": "pagerduty_notification", "data": {"integration_id": 3}}`,
		`{"id": "p1", "type": "pagerduty_notification", "data": {"integration_id": 3}}, {"id": "p2", "type": "email_alert", "data": {"integration_id": 8}}`, 1))
	if alertReadsAlike(read, added) || alertReadsAlike(added, read) {
		t.Error("a destination added must read as a different alert, both ways")
	}
	// The addition keeps every configured value: only the read-back comparison sees it.
	if _, kept := alertKept(mustAlert(t, configuredAlert), added); !kept {
		t.Error("fixture: the addition should keep the configured alert")
	}
}

func TestKeepConfiguredAlert(t *testing.T) {
	read := mustAlert(t, readBackAlert)
	configured := jsontypes.NewNormalizedValue(configuredAlert)
	recorded := jsontypes.NewNormalizedValue(readBackAlert)
	added := strings.Replace(readBackAlert, `"reminder": []}]},`, `"reminder": [{"id": "x", "type": "email_alert", "data": {"integration_id": 8}}]}]},`, 1)

	cases := []struct {
		name       string
		configured jsontypes.Normalized
		lastRead   jsontypes.Normalized
		current    map[string]any
		keep       bool
	}{
		{"unchanged", configured, recorded, read, true},
		{"no recorded read back", configured, jsontypes.NewNormalizedNull(), read, true},
		{"import: nothing configured", jsontypes.NewNormalizedNull(), jsontypes.NewNormalizedNull(), read, false},
		{"a configured value edited", configured, recorded, mustAlert(t, strings.Replace(readBackAlert, `"integration_id": 3`, `"integration_id": 4`, 1)), false},
		{"a destination added", configured, recorded, mustAlert(t, added), false},
		{"drift already taken: state holds the read back", recorded, recorded, read, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			keep, why := keepConfiguredAlert(tc.configured, tc.lastRead, tc.current)
			if keep != tc.keep {
				t.Errorf("keep = %v (%s), want %v", keep, why, tc.keep)
			}
		})
	}
}

func TestCanonicalAlertJSON_MatchesJsonencode(t *testing.T) {
	// jsonencode() sorts keys, writes no whitespace and escapes <, > and &.
	got, err := canonicalAlertJSON([]byte(`{"b": 900, "a": {"t": "<b>&</b>", "f": 1.50}}`))
	if err != nil {
		t.Fatal(err)
	}
	want := "{\"a\":{\"f\":1.50,\"t\":\"\\u003cb\\u003e\\u0026\\u003c/b\\u003e\"},\"b\":900}"
	if got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestDecodeAlertJSON_RefusesWhatIsNotAnObject(t *testing.T) {
	for _, s := range []string{`[]`, `"x"`, `1`, `null`, `{"a":1} {}`, `{`} {
		if _, err := decodeAlertJSON(s); err == nil {
			t.Errorf("%s: want an error", s)
		}
	}
}

// The matching must stay cheap on the largest lists the server takes (it caps
// an alert at 1,000 steps): 300 look-alike levels sent in reverse order.
func TestAlertKept_LargeReorderedList(t *testing.T) {
	var sent, read []string
	for i := 0; i < 300; i++ {
		level := fmt.Sprintf(`{"start": {"kind": "with_alert"}, "routes": [{"alert": [{"type": "email_alert", "data": {"integration_id": %d}}]}]}`, i)
		sent = append([]string{level}, sent...)
		read = append(read, level)
	}
	s := mustAlert(t, `{"levels": [`+strings.Join(sent, ",")+`]}`)
	r := mustAlert(t, `{"levels": [`+strings.Join(read, ",")+`]}`)
	if at, kept := alertKept(s, r); !kept {
		t.Fatalf("missing at %q", at)
	}
}

// Order is meaning for levels, routes and gates: two read backs holding them
// in another order are two alerts, though each contains the other. Elsewhere
// (the destinations the read sorts by id) order says nothing.
func TestAlertReadsAlike_OrderedLists(t *testing.T) {
	cases := []struct {
		name, a, b string
		alike      bool
	}{
		{"levels swapped",
			`{"levels": [{"start": {"kind": "with_alert"}, "routes": [{"alert": [{"type": "slack", "data": {"c": 1}}]}]},
			             {"start": {"kind": "after", "delay": {"data": {"duration_seconds": 900}}}, "routes": [{"alert": [{"type": "pagerduty", "data": {"i": 3}}]}]}]}`,
			`{"levels": [{"start": {"kind": "after", "delay": {"data": {"duration_seconds": 900}}}, "routes": [{"alert": [{"type": "pagerduty", "data": {"i": 3}}]}]},
			             {"start": {"kind": "with_alert"}, "routes": [{"alert": [{"type": "slack", "data": {"c": 1}}]}]}]}`,
			false},
		{"later levels swapped, their numbers renumbered",
			`{"levels": [{"start": {"kind": "after", "gate": {"data": {"level": 2}}, "delay": {"data": {"duration_seconds": 300}}}, "routes": [{"alert": [{"type": "slack", "data": {"c": 1}}]}]},
			             {"start": {"kind": "after", "gate": {"data": {"level": 3}}, "delay": {"data": {"duration_seconds": 900}}}, "routes": [{"alert": [{"type": "pagerduty", "data": {"i": 3}}]}]}]}`,
			`{"levels": [{"start": {"kind": "after", "gate": {"data": {"level": 2}}, "delay": {"data": {"duration_seconds": 900}}}, "routes": [{"alert": [{"type": "pagerduty", "data": {"i": 3}}]}]},
			             {"start": {"kind": "after", "gate": {"data": {"level": 3}}, "delay": {"data": {"duration_seconds": 300}}}, "routes": [{"alert": [{"type": "slack", "data": {"c": 1}}]}]}]}`,
			false},
		{"time routes swapped (inside and outside the schedule)",
			`{"levels": [{"routing": {"kind": "time", "gates": [{"tz": "UTC"}]}, "routes": [{"alert": [{"type": "slack", "data": {"c": 1}}]}, {"alert": [{"type": "pagerduty", "data": {"i": 3}}]}]}]}`,
			`{"levels": [{"routing": {"kind": "time", "gates": [{"tz": "UTC"}]}, "routes": [{"alert": [{"type": "pagerduty", "data": {"i": 3}}]}, {"alert": [{"type": "slack", "data": {"c": 1}}]}]}]}`,
			false},
		{"severity gates swapped",
			`{"levels": [{"routing": {"kind": "severity", "gates": [{"min": "critical"}, {"min": "warning"}]}, "routes": [{"alert": []}, {"alert": []}]}]}`,
			`{"levels": [{"routing": {"kind": "severity", "gates": [{"min": "warning"}, {"min": "critical"}]}, "routes": [{"alert": []}, {"alert": []}]}]}`,
			false},
		{"destinations in another order",
			`{"levels": [{"routes": [{"alert": [{"id": "a", "type": "slack", "data": {"c": 1}}, {"id": "b", "type": "pagerduty", "data": {"i": 3}}]}]}]}`,
			`{"levels": [{"routes": [{"alert": [{"id": "c", "type": "pagerduty", "data": {"i": 3}}, {"id": "d", "type": "slack", "data": {"c": 1}}]}]}]}`,
			true},
		{"the same alert, new ids",
			`{"levels": [{"id": "l1", "routes": [{"alert": [{"id": "a", "type": "slack", "data": {"c": 1}}]}, {"alert": []}]}]}`,
			`{"levels": [{"id": "l9", "routes": [{"alert": [{"id": "z", "type": "slack", "data": {"c": 1}}]}, {"alert": []}]}]}`,
			true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, b := mustAlert(t, tc.a), mustAlert(t, tc.b)
			if got := alertReadsAlike(a, b); got != tc.alike {
				t.Errorf("alertReadsAlike = %v, want %v", got, tc.alike)
			}
			if got := alertReadsAlike(b, a); got != tc.alike {
				t.Errorf("alertReadsAlike (reversed) = %v, want %v", got, tc.alike)
			}
		})
	}
}
