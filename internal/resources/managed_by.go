package resources

import (
	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
)

// managedByAttribute is the `managed_by` attribute of every resource that owns
// an alert (fivenines_workflow, and fivenines_alert after it): Computed, read
// back from the API, with "terraform" as its schema default. The resource sends
// client.TerraformManaged() on its create and on every update.
//
// The default is what marks an alert written before the resource sent the
// field, or imported, or whose mark an API write cleared, without a perpetual
// plan: the framework applies a default to the proposed state before it diffs
// it against the prior state, so a refresh that reads null plans one in-place
// update (`+ managed_by = "terraform"`) and the read after it agrees. Because
// that diff is found where every other diff is, the framework also marks the
// resource's other Computed values (updated_at among them) unknown for that
// update, which a plan modifier setting the value afterwards would not do: the
// update would then move updated_at under a plan that promised it unchanged, an
// inconsistent result. A marked alert plans nothing.
func managedByAttribute() schema.StringAttribute {
	return schema.StringAttribute{
		Description: "What manages this alert from outside the dashboard: always \"terraform\" once applied. The provider sends it on create and on every update, so the dashboard marks the alert \"Managed by Terraform\" and asks before an edit there (the next apply overwrites it). An alert that is not marked yet (created by an earlier provider version, imported, or cleared through the API) plans a one-time in-place update that marks it. A label, never a permission.",
		Computed:    true,
		Default:     stringdefault.StaticString(client.ManagedByTerraform),
	}
}
