package resources

import (
	"context"
	"regexp"
	"testing"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// The instance secrets used to refuse a blank with this regex (#7); they use
// railsBlank now, the package's one blank check (#82). Every rune is checked
// so the swap cannot have changed what a secret accepts: both are the Unicode
// White_Space property, which is Ruby's [[:space:]].
func TestRailsBlank_MatchesTheSecretValidatorItReplaced(t *testing.T) {
	nonBlank := regexp.MustCompile(`[^\s\v\p{Z}\x{85}]`)
	for r := rune(0); r <= utf8.MaxRune; r++ {
		if !utf8.ValidRune(r) {
			continue
		}
		s := string(r)
		if railsBlank(s) == nonBlank.MatchString(s) {
			t.Errorf("U+%04X: railsBlank says %v, the #7 regex says %v", r, railsBlank(s), !nonBlank.MatchString(s))
		}
	}
}

func runNotBlank(v notBlankValidator, value types.String) []string {
	resp := &validator.StringResponse{}
	v.ValidateString(context.Background(), validator.StringRequest{
		Path:        path.Root("mongodb_username"),
		ConfigValue: value,
	}, resp)
	var details []string
	for _, d := range resp.Diagnostics.Errors() {
		details = append(details, d.Summary()+": "+d.Detail())
	}
	return details
}

func TestNotBlankValidator(t *testing.T) {
	strict := notBlankValidator{detail: "stored as admin"}
	clearable := notBlankValidator{allowEmpty: true, detail: "stored as null"}

	for _, value := range []types.String{types.StringNull(), types.StringUnknown(), types.StringValue("a"),
		types.StringValue(" a "), types.StringValue("\x00")} {
		if got := runNotBlank(strict, value); got != nil {
			t.Errorf("%s: expected no error, got %q", value, got)
		}
		if got := runNotBlank(clearable, value); got != nil {
			t.Errorf("%s (clearable): expected no error, got %q", value, got)
		}
	}

	if got := runNotBlank(clearable, types.StringValue("")); got != nil {
		t.Errorf(`"" clears a clearable setting, got %q`, got)
	}
	if got := runNotBlank(strict, types.StringValue("")); len(got) != 1 {
		t.Errorf(`"" must be refused where it does not clear, got %q`, got)
	}

	for _, blank := range []string{" ", "\t\n", "\v", " ", "\u0085", " ", "　 "} {
		for _, v := range []notBlankValidator{strict, clearable} {
			got := runNotBlank(v, types.StringValue(blank))
			if len(got) != 1 {
				t.Fatalf("%q must be refused, got %q", blank, got)
			}
			// The diagnostic is the fixed detail and nothing else, so the
			// value is never echoed: the validator guards credentials.
			if got[0] != "Blank Value: "+v.detail {
				t.Errorf("%q: unexpected diagnostic %q", blank, got[0])
			}
		}
	}
}

func runListValidator(v validator.List, p path.Path, value types.List) validator.ListResponse {
	var resp validator.ListResponse
	v.ValidateList(context.Background(), validator.ListRequest{Path: p, ConfigValue: value}, &resp)
	return resp
}

// #92: `probe_region_ids = []` is refused with the reason; an unknown list is
// left for the apply, when it is known.
func TestNotEmptyList(t *testing.T) {
	v := NotEmptyList("the reason")
	p := path.Root("probe_region_ids")
	for name, tc := range map[string]struct {
		value types.List
		want  bool
	}{
		"empty":    {int64List(t), true},
		"one":      {int64List(t, 1), false},
		"null":     {types.ListNull(types.Int64Type), false},
		"unknown":  {types.ListUnknown(types.Int64Type), false},
		"unknown1": {types.ListValueMust(types.Int64Type, []attr.Value{types.Int64Unknown()}), false},
	} {
		t.Run(name, func(t *testing.T) {
			resp := runListValidator(v, p, tc.value)
			if resp.Diagnostics.HasError() != tc.want {
				t.Fatalf("expected an error: %v, got %v", tc.want, resp.Diagnostics)
			}
			if tc.want && resp.Diagnostics[0].Detail() != "the reason" {
				t.Errorf("expected the detail to be the reason, got %q", resp.Diagnostics[0].Detail())
			}
		})
	}
}

// #92: a repeated id is one diagnostic per repeated value, naming the
// attribute (Terraform does not, for a list nested in `targets`) and the id.
func TestNoRepeatedIDs(t *testing.T) {
	v := NoRepeatedIDs()
	p := path.Root("targets").AtName("hosts")
	one, two := types.StringValue("a"), types.StringValue("b")
	strList := func(elems ...attr.Value) types.List { return types.ListValueMust(types.StringType, elems) }

	resp := runListValidator(v, p, strList(two, one, two, two, one))
	if n := resp.Diagnostics.ErrorsCount(); n != 2 {
		t.Fatalf("expected one error per repeated value (2), got %d: %v", n, resp.Diagnostics)
	}
	// Each diagnostic points at the first repeat of its value: [b,a,b,b,a] at
	// indexes 2 ("b") and 4 ("a"), where Terraform shows a top-level list's error.
	for i, want := range []path.Path{p.AtListIndex(2), p.AtListIndex(4)} {
		withPath, ok := resp.Diagnostics[i].(diag.DiagnosticWithPath)
		if !ok || !withPath.Path().Equal(want) {
			t.Errorf("diagnostic %d: expected it at %s, got %v", i, want, resp.Diagnostics[i])
		}
	}
	if got, want := resp.Diagnostics[0].Detail(), `targets.hosts names "b" more than once. `+repeatedIDDetail; got != want {
		t.Errorf("detail:\n got %q\nwant %q", got, want)
	}

	for name, value := range map[string]types.List{
		"distinct":         strList(one, two),
		"empty":            strList(),
		"null":             types.ListNull(types.StringType),
		"unknown":          types.ListUnknown(types.StringType),
		"unknown elements": strList(types.StringUnknown(), types.StringUnknown()),
		"null elements":    strList(types.StringNull(), types.StringNull()),
	} {
		t.Run(name, func(t *testing.T) {
			if resp := runListValidator(v, p, value); resp.Diagnostics.HasError() {
				t.Errorf("expected no error, got %v", resp.Diagnostics)
			}
		})
	}

	resp = runListValidator(v, path.Root("probe_region_ids"), int64List(t, 3, 3))
	if !resp.Diagnostics.HasError() || resp.Diagnostics[0].Detail() != "probe_region_ids names 3 more than once. "+repeatedIDDetail {
		t.Errorf("expected the int64 repeat named, got %v", resp.Diagnostics)
	}
}

// #97: a null element in an id, number or name list is refused at plan time,
// once per attribute at its first null, with the attribute named in the
// detail (Terraform shows a nested list's error on the whole block). An
// unknown list or element is left for the apply, when it is known.
func TestNoNullEntries(t *testing.T) {
	v := NoNullEntries("a region id")
	p := path.Root("probe_region_ids")
	one := types.Int64Value(1)
	intList := func(elems ...attr.Value) types.List { return types.ListValueMust(types.Int64Type, elems) }

	resp := runListValidator(v, p, intList(one, types.Int64Null(), one, types.Int64Null()))
	if n := resp.Diagnostics.ErrorsCount(); n != 1 {
		t.Fatalf("expected one error for the attribute, got %d: %v", n, resp.Diagnostics)
	}
	withPath, ok := resp.Diagnostics[0].(diag.DiagnosticWithPath)
	if !ok || !withPath.Path().Equal(p.AtListIndex(1)) {
		t.Errorf("expected the error at the first null, %s, got %v", p.AtListIndex(1), resp.Diagnostics[0])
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

	nested := path.Root("targets").AtName("hosts")
	resp = runListValidator(NoNullEntries("an instance id"), nested,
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
			if resp := runListValidator(v, p, value); resp.Diagnostics.HasError() {
				t.Errorf("expected no error, got %v", resp.Diagnostics)
			}
		})
	}

	t.Run("set", func(t *testing.T) {
		sp := path.Root("host_ids")
		run := func(value types.Set) validator.SetResponse {
			var resp validator.SetResponse
			NoNullEntries("an instance id").ValidateSet(context.Background(),
				validator.SetRequest{Path: sp, ConfigValue: value}, &resp)
			return resp
		}
		resp := run(types.SetValueMust(types.StringType, []attr.Value{types.StringValue("a"), types.StringNull()}))
		if n := resp.Diagnostics.ErrorsCount(); n != 1 {
			t.Fatalf("expected one error, got %d: %v", n, resp.Diagnostics)
		}
		if got, wantPrefix := resp.Diagnostics[0].Detail(), "An entry of host_ids is null. Each entry of host_ids must be an instance id:"; len(got) < len(wantPrefix) || got[:len(wantPrefix)] != wantPrefix {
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
