package datasources

import (
	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/uptimeattr"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// computedNestedAttributes is the data source twin of the resource's builder
// of the same name: the schema of a read-only uptime monitor shape, whose type
// is uptimeattr.ObjectType by construction.
func computedNestedAttributes(fields []uptimeattr.Field) map[string]schema.Attribute {
	attrs := make(map[string]schema.Attribute, len(fields))
	for _, f := range fields {
		switch f.Kind {
		case uptimeattr.Bool:
			attrs[f.Name] = schema.BoolAttribute{Description: f.Description, Computed: true}
		case uptimeattr.Int64:
			attrs[f.Name] = schema.Int64Attribute{Description: f.Description, Computed: true}
		case uptimeattr.StringList:
			attrs[f.Name] = schema.ListAttribute{Description: f.Description, Computed: true, ElementType: types.StringType}
		case uptimeattr.Object:
			attrs[f.Name] = schema.SingleNestedAttribute{
				Description: f.Description,
				Computed:    true,
				Attributes:  computedNestedAttributes(f.Fields),
			}
		case uptimeattr.ObjectList:
			attrs[f.Name] = schema.ListNestedAttribute{
				Description:  f.Description,
				Computed:     true,
				NestedObject: schema.NestedAttributeObject{Attributes: computedNestedAttributes(f.Fields)},
			}
		default:
			attrs[f.Name] = schema.StringAttribute{Description: f.Description, Computed: true}
		}
	}
	return attrs
}
