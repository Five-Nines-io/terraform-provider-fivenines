package resources

import (
	"slices"
	"testing"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func regionList(values ...int64) types.List {
	elements := make([]attr.Value, len(values))
	for i, v := range values {
		elements[i] = types.Int64Value(v)
	}
	return types.ListValueMust(types.Int64Type, elements)
}

// listStrings renders a string list's elements, for comparing an order.
func listStrings(l types.List) []string {
	out := make([]string, 0, len(l.Elements()))
	for _, e := range l.Elements() {
		out = append(out, e.(types.String).ValueString())
	}
	return out
}

func listInt64s(l types.List) []int64 {
	out := make([]int64, 0, len(l.Elements()))
	for _, e := range l.Elements() {
		out = append(out, e.(types.Int64).ValueInt64())
	}
	return out
}

// #87: the API reads a list back in an order of its own (sorted targets, a
// join's order for probe regions). The same members keep the order prior held;
// any change of membership, or no prior order to keep, is the API's list.
func TestKeepListOrder(t *testing.T) {
	strs := func(values ...string) types.List { return stringListValue(values) }
	unknownElement := types.ListValueMust(types.StringType, []attr.Value{types.StringUnknown(), types.StringValue("a")})
	nullElement := types.ListValueMust(types.StringType, []attr.Value{types.StringNull(), types.StringValue("a")})

	tests := []struct {
		name        string
		read, prior types.List
		want        []string
	}{
		{"same ids, prior order kept", strs("a", "b", "c"), strs("c", "a", "b"), []string{"c", "a", "b"}},
		{"identical lists", strs("a", "b"), strs("a", "b"), []string{"a", "b"}},
		{"both empty", strs(), strs(), []string{}},
		{"a member added takes the API's order", strs("a", "b", "c"), strs("c", "a"), []string{"a", "b", "c"}},
		{"a member dropped takes the API's order", strs("a", "c"), strs("c", "b", "a"), []string{"a", "c"}},
		{"a member swapped takes the API's order", strs("a", "b", "d"), strs("d", "c", "a"), []string{"a", "b", "d"}},
		// The API resolves `ids.uniq`, so a repeated id reads back once: a
		// different list, never the same one.
		{"a repeated id is not the same list", strs("a", "b"), strs("b", "a", "a"), []string{"a", "b"}},
		{"repeats counted, not just members", strs("a", "a", "b"), strs("b", "b", "a"), []string{"a", "a", "b"}},
		// No normalization: the API refuses an id that differs only in case
		// rather than matching it, so the two are different values here too.
		{"case is a difference", strs("abc"), strs("ABC"), []string{"abc"}},
		{"whitespace is a difference", strs("abc"), strs(" abc"), []string{"abc"}},
		{"null prior (import)", strs("b", "a"), types.ListNull(types.StringType), []string{"b", "a"}},
		{"unknown prior", strs("b", "a"), types.ListUnknown(types.StringType), []string{"b", "a"}},
		{"an unknown element in prior", strs("a", "b"), unknownElement, []string{"a", "b"}},
		{"a null element in prior", strs("a", "b"), nullElement, []string{"a", "b"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := keepListOrder(tt.read, tt.prior)
			if got.IsNull() || got.IsUnknown() {
				t.Fatalf("expected a known list, got %v", got)
			}
			if gotIDs := listStrings(got); !slices.Equal(gotIDs, tt.want) {
				t.Errorf("expected %v, got %v", tt.want, gotIDs)
			}
		})
	}

	t.Run("a null read stays null", func(t *testing.T) {
		if got := keepListOrder(types.ListNull(types.StringType), strs("a")); !got.IsNull() {
			t.Errorf("expected null, got %v", got)
		}
	})

	t.Run("numbers compare by value", func(t *testing.T) {
		got := keepListOrder(regionList(1, 2, 3), regionList(3, 1, 2))
		if ids := listInt64s(got); len(ids) != 3 || ids[0] != 3 || ids[1] != 1 || ids[2] != 2 {
			t.Errorf("expected [3 1 2], got %v", ids)
		}
		got = keepListOrder(regionList(1, 2, 3), regionList(3, 1, 4))
		if ids := listInt64s(got); len(ids) != 3 || ids[0] != 1 || ids[2] != 3 {
			t.Errorf("expected the API's [1 2 3], got %v", ids)
		}
	})
}

// Every target kind keeps the order the plan (or state) wrote when the API
// reads back the same ids sorted, and each kind is decided on its own: a kind
// whose members changed takes the API's order beside one that keeps its own.
func TestMapVisualizationToState_TargetsKeepTheirWrittenOrder(t *testing.T) {
	kinds := []string{"hosts", "uptime_monitors", "tasks", "network_devices", "ceph_clusters", "proxmox_clusters"}
	sorted := []string{"aaaa", "bbbb", "cccc"}
	written := []string{"cccc", "aaaa", "bbbb"}

	for _, kind := range kinds {
		t.Run(kind, func(t *testing.T) {
			read := client.VisualizationTargets{}
			setKind(&read, kind, sorted)
			prior := map[string]attr.Value{}
			for _, k := range kinds {
				prior[k] = stringListValue([]string{})
			}
			prior[kind] = stringListValue(written)
			state := &dashboardVisualizationModel{
				Targets: types.ObjectValueMust(visualizationTargetsAttrTypes, prior),
			}

			panel := newTestVisualization()
			panel.Targets = read
			mapVisualizationToState(panel, 12, state)

			got := listStrings(state.Targets.Attributes()[kind].(types.List))
			if !slices.Equal(got, written) {
				t.Errorf("expected the written order %v, got %v", written, got)
			}
		})
	}

	t.Run("a changed kind takes the API's order beside one that keeps its own", func(t *testing.T) {
		prior := map[string]attr.Value{}
		for _, k := range kinds {
			prior[k] = stringListValue([]string{})
		}
		prior["hosts"] = stringListValue([]string{"cccc", "aaaa"})
		prior["tasks"] = stringListValue(written)
		state := &dashboardVisualizationModel{Targets: types.ObjectValueMust(visualizationTargetsAttrTypes, prior)}

		panel := newTestVisualization()
		panel.Targets = client.VisualizationTargets{Hosts: sorted, Tasks: sorted}
		mapVisualizationToState(panel, 12, state)

		attrs := state.Targets.Attributes()
		if got := listStrings(attrs["hosts"].(types.List)); !slices.Equal(got, sorted) {
			t.Errorf("hosts gained a member: expected the API's %v, got %v", sorted, got)
		}
		if got := listStrings(attrs["tasks"].(types.List)); !slices.Equal(got, written) {
			t.Errorf("tasks kept its members: expected %v, got %v", written, got)
		}
	})

	t.Run("no prior block (import, or an undeclared block on update) reads the API's order", func(t *testing.T) {
		for _, prior := range []types.Object{
			types.ObjectNull(visualizationTargetsAttrTypes),
			types.ObjectUnknown(visualizationTargetsAttrTypes),
		} {
			state := &dashboardVisualizationModel{Targets: prior}
			panel := newTestVisualization()
			panel.Targets = client.VisualizationTargets{Hosts: sorted}
			mapVisualizationToState(panel, 12, state)
			if got := listStrings(state.Targets.Attributes()["hosts"].(types.List)); !slices.Equal(got, sorted) {
				t.Errorf("prior %v: expected the API's %v, got %v", prior, sorted, got)
			}
		}
	})

	t.Run("an unknown kind in the plan reads the API's order", func(t *testing.T) {
		prior := map[string]attr.Value{}
		for _, k := range kinds {
			prior[k] = types.ListUnknown(types.StringType)
		}
		state := &dashboardVisualizationModel{Targets: types.ObjectValueMust(visualizationTargetsAttrTypes, prior)}
		panel := newTestVisualization()
		panel.Targets = client.VisualizationTargets{Hosts: sorted}
		mapVisualizationToState(panel, 12, state)
		attrs := state.Targets.Attributes()
		if got := listStrings(attrs["hosts"].(types.List)); !slices.Equal(got, sorted) {
			t.Errorf("expected the API's %v, got %v", sorted, got)
		}
		if l := attrs["tasks"].(types.List); l.IsUnknown() || l.IsNull() || len(l.Elements()) != 0 {
			t.Errorf("expected an empty known tasks list, got %v", l)
		}
	})
}

func setKind(t *client.VisualizationTargets, kind string, ids []string) {
	switch kind {
	case "hosts":
		t.Hosts = ids
	case "uptime_monitors":
		t.UptimeMonitors = ids
	case "tasks":
		t.Tasks = ids
	case "network_devices":
		t.NetworkDevices = ids
	case "ceph_clusters":
		t.CephClusters = ids
	case "proxmox_clusters":
		t.ProxmoxClusters = ids
	}
}

// probe_region_ids: the same regions keep the plan's or the state's order, a
// changed set and an import take the API's.
func TestMapUptimeMonitorToState_ProbeRegionIDsKeepTheirWrittenOrder(t *testing.T) {
	read := &client.UptimeMonitor{ID: "mon-uuid", ProbeRegionIDs: []int64{1, 2, 3}}

	state := &uptimeMonitorModel{ProbeRegionIDs: regionList(3, 1, 2)}
	mapUptimeMonitor(t, read, state)
	if got := listInt64s(state.ProbeRegionIDs); len(got) != 3 || got[0] != 3 || got[1] != 1 || got[2] != 2 {
		t.Errorf("expected the written [3 1 2], got %v", got)
	}

	state = &uptimeMonitorModel{ProbeRegionIDs: regionList(3, 1)}
	mapUptimeMonitor(t, read, state)
	if got := listInt64s(state.ProbeRegionIDs); len(got) != 3 || got[0] != 1 || got[2] != 3 {
		t.Errorf("a changed set must read the API's [1 2 3], got %v", got)
	}

	for _, prior := range []types.List{types.ListNull(types.Int64Type), types.ListUnknown(types.Int64Type)} {
		state = &uptimeMonitorModel{ProbeRegionIDs: prior}
		mapUptimeMonitor(t, &client.UptimeMonitor{ID: "mon-uuid", ProbeRegionIDs: []int64{2, 1}}, state)
		if got := listInt64s(state.ProbeRegionIDs); len(got) != 2 || got[0] != 2 || got[1] != 1 {
			t.Errorf("prior %v: expected the API's [2 1], got %v", prior, got)
		}
	}
}
