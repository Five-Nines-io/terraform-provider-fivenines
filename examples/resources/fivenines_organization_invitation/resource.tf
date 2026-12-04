# Sends the invitation email and holds a seat until it is accepted or revoked.
resource "fivenines_organization_invitation" "new_hire" {
  email = "newhire@acme.com"
  role  = "member"
}

# The link lasts 7 days unless expires_in_hours says otherwise (1 to 336 hours).
# Changing it re-sends this invitation in place, with a new link of that lifetime.
resource "fivenines_organization_invitation" "new_admin" {
  email            = "lead@acme.com"
  role             = "admin"
  expires_in_hours = 48
}

# `status` reads "expired" once the link lapses, and "accepted" once the person
# joins: at which point the invitation has done its job and
# fivenines_organization_member takes over managing them.
output "new_hire_status" {
  value = fivenines_organization_invitation.new_hire.status
}

# Re-sending is an action rather than a state, so it is not an attribute here.
# Changing role or expires_in_hours re-sends the pending invitation in place;
# to re-send it unchanged, use Resend in the dashboard. Avoid
# `terraform apply -replace` for this: it revokes the live link first, and the
# API caps how many invitations one address gets in 24 hours, so the new send
# can be refused after the old link is gone.
#
# Onboard a whole batch from one list. Check seats first: an unaccepted invite
# holds a seat, so the seat limit is reached at invite time, not on acceptance.
locals {
  new_hires = {
    "alice@acme.com" = "member"
    "bob@acme.com"   = "admin"
  }
}

resource "fivenines_organization_invitation" "batch" {
  for_each = local.new_hires

  email = each.key
  role  = each.value
}
