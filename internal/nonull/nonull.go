// Package nonull holds the validators that refuse a null element in a list,
// a set or a map a configuration can set, shared by the resources and the
// data sources so both name the attribute the same way (#97, #102).
//
// The framework's element validators (ValueStringsAre and the like) all skip a
// null by contract, so nothing else catches one. Left through, a null element
// is decoded on the way out as the zero value (region id 0, status code 0, an
// empty section name), dropped (so the API reads back a list the plan did not
// promise, and the apply fails as an inconsistent result), sent as JSON null,
// or refused at apply (at read, in a data source) by the framework with an
// error asking the user to report a provider bug. A literal null is rare; a
// module variable or a `for` expression that yields one is not.
//
// One diagnostic per list, at its first null, whatever the count: a generated
// list can be long. The detail names the attribute itself because for a list
// nested in an object attribute (a visualization's `targets.hosts`) Terraform
// points the diagnostic at the whole block. An unknown collection or element
// (another resource's output) passes: it is checked once known, when Terraform
// plans the resource again during the apply.
package nonull

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// ElementDescription is the description of Entries. The schema-walk guards
// look for it, ValueDescription or ListValuesDescription on every
// configurable collection.
const ElementDescription = "must not contain a null element"

// ValueDescription is the description of a validator refusing a null value in
// a map of scalars (resources.NoNullValues).
const ValueDescription = "must not contain a null value"

// ListValuesDescription is the description of ListValues. It differs from
// ValueDescription because it says more: the guards require it on a map whose
// values are lists, where refusing a null value alone would let a null inside
// a value through.
const ListValuesDescription = "must not contain a null value, or a null element in a value"

// EntriesValidator refuses a known null element in a list or a set whose
// entries are ids, numbers, names or objects, where nothing could make a null
// mean anything.
type EntriesValidator struct {
	// entry names what each element holds, with its article: "a region id".
	entry string
}

// Entries returns a validator, for a list or a set, refusing a null element.
// entry names what each element must be, with its article ("a region id", "a
// status code"): the diagnostic says to write one.
func Entries(entry string) EntriesValidator {
	return EntriesValidator{entry: entry}
}

func (v EntriesValidator) Description(_ context.Context) string {
	return ElementDescription
}

func (v EntriesValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v EntriesValidator) detail(where string, nulls int, attribute string) string {
	more := ""
	if nulls > 1 {
		more = fmt.Sprintf(" (and %d more null entries)", nulls-1)
	}
	return fmt.Sprintf("%s is null%s. Each entry of %s must be %s: write it there, or leave the entry "+
		"out. A module variable or a for expression that yields null is the usual source, and "+
		"[for v in <list> : v if v != null] filters the nulls out.", where, more, attribute, v.entry)
}

// check reports the first null of a known list at p, if there is one.
func (v EntriesValidator) check(p path.Path, list types.List) (at path.Path, detail string, found bool) {
	if list.IsNull() || list.IsUnknown() {
		return path.Path{}, "", false
	}
	first, nulls := -1, 0
	for i, elem := range list.Elements() {
		if elem.IsNull() {
			if first < 0 {
				first = i
			}
			nulls++
		}
	}
	if nulls == 0 {
		return path.Path{}, "", false
	}
	at = p.AtListIndex(first)
	return at, v.detail(at.String(), nulls, p.String()), true
}

func (v EntriesValidator) ValidateList(_ context.Context, req validator.ListRequest, resp *validator.ListResponse) {
	if at, detail, found := v.check(req.Path, req.ConfigValue); found {
		resp.Diagnostics.AddAttributeError(at, "Null Element", detail)
	}
}

func (v EntriesValidator) ValidateSet(_ context.Context, req validator.SetRequest, resp *validator.SetResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	// A set holds at most one null: Terraform collapses equal elements.
	for _, elem := range req.ConfigValue.Elements() {
		if elem.IsNull() {
			resp.Diagnostics.AddAttributeError(req.Path.AtSetValue(elem), "Null Element",
				v.detail("An entry of "+req.Path.String(), 1, req.Path.String()))
			return
		}
	}
}

// ListValuesValidator refuses, in a map of lists, a null value and a null
// element inside a value's list.
type ListValuesValidator struct {
	// list names what each value holds, with its article: "a list of label
	// values".
	list    string
	entries EntriesValidator
}

// ListValues returns a validator, for a map whose values are lists, refusing a
// null value and a null element in a value. list names what each value must
// be ("a list of label values"), entry what each element of it must be ("a
// label value").
func ListValues(list, entry string) ListValuesValidator {
	return ListValuesValidator{list: list, entries: Entries(entry)}
}

func (v ListValuesValidator) Description(_ context.Context) string {
	return ListValuesDescription
}

func (v ListValuesValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

// ValidateMap reports each key whose value is null or holds a null, in key
// order so the diagnostics come out the same on every run. A map is keyed by
// names (label names, here), so it stays short.
func (v ListValuesValidator) ValidateMap(_ context.Context, req validator.MapRequest, resp *validator.MapResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	elems := req.ConfigValue.Elements()
	for _, key := range slices.Sorted(maps.Keys(elems)) {
		at := req.Path.AtMapKey(key)
		elem := elems[key]
		if elem.IsNull() {
			resp.Diagnostics.AddAttributeError(at, "Null Value", fmt.Sprintf(
				"%s is null. Each value of %s must be %s: write one there ([] for an empty one), or "+
					"leave the key out. A "+
					"module variable or a for expression that yields null is the usual source, and "+
					"{for k, v in <map> : k => v if v != null} filters the nulls out.", at, req.Path, v.list))
			continue
		}
		list, ok := elem.(types.List)
		if !ok {
			continue
		}
		if where, detail, found := v.entries.check(at, list); found {
			resp.Diagnostics.AddAttributeError(where, "Null Element", detail)
		}
	}
}
