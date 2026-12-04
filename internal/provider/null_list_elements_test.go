package provider_test

import (
	"context"
	"sort"
	"testing"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/provider"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
)

// #97: every list, set or map a resource's configuration can set refuses a
// null element at plan time. The framework's element validators all skip a
// null by contract, so without one a null element is decoded on the way out as
// the zero value (region id 0), dropped (the apply then fails as an
// inconsistent result), or refused at apply with an error that asks the user to
// report a provider bug. This fails offline when a new attribute misses it:
// give it resources.NoNullEntries (or NoNullValues for a map).
func TestResourceSchemas_ConfigurableCollectionsRefuseANullElement(t *testing.T) {
	const (
		nullElement = "must not contain a null element" // NoNullEntries, NoNullElements
		nullValue   = "must not contain a null value"   // NoNullValues
	)
	ctx := context.Background()
	var missing []string
	checked := 0

	for _, newResource := range provider.New().Resources(ctx) {
		r := newResource()
		var meta fwresource.MetadataResponse
		r.Metadata(ctx, fwresource.MetadataRequest{ProviderTypeName: "fivenines"}, &meta)
		var resp fwresource.SchemaResponse
		r.Schema(ctx, fwresource.SchemaRequest{}, &resp)

		var walk func(prefix string, attrs map[string]schema.Attribute)
		walk = func(prefix string, attrs map[string]schema.Attribute) {
			for name, a := range attrs {
				where := prefix + name
				var descriptions []string
				switch a := a.(type) {
				case schema.ListAttribute:
					if !a.Optional && !a.Required {
						continue
					}
					for _, v := range a.Validators {
						descriptions = append(descriptions, v.Description(ctx))
					}
				case schema.SetAttribute:
					if !a.Optional && !a.Required {
						continue
					}
					for _, v := range a.Validators {
						descriptions = append(descriptions, v.Description(ctx))
					}
				case schema.MapAttribute:
					if !a.Optional && !a.Required {
						continue
					}
					for _, v := range a.Validators {
						descriptions = append(descriptions, v.Description(ctx))
					}
				case schema.SingleNestedAttribute:
					walk(where+".", a.Attributes)
					continue
				case schema.ListNestedAttribute:
					walk(where+"[*].", a.NestedObject.Attributes)
					continue
				case schema.SetNestedAttribute:
					walk(where+"[*].", a.NestedObject.Attributes)
					continue
				case schema.MapNestedAttribute:
					walk(where+"[*].", a.NestedObject.Attributes)
					continue
				default:
					continue
				}
				checked++
				refused := false
				for _, d := range descriptions {
					if d == nullElement || d == nullValue {
						refused = true
					}
				}
				if !refused {
					missing = append(missing, where)
				}
			}
		}
		walk(meta.TypeName+".", resp.Schema.Attributes)
	}

	if checked == 0 {
		t.Fatal("found no configurable list, set or map: the walk is broken")
	}
	sort.Strings(missing)
	for _, m := range missing {
		t.Errorf("%s accepts a null element: give it resources.NoNullEntries (NoNullValues for a map)", m)
	}
}
