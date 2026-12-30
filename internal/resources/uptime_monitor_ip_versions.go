package resources

import (
	"context"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/uptimeattr"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// ipVersionsFollowState is UseStateForUnknown for ip_families and ip_version
// (#57), with the exceptions that keep it honest: the two attributes are views
// of one server-side setting, so a write can move the one the configuration
// leaves out.
//
//   - Setting ip_families moves ip_version: the API reads back a word derived
//     from the new list.
//   - Setting ip_version moves ip_families: "auto" on a monitor that checks
//     each version separately turns on every version it can check, which may
//     not be both.
//   - Moving the target (protocol, url or hostname) to an IP literal turns the
//     other version off on such a monitor.
//
// Planning the prior state through any of those would be "Provider produced
// inconsistent result after apply", so the value stays unknown when the
// configuration changes one of them. Otherwise the prior state is planned: the
// value is refreshed before every plan, so a version switched in the dashboard
// reads back without a diff, and Update, which sends only what differs from
// state, sends nothing.
type ipVersionsFollowState struct{}

var (
	_ planmodifier.String = ipVersionsFollowState{}
	_ planmodifier.Set    = ipVersionsFollowState{}
)

func (ipVersionsFollowState) Description(context.Context) string {
	return "Keeps the prior state unless the plan changes the monitor's IP versions or its target."
}

func (m ipVersionsFollowState) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (ipVersionsFollowState) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if !followsState(req.PlanValue, req.StateValue, req.ConfigValue) {
		return
	}
	if ipVersionsMayMove(ctx, req.Config, req.State, &resp.Diagnostics) {
		return
	}
	resp.PlanValue = req.StateValue
}

func (ipVersionsFollowState) PlanModifySet(ctx context.Context, req planmodifier.SetRequest, resp *planmodifier.SetResponse) {
	if !followsState(req.PlanValue, req.StateValue, req.ConfigValue) {
		return
	}
	if ipVersionsMayMove(ctx, req.Config, req.State, &resp.Diagnostics) {
		return
	}
	resp.PlanValue = req.StateValue
}

// followsState is UseStateForUnknown's own guard: only an unknown plan value
// on an existing resource, for an attribute the configuration leaves out.
func followsState(plan, state, config attr.Value) bool {
	return plan.IsUnknown() && !state.IsNull() && !config.IsUnknown()
}

// ipVersionsInputs are the attributes whose change can move the IP versions
// server-side, beside the two IP attributes themselves.
var ipVersionsInputs = []string{"ip_version", "protocol", "url", "hostname"}

// ipVersionsMayMove reports whether the configuration changes anything that
// can move the IP versions. An attribute changes when its configuration is
// unknown (it may) or set to something other than the prior state; one the
// configuration leaves out is not sent, so it changes nothing. A diagnostic
// reading either side counts as a change: unknown is the safe answer.
func ipVersionsMayMove(ctx context.Context, config tfsdk.Config, state tfsdk.State, diags *diag.Diagnostics) bool {
	var configFamilies, stateFamilies types.Set
	d := config.GetAttribute(ctx, path.Root("ip_families"), &configFamilies)
	d.Append(state.GetAttribute(ctx, path.Root("ip_families"), &stateFamilies)...)
	if d.HasError() {
		diags.Append(d...)
		return true
	}
	if configChanges(configFamilies, stateFamilies) {
		return true
	}

	return configMoves(ctx, ipVersionsInputs, config, state, diags)
}

// configMoves reports whether the configuration changes one of the named
// string attributes, in the sense of configChanges. A diagnostic reading
// either side counts as a change.
func configMoves(ctx context.Context, names []string, config tfsdk.Config, state tfsdk.State, diags *diag.Diagnostics) bool {
	for _, name := range names {
		var configValue, stateValue types.String
		d := config.GetAttribute(ctx, path.Root(name), &configValue)
		d.Append(state.GetAttribute(ctx, path.Root(name), &stateValue)...)
		if d.HasError() {
			diags.Append(d...)
			return true
		}
		if configChanges(configValue, stateValue) {
			return true
		}
	}
	return false
}

func configChanges(config, state attr.Value) bool {
	return config.IsUnknown() || (!config.IsNull() && !config.Equal(state))
}

// stringCollection is a types.Set or a types.List of strings.
type stringCollection interface {
	IsNull() bool
	IsUnknown() bool
	Elements() []attr.Value
}

// knownStrings returns the elements of a known, non-null set or list, as a
// non-nil slice even when it is empty, so the caller can send an explicit [].
func knownStrings(collection stringCollection) ([]string, bool) {
	if collection.IsNull() || collection.IsUnknown() {
		return nil, false
	}
	values := make([]string, 0, len(collection.Elements()))
	for _, elem := range collection.Elements() {
		if v, ok := elem.(types.String); ok && !v.IsNull() && !v.IsUnknown() {
			values = append(values, v.ValueString())
		}
	}
	return values, true
}

// stringSet is values as a known set, empty (never null) for a nil slice.
func stringSet(values []string) types.Set {
	elems := make([]attr.Value, 0, len(values))
	for _, v := range values {
		elems = append(elems, types.StringValue(v))
	}
	return types.SetValueMust(types.StringType, elems)
}

// computedNestedAttributes builds the resource schema of a read-only nested
// shape from its uptimeattr fields, so its type is uptimeattr.ObjectType by
// construction.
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
