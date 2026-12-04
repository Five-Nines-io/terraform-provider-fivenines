package resources

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// dnsExpectedRecordsFollowState is UseStateForUnknown for dns_expected_records
// (#108), minus the one case where the server can write the records inside
// the apply: the probe's auto-seed.
//
// A configuration that leaves the attribute out sends nothing, so the server
// keeps what it holds, and only two things ever write the records:
//
//   - a write that sends the key, which this plan does not make;
//   - Uptime::ResultProcessorJob's seed, after a dns monitor's first
//     successful check. It writes only when the stored records are empty and
//     the monitor has no DNS record event at all, and it writes once.
//
// A protocol change does not touch them (no callback clears them on a move
// out of dns), so non-empty prior records are stable and are planned as they
// are. Empty prior records on a monitor that is, or was until this plan, a dns
// monitor may be seeded by a check that lands between the refresh and the
// read-back of this apply: the provider cannot see whether the monitor already
// has an event, so the value stays unknown there. Planning [] and reading the
// seed back would fail the apply as an inconsistent result. "Was" covers a
// result of the old protocol processed after the move.
type dnsExpectedRecordsFollowState struct{}

var _ planmodifier.List = dnsExpectedRecordsFollowState{}

func (dnsExpectedRecordsFollowState) Description(context.Context) string {
	return "Keeps the prior state unless the records are empty on a dns monitor, where the first check may seed them during the apply."
}

func (m dnsExpectedRecordsFollowState) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (dnsExpectedRecordsFollowState) PlanModifyList(ctx context.Context, req planmodifier.ListRequest, resp *planmodifier.ListResponse) {
	if !followsState(req.PlanValue, req.StateValue, req.ConfigValue) {
		return
	}
	if len(req.StateValue.Elements()) > 0 {
		resp.PlanValue = req.StateValue
		return
	}
	var planProtocol, stateProtocol types.String
	d := req.Plan.GetAttribute(ctx, path.Root("protocol"), &planProtocol)
	d.Append(req.State.GetAttribute(ctx, path.Root("protocol"), &stateProtocol)...)
	if d.HasError() {
		// Unknown is the safe answer: the apply reads the value back.
		return
	}
	if planProtocol.IsUnknown() || planProtocol.ValueString() == "dns" || stateProtocol.ValueString() == "dns" {
		return
	}
	resp.PlanValue = req.StateValue
}

// knownStringList is knownStrings for a list: the elements of a known,
// non-null list, as a non-nil slice even when the list is empty, so the caller
// can send an explicit [].
func knownStringList(list types.List) ([]string, bool) {
	if list.IsNull() || list.IsUnknown() {
		return nil, false
	}
	values := make([]string, 0, len(list.Elements()))
	for _, elem := range list.Elements() {
		if v, ok := elem.(types.String); ok && !v.IsNull() && !v.IsUnknown() {
			values = append(values, v.ValueString())
		}
	}
	return values, true
}
