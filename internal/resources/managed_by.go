package resources

import (
	"fmt"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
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
		Description: "What manages this alert from outside the dashboard: always \"terraform\" once applied. The provider sends it on create and on every update, so the dashboard marks the alert \"Managed by Terraform\" and asks before an edit there (the next apply overwrites it). An alert that is not marked yet (created by an earlier provider version, imported, or cleared through the API) plans a one-time in-place update that marks it, which needs a token allowed to update that alert. A label, never a permission.",
		Computed:    true,
		Default:     stringdefault.StaticString(client.ManagedByTerraform),
	}
}

// managedByNotKept is the error for an update that sent managed_by =
// "terraform" and read back anything else, where `got` is the mark the server
// answered after the write. Without it the plan's "terraform" meets the
// server's null and Terraform aborts with an opaque "Provider produced
// inconsistent result after apply", on every apply, since each refresh plans
// the marking again. Two causes reach it: an API that predates the field (Rails
// `permit` drops an unknown key without a word), or another client clearing
// the mark between the write and the read. `subject` names the alert
// ("Workflow 42"). A create warns instead (managedByNotKeptOnCreate).
func managedByNotKept(subject string, got *string) diag.Diagnostics {
	var diags diag.Diagnostics
	if detail, kept := managedByReadBack(subject, got); !kept {
		diags.AddAttributeError(path.Root("managed_by"), "Managed-by mark not kept",
			detail+" Apply again once the API keeps it.")
	}
	return diags
}

// managedByNotKeptOnCreate is the create-side counterpart, a warning: an error
// on create taints the resource, and a taint over a label would archive and
// recreate a working alert at every apply against an API that drops the field.
// The caller records the planned mark instead, so the next refresh reads the
// server's answer and the marking update reports managedByNotKept in place.
func managedByNotKeptOnCreate(subject string, got *string) diag.Diagnostics {
	var diags diag.Diagnostics
	if detail, kept := managedByReadBack(subject, got); !kept {
		diags.AddAttributeWarning(path.Root("managed_by"), "Managed-by mark not kept",
			detail+" The alert is kept as created; the next plan shows the marking update again.")
	}
	return diags
}

func managedByReadBack(subject string, got *string) (string, bool) {
	if got != nil && *got == client.ManagedByTerraform {
		return "", true
	}
	readBack := "null"
	if got != nil {
		readBack = fmt.Sprintf("%q", *got)
	}
	return fmt.Sprintf("%s was written with managed_by = %q, but the API read it back as %s. "+
		"Either the API predates the managed_by field (FiveNines server #1607, 2026-11-12: "+
		"check FIVENINES_BASE_URL), or another API client cleared the mark during this apply.",
		subject, client.ManagedByTerraform, readBack), false
}
