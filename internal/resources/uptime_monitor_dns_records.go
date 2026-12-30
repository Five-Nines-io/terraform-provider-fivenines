package resources

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// dnsExpectedRecordsFollowState is UseStateForUnknown for dns_expected_records
// (#108), minus the cases where the server can write the records inside the
// apply though the configuration leaves the attribute out and sends nothing:
//
//   - The protocol changes, or the name or the record type of a dns monitor
//     (#114). Records that its first check filled in belong to the name that
//     was checked: the PATCH forgets them, and the new name's first check
//     fills them in again. Records a client wrote are kept. The provider
//     cannot tell the two apart, so the value stays unknown for both.
//   - The records of a dns monitor are empty: its first successful check may
//     land between the refresh and the read-back of this apply and fill them
//     in. The provider cannot see whether that check already ran.
//
// Planning the prior state there would be "Provider produced inconsistent
// result after apply". Otherwise nothing else writes them, and the prior state
// is planned. Under ignore_changes the prior state is the configuration, which
// no modifier may change: Update hands it back.
type dnsExpectedRecordsFollowState struct{}

var _ planmodifier.List = dnsExpectedRecordsFollowState{}

func (dnsExpectedRecordsFollowState) Description(context.Context) string {
	return "Keeps the prior state unless the plan changes the protocol, or the monitor is a dns one whose hostname or record type changes or whose records are empty: the server or the first check may then write them during the apply."
}

func (m dnsExpectedRecordsFollowState) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (dnsExpectedRecordsFollowState) PlanModifyList(ctx context.Context, req planmodifier.ListRequest, resp *planmodifier.ListResponse) {
	if !followsState(req.PlanValue, req.StateValue, req.ConfigValue) {
		return
	}
	if configMoves(ctx, []string{"protocol"}, req.Config, req.State, &resp.Diagnostics) {
		return
	}
	// The protocol does not change here: the state's is the plan's.
	var protocol types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("protocol"), &protocol)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if protocol.ValueString() == "dns" && (len(req.StateValue.Elements()) == 0 ||
		configMoves(ctx, []string{"hostname", "dns_record_type"}, req.Config, req.State, &resp.Diagnostics)) {
		return
	}
	resp.PlanValue = req.StateValue
}
