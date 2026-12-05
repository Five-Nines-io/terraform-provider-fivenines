package nonull

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func runList(v validator.List, p path.Path, value types.List) validator.ListResponse {
	var resp validator.ListResponse
	v.ValidateList(context.Background(), validator.ListRequest{Path: p, ConfigValue: value}, &resp)
	return resp
}

func runMap(v validator.Map, p path.Path, value types.Map) validator.MapResponse {
	var resp validator.MapResponse
	v.ValidateMap(context.Background(), validator.MapRequest{Path: p, ConfigValue: value}, &resp)
	return resp
}

func pathOf(t *testing.T, d diag.Diagnostic) path.Path {
	t.Helper()
	withPath, ok := d.(diag.DiagnosticWithPath)
	if !ok {
		t.Fatalf("expected a diagnostic with a path, got %v", d)
	}
	return withPath.Path()
}

// #97: a null element in an id, number or name list is refused at plan time,
// once per attribute at its first null, with the attribute named in the
// detail (Terraform shows a nested list's error on the whole block). An
// unknown list or element is left for the apply, when it is known.
func TestEntries(t *testing.T) {
	v := Entries("a region id")
	p := path.Root("probe_region_ids")
	one := types.Int64Value(1)
	intList := func(elems ...attr.Value) types.List { return types.ListValueMust(types.Int64Type, elems) }

	resp := runList(v, p, intList(one, types.Int64Null(), one, types.Int64Null()))
	if n := resp.Diagnostics.ErrorsCount(); n != 1 {
		t.Fatalf("expected one error for the attribute, got %d: %v", n, resp.Diagnostics)
	}
	if got := pathOf(t, resp.Diagnostics[0]); !got.Equal(p.AtListIndex(1)) {
		t.Errorf("expected the error at the first null, %s, got %s", p.AtListIndex(1), got)
	}
	want := "probe_region_ids[1] is null (and 1 more null entries). Each entry of probe_region_ids must be " +
		"a region id: write it there, or leave the entry out. A module variable or a for expression that " +
		"yields null is the usual source, and [for v in <list> : v if v != null] filters the nulls out."
	if got := resp.Diagnostics[0].Detail(); got != want {
		t.Errorf("detail:\n got %q\nwant %q", got, want)
	}
	if got := resp.Diagnostics[0].Summary(); got != "Null Element" {
		t.Errorf("summary: got %q", got)
	}
	if got := v.Description(context.Background()); got != ElementDescription {
		t.Errorf("description: got %q, the schema-walk guards look for %q", got, ElementDescription)
	}

	nested := path.Root("targets").AtName("hosts")
	resp = runList(Entries("an instance id"), nested,
		types.ListValueMust(types.StringType, []attr.Value{types.StringNull()}))
	if !resp.Diagnostics.HasError() ||
		!regexp.MustCompile(`^targets\.hosts\[0\] is null\. Each entry of targets\.hosts must be an instance id:`).
			MatchString(resp.Diagnostics[0].Detail()) {
		t.Errorf("expected the nested list named, got %v", resp.Diagnostics)
	}

	for name, value := range map[string]types.List{
		"no null":          intList(one, types.Int64Value(2)),
		"empty":            intList(),
		"null":             types.ListNull(types.Int64Type),
		"unknown":          types.ListUnknown(types.Int64Type),
		"unknown elements": intList(types.Int64Unknown(), one),
	} {
		t.Run(name, func(t *testing.T) {
			if resp := runList(v, p, value); resp.Diagnostics.HasError() {
				t.Errorf("expected no error, got %v", resp.Diagnostics)
			}
		})
	}

	t.Run("set", func(t *testing.T) {
		sp := path.Root("host_ids")
		run := func(value types.Set) validator.SetResponse {
			var resp validator.SetResponse
			Entries("an instance id").ValidateSet(context.Background(),
				validator.SetRequest{Path: sp, ConfigValue: value}, &resp)
			return resp
		}
		resp := run(types.SetValueMust(types.StringType, []attr.Value{types.StringValue("a"), types.StringNull()}))
		if n := resp.Diagnostics.ErrorsCount(); n != 1 {
			t.Fatalf("expected one error, got %d: %v", n, resp.Diagnostics)
		}
		if got, wantPrefix := resp.Diagnostics[0].Detail(), "An entry of host_ids is null. Each entry of host_ids must be an instance id:"; !strings.HasPrefix(got, wantPrefix) {
			t.Errorf("detail: got %q", got)
		}
		for name, value := range map[string]types.Set{
			"no null":         types.SetValueMust(types.StringType, []attr.Value{types.StringValue("a")}),
			"null":            types.SetNull(types.StringType),
			"unknown":         types.SetUnknown(types.StringType),
			"unknown element": types.SetValueMust(types.StringType, []attr.Value{types.StringUnknown()}),
		} {
			t.Run(name, func(t *testing.T) {
				if resp := run(value); resp.Diagnostics.HasError() {
					t.Errorf("expected no error, got %v", resp.Diagnostics)
				}
			})
		}
	})
}

// #102: in a map of lists (fivenines_metric_query filters / exclude) a null
// value used to be sent as JSON null, and a null inside a value's list failed
// the read with an error asking to report a provider bug. Both are refused,
// one diagnostic per offending key, in key order.
func TestListValues(t *testing.T) {
	v := ListValues("a list of label values", "a label value")
	p := path.Root("filters")
	strList := func(elems ...attr.Value) attr.Value { return types.ListValueMust(types.StringType, elems) }
	mapOf := func(elems map[string]attr.Value) types.Map {
		return types.MapValueMust(types.ListType{ElemType: types.StringType}, elems)
	}
	sda := types.StringValue("sda")

	resp := runMap(v, p, mapOf(map[string]attr.Value{
		"device":    types.ListNull(types.StringType),
		"mount":     strList(sda, types.StringNull(), types.StringNull()),
		"container": strList(sda),
	}))
	if n := resp.Diagnostics.ErrorsCount(); n != 2 {
		t.Fatalf("expected one error per offending key, got %d: %v", n, resp.Diagnostics)
	}
	if got := pathOf(t, resp.Diagnostics[0]); !got.Equal(p.AtMapKey("device")) {
		t.Errorf("first error: expected it at %s, got %s", p.AtMapKey("device"), got)
	}
	wantValue := `filters["device"] is null. Each value of filters must be a list of label values: write one ` +
		`there ([] for an empty one), or leave the key out. A module variable or a for expression that yields ` +
		`null is the usual source, and {for k, v in <map> : k => v if v != null} filters the nulls out.`
	if got := resp.Diagnostics[0].Detail(); got != wantValue {
		t.Errorf("null value detail:\n got %q\nwant %q", got, wantValue)
	}
	if got := resp.Diagnostics[0].Summary(); got != "Null Value" {
		t.Errorf("null value summary: got %q", got)
	}
	if got := pathOf(t, resp.Diagnostics[1]); !got.Equal(p.AtMapKey("mount").AtListIndex(1)) {
		t.Errorf("second error: expected it at %s, got %s", p.AtMapKey("mount").AtListIndex(1), got)
	}
	wantElement := `filters["mount"][1] is null (and 1 more null entries). Each entry of filters["mount"] ` +
		`must be a label value: write it there, or leave the entry out.`
	if got := resp.Diagnostics[1].Detail(); !strings.HasPrefix(got, wantElement) {
		t.Errorf("null element detail:\n got %q\nwant prefix %q", got, wantElement)
	}
	if got := v.Description(context.Background()); got != ListValuesDescription {
		t.Errorf("description: got %q, the schema-walk guards look for %q", got, ListValuesDescription)
	}

	for name, value := range map[string]types.Map{
		"no null":         mapOf(map[string]attr.Value{"device": strList(sda)}),
		"empty":           mapOf(map[string]attr.Value{}),
		"empty list":      mapOf(map[string]attr.Value{"device": strList()}),
		"null":            types.MapNull(types.ListType{ElemType: types.StringType}),
		"unknown":         types.MapUnknown(types.ListType{ElemType: types.StringType}),
		"unknown value":   mapOf(map[string]attr.Value{"device": types.ListUnknown(types.StringType)}),
		"unknown element": mapOf(map[string]attr.Value{"device": strList(types.StringUnknown(), sda)}),
	} {
		t.Run(name, func(t *testing.T) {
			if resp := runMap(v, p, value); resp.Diagnostics.HasError() {
				t.Errorf("expected no error, got %v", resp.Diagnostics)
			}
		})
	}
}
