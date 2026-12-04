data "fivenines_mongodb_deployments" "rs0" {
  query = "rs0"
  kind  = "replica_set"
}

# One deployment by uuid, with its members and the per-instance reporters.
data "fivenines_mongodb_deployment" "rs0" {
  id = one(data.fivenines_mongodb_deployments.rs0.mongodb_deployments[*].id)
}

# A DOWN member keeps its row (health 0) while it is in the set's config.
output "down_members" {
  value = [
    for m in data.fivenines_mongodb_deployment.rs0.members : m.name
    if m.health == 0
  ]
}

# The lag a lag alert compares: less the configured secondary delay. Null for a
# member MongoDB gives no lag for (an arbiter, a down member, an initial sync).
output "member_lag_ms" {
  value = {
    for m in data.fivenines_mongodb_deployment.rs0.members : m.name => m.effective_lag_ms
  }
}

# Each reporter row is PROVENANCE, not a second verdict: a view outside the
# majority really does see the majority as down. Read `fresh` first.
output "reporters_outside_the_majority" {
  value = [
    for r in data.fivenines_mongodb_deployment.rs0.reporters :
    coalesce(r.host_name, r.member_name, "unknown") if r.fresh && !r.in_majority
  ]
}
