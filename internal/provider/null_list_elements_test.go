package provider_test

import (
	"context"
	"maps"
	"slices"
	"sort"
	"testing"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/nonull"
	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/provider"
	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/resources"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// #97, #102: every list, set or map a configuration can set, in a resource or
// a data source, refuses a null element at plan time. The framework's element
// validators all skip a null by contract, so without one a null element is
// decoded on the way out as the zero value (region id 0), dropped (the apply
// then fails as an inconsistent result), sent as JSON null, or refused at
// apply (or, in a data source, at read) with an error that asks the user to
// report a provider bug. These fail offline when a new attribute misses it:
// give it resources.NoNullEntries or nonull.Entries (NoNullValues for a map
// of scalars, nonull.ListValues for a map of lists).

// collection is a configurable list, set or map attribute: where it is, the
// descriptions of its validators, and what its elements are.
type collection struct {
	where        string
	descriptions []string
	elements     elementKind
}

// elementKind is what a collection holds: scalars or objects, lists (a map of
// lists), or other collections (a set or a map in a map).
type elementKind int

const (
	scalarElements elementKind = iota
	listElements
	otherCollectionElements
)

// refusesANull reports whether c carries a validator refusing a null. A
// collection of lists needs nonull.ListValues, which also looks inside each
// value: NoNullValues or Entries there would refuse `{ k = null }` and let
// `{ k = ["a", null] }` through to a read that fails. A collection of sets or
// maps has nothing to satisfy it yet: ListValues looks inside a list only, so
// it would pass `{ k = toset(["a", null]) }` through (the adversarial review
// of #102). Such an attribute needs a validator that looks inside its values.
func refusesANull(c collection) bool {
	for _, d := range c.descriptions {
		switch c.elements {
		case listElements:
			if d == nonull.ListValuesDescription {
				return true
			}
		case scalarElements:
			if d == nonull.ListValuesDescription || d == nonull.ElementDescription || d == nonull.ValueDescription {
				return true
			}
		}
	}
	return false
}

// elementsOf classifies elem, a collection's element type. nil (a nested
// attribute's objects) is a scalar here. A list counts only as the framework's
// own list type, the one nonull.ListValues reads.
func elementsOf(elem attr.Type) elementKind {
	if _, ok := elem.(types.ListType); ok {
		return listElements
	}
	if _, ok := elem.(attr.TypeWithElementType); ok {
		return otherCollectionElements
	}
	return scalarElements
}

func describe[V interface{ Description(context.Context) string }](ctx context.Context, validators []V) []string {
	out := make([]string, 0, len(validators))
	for _, v := range validators {
		out = append(out, v.Description(ctx))
	}
	return out
}

// resourceCollections walks a resource schema: every attribute, inside nested
// attributes (a list, set or map of objects is itself a collection that can
// hold a null object) and inside blocks (a block is never null, its
// attributes can be anything).
func resourceCollections(ctx context.Context, prefix string, attrs map[string]rschema.Attribute, blocks map[string]rschema.Block) []collection {
	var out []collection
	add := func(where string, configurable bool, descriptions []string, elem attr.Type) {
		if configurable {
			out = append(out, collection{where, descriptions, elementsOf(elem)})
		}
	}
	for name, a := range attrs {
		where := prefix + name
		configurable := a.IsOptional() || a.IsRequired()
		switch a := a.(type) {
		case rschema.ListAttribute:
			add(where, configurable, describe(ctx, a.Validators), a.ElementType)
		case rschema.SetAttribute:
			add(where, configurable, describe(ctx, a.Validators), a.ElementType)
		case rschema.MapAttribute:
			add(where, configurable, describe(ctx, a.Validators), a.ElementType)
		case rschema.SingleNestedAttribute:
			out = append(out, resourceCollections(ctx, where+".", a.Attributes, nil)...)
		case rschema.ListNestedAttribute:
			add(where, configurable, describe(ctx, a.Validators), nil)
			out = append(out, resourceCollections(ctx, where+"[*].", a.NestedObject.Attributes, nil)...)
		case rschema.SetNestedAttribute:
			add(where, configurable, describe(ctx, a.Validators), nil)
			out = append(out, resourceCollections(ctx, where+"[*].", a.NestedObject.Attributes, nil)...)
		case rschema.MapNestedAttribute:
			add(where, configurable, describe(ctx, a.Validators), nil)
			out = append(out, resourceCollections(ctx, where+"[*].", a.NestedObject.Attributes, nil)...)
		}
	}
	for name, b := range blocks {
		where := prefix + name
		switch b := b.(type) {
		case rschema.SingleNestedBlock:
			out = append(out, resourceCollections(ctx, where+".", b.Attributes, b.Blocks)...)
		case rschema.ListNestedBlock:
			out = append(out, resourceCollections(ctx, where+"[*].", b.NestedObject.Attributes, b.NestedObject.Blocks)...)
		case rschema.SetNestedBlock:
			out = append(out, resourceCollections(ctx, where+"[*].", b.NestedObject.Attributes, b.NestedObject.Blocks)...)
		}
	}
	return out
}

// dataSourceCollections is resourceCollections for a data source schema.
func dataSourceCollections(ctx context.Context, prefix string, attrs map[string]dschema.Attribute, blocks map[string]dschema.Block) []collection {
	var out []collection
	add := func(where string, configurable bool, descriptions []string, elem attr.Type) {
		if configurable {
			out = append(out, collection{where, descriptions, elementsOf(elem)})
		}
	}
	for name, a := range attrs {
		where := prefix + name
		configurable := a.IsOptional() || a.IsRequired()
		switch a := a.(type) {
		case dschema.ListAttribute:
			add(where, configurable, describe(ctx, a.Validators), a.ElementType)
		case dschema.SetAttribute:
			add(where, configurable, describe(ctx, a.Validators), a.ElementType)
		case dschema.MapAttribute:
			add(where, configurable, describe(ctx, a.Validators), a.ElementType)
		case dschema.SingleNestedAttribute:
			out = append(out, dataSourceCollections(ctx, where+".", a.Attributes, nil)...)
		case dschema.ListNestedAttribute:
			add(where, configurable, describe(ctx, a.Validators), nil)
			out = append(out, dataSourceCollections(ctx, where+"[*].", a.NestedObject.Attributes, nil)...)
		case dschema.SetNestedAttribute:
			add(where, configurable, describe(ctx, a.Validators), nil)
			out = append(out, dataSourceCollections(ctx, where+"[*].", a.NestedObject.Attributes, nil)...)
		case dschema.MapNestedAttribute:
			add(where, configurable, describe(ctx, a.Validators), nil)
			out = append(out, dataSourceCollections(ctx, where+"[*].", a.NestedObject.Attributes, nil)...)
		}
	}
	for name, b := range blocks {
		where := prefix + name
		switch b := b.(type) {
		case dschema.SingleNestedBlock:
			out = append(out, dataSourceCollections(ctx, where+".", b.Attributes, b.Blocks)...)
		case dschema.ListNestedBlock:
			out = append(out, dataSourceCollections(ctx, where+"[*].", b.NestedObject.Attributes, b.NestedObject.Blocks)...)
		case dschema.SetNestedBlock:
			out = append(out, dataSourceCollections(ctx, where+"[*].", b.NestedObject.Attributes, b.NestedObject.Blocks)...)
		}
	}
	return out
}

func expectNullRefused(t *testing.T, collections []collection, fix string) {
	t.Helper()
	if len(collections) == 0 {
		t.Fatal("found no configurable list, set or map: the walk is broken")
	}
	var missing []string
	for _, c := range collections {
		if !refusesANull(c) {
			missing = append(missing, c.where)
		}
	}
	sort.Strings(missing)
	for _, m := range missing {
		t.Errorf("%s accepts a null element: give it %s", m, fix)
	}
}

func TestResourceSchemas_ConfigurableCollectionsRefuseANullElement(t *testing.T) {
	ctx := context.Background()
	var all []collection
	for _, newResource := range provider.New().Resources(ctx) {
		r := newResource()
		var meta fwresource.MetadataResponse
		r.Metadata(ctx, fwresource.MetadataRequest{ProviderTypeName: "fivenines"}, &meta)
		var resp fwresource.SchemaResponse
		r.Schema(ctx, fwresource.SchemaRequest{}, &resp)
		all = append(all, resourceCollections(ctx, meta.TypeName+".", resp.Schema.Attributes, resp.Schema.Blocks)...)
	}
	expectNullRefused(t, all, "resources.NoNullEntries (NoNullValues for a map)")
}

func TestDataSourceSchemas_ConfigurableCollectionsRefuseANullElement(t *testing.T) {
	ctx := context.Background()
	var all []collection
	for _, newDataSource := range provider.New().DataSources(ctx) {
		d := newDataSource()
		var meta datasource.MetadataResponse
		d.Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: "fivenines"}, &meta)
		var resp datasource.SchemaResponse
		d.Schema(ctx, datasource.SchemaRequest{}, &resp)
		all = append(all, dataSourceCollections(ctx, "data."+meta.TypeName+".", resp.Schema.Attributes, resp.Schema.Blocks)...)
	}
	expectNullRefused(t, all, "nonull.Entries (nonull.ListValues for a map of lists)")
}

// No schema has a block or a configurable map of objects today, so the guards
// above would pass over a broken branch of the walk. This pins each branch on
// a schema that has them all.
func TestSchemaWalk_SeesNestedCollectionsAndBlocks(t *testing.T) {
	ctx := context.Background()
	str := rschema.StringAttribute{Optional: true}
	list := func() rschema.ListAttribute {
		return rschema.ListAttribute{Optional: true, ElementType: types.StringType}
	}
	resourceSchema := rschema.Schema{
		Attributes: map[string]rschema.Attribute{
			"computed": rschema.ListAttribute{Computed: true, ElementType: types.StringType},
			"guarded": rschema.ListAttribute{Optional: true, ElementType: types.StringType,
				Validators: []validator.List{nonull.Entries("an id")}},
			"single": rschema.SingleNestedAttribute{Optional: true,
				Attributes: map[string]rschema.Attribute{"tags": list()}},
			"list_nested": rschema.ListNestedAttribute{Optional: true,
				NestedObject: rschema.NestedAttributeObject{Attributes: map[string]rschema.Attribute{"tags": list(), "name": str}}},
			"set_nested": rschema.SetNestedAttribute{Required: true,
				NestedObject: rschema.NestedAttributeObject{Attributes: map[string]rschema.Attribute{"tags": list()}}},
			"map_nested": rschema.MapNestedAttribute{Optional: true,
				NestedObject: rschema.NestedAttributeObject{Attributes: map[string]rschema.Attribute{"tags": list()}}},
		},
		Blocks: map[string]rschema.Block{
			"single_block": rschema.SingleNestedBlock{
				Attributes: map[string]rschema.Attribute{"tags": list()},
				Blocks: map[string]rschema.Block{"inner": rschema.ListNestedBlock{
					NestedObject: rschema.NestedBlockObject{Attributes: map[string]rschema.Attribute{"tags": list()}}}},
			},
			"list_block": rschema.ListNestedBlock{
				NestedObject: rschema.NestedBlockObject{Attributes: map[string]rschema.Attribute{"tags": list()}}},
			"set_block": rschema.SetNestedBlock{
				NestedObject: rschema.NestedBlockObject{Attributes: map[string]rschema.Attribute{
					"labels": rschema.MapAttribute{Optional: true, ElementType: types.StringType}}}},
		},
	}
	want := []string{
		"r.list_block[*].tags", "r.list_nested", "r.list_nested[*].tags", "r.map_nested",
		"r.map_nested[*].tags", "r.set_block[*].labels", "r.set_nested", "r.set_nested[*].tags",
		"r.single.tags", "r.single_block.inner[*].tags", "r.single_block.tags",
	}
	unguarded := func(collections []collection) []string {
		var out []string
		for _, c := range collections {
			if !refusesANull(c) {
				out = append(out, c.where)
			}
		}
		sort.Strings(out)
		return out
	}
	if got := unguarded(resourceCollections(ctx, "r.", resourceSchema.Attributes, resourceSchema.Blocks)); !slices.Equal(got, want) {
		t.Errorf("resource walk:\n got %v\nwant %v", got, want)
	}

	dlist := func() dschema.ListAttribute {
		return dschema.ListAttribute{Optional: true, ElementType: types.StringType}
	}
	dataSourceSchema := dschema.Schema{
		Attributes: map[string]dschema.Attribute{
			"computed": dschema.ListAttribute{Computed: true, ElementType: types.StringType},
			"guarded": dschema.ListAttribute{Optional: true, ElementType: types.StringType,
				Validators: []validator.List{nonull.Entries("an id")}},
			"single": dschema.SingleNestedAttribute{Optional: true,
				Attributes: map[string]dschema.Attribute{"tags": dlist()}},
			"list_nested": dschema.ListNestedAttribute{Optional: true,
				NestedObject: dschema.NestedAttributeObject{Attributes: map[string]dschema.Attribute{"tags": dlist()}}},
			"set_nested": dschema.SetNestedAttribute{Required: true,
				NestedObject: dschema.NestedAttributeObject{Attributes: map[string]dschema.Attribute{"tags": dlist()}}},
			"map_nested": dschema.MapNestedAttribute{Optional: true,
				NestedObject: dschema.NestedAttributeObject{Attributes: map[string]dschema.Attribute{"tags": dlist()}}},
		},
		Blocks: map[string]dschema.Block{
			"single_block": dschema.SingleNestedBlock{
				Attributes: map[string]dschema.Attribute{"tags": dlist()},
				Blocks: map[string]dschema.Block{"inner": dschema.ListNestedBlock{
					NestedObject: dschema.NestedBlockObject{Attributes: map[string]dschema.Attribute{"tags": dlist()}}}},
			},
			"list_block": dschema.ListNestedBlock{
				NestedObject: dschema.NestedBlockObject{Attributes: map[string]dschema.Attribute{"tags": dlist()}}},
			"set_block": dschema.SetNestedBlock{
				NestedObject: dschema.NestedBlockObject{Attributes: map[string]dschema.Attribute{
					"labels": dschema.MapAttribute{Optional: true, ElementType: types.StringType}}}},
		},
	}
	if got := unguarded(dataSourceCollections(ctx, "r.", dataSourceSchema.Attributes, dataSourceSchema.Blocks)); !slices.Equal(got, want) {
		t.Errorf("data source walk:\n got %v\nwant %v", got, want)
	}
}

// A map of lists needs nonull.ListValues (the testing review of #102): a
// validator refusing only a null value, like resources.NoNullValues, would
// let `{ device = ["sda", null] }` through to a read that fails, and used to
// satisfy the guard because it shares the "null value" description. And
// ListValues satisfies it on a map of lists only: on a map of sets it would
// check nothing inside a value.
func TestSchemaWalk_MapOfListsNeedsListValues(t *testing.T) {
	ctx := context.Background()
	listOfStrings := types.ListType{ElemType: types.StringType}
	attrs := map[string]dschema.Attribute{
		"only_values": dschema.MapAttribute{Optional: true, ElementType: listOfStrings,
			Validators: []validator.Map{resources.NoNullValues()}},
		"list_values": dschema.MapAttribute{Optional: true, ElementType: listOfStrings,
			Validators: []validator.Map{nonull.ListValues("a list of label values", "a label value")}},
		"scalars": dschema.MapAttribute{Optional: true, ElementType: types.StringType,
			Validators: []validator.Map{resources.NoNullValues()}},
		// ListValues looks inside a list only, so it guards no map of sets.
		"set_values": dschema.MapAttribute{Optional: true, ElementType: types.SetType{ElemType: types.StringType},
			Validators: []validator.Map{nonull.ListValues("a set of label values", "a label value")}},
	}
	got := map[string]bool{}
	for _, c := range dataSourceCollections(ctx, "", attrs, nil) {
		got[c.where] = refusesANull(c)
	}
	want := map[string]bool{"only_values": false, "list_values": true, "scalars": true, "set_values": false}
	if !maps.Equal(got, want) {
		t.Errorf("guarded: got %v, want %v", got, want)
	}
}
