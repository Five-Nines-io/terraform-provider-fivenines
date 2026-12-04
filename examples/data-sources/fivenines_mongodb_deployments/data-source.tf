# Every replica set and standalone mongod in the organization
data "fivenines_mongodb_deployments" "all" {}

# `has_primary` IS THREE-VALUED and the null is load-bearing: null means
# UNKNOWN (a standalone, a stale deployment, or no fresh view could read the
# set), never "no primary". Compare to false explicitly: treating null as false
# pages on a monitoring outage.
output "sets_without_primary" {
  value = [
    for d in data.fivenines_mongodb_deployments.all.mongodb_deployments : d.name
    if d.has_primary == false
  ]
}

# Anything not healthy, with the word that says why. `stale` means no agent
# reports the deployment any more: a different problem from a degraded set.
# Keyed on id: two replica sets can share a name (rs0 is everyone's default).
output "deployments_needing_a_look" {
  value = {
    for d in data.fivenines_mongodb_deployments.all.mongodb_deployments :
    d.id => { name = d.name, status = d.status } if d.status != "healthy"
  }
}

# The member counts are null (never 0) for a standalone and for a set no agent
# has read yet; coalesce gives each side a floor before comparing.
output "sets_with_unhealthy_members" {
  value = [
    for d in data.fivenines_mongodb_deployments.all.mongodb_deployments : d.name
    if coalesce(d.members_healthy, 0) < coalesce(d.members_total, 0)
  ]
}
