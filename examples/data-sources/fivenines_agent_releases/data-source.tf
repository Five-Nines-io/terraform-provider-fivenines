# The five most recent agent releases, newest version first.
data "fivenines_agent_releases" "latest" {
  limit = 5
}

# What one instance would get by upgrading: `since` is exclusive, so passing the
# version the instance runs returns only the releases it is missing.
data "fivenines_agent_releases" "missing" {
  since = "1.16.0"
  limit = 200
}

output "upgrade_notes" {
  value = [for r in data.fivenines_agent_releases.missing.agent_releases : "${r.tag}: ${coalesce(r.notes, "(no notes)")}"]
}

# The list is capped: fewer returned than matched means you hold part of it.
output "upgrade_list_is_complete" {
  value = data.fivenines_agent_releases.missing.returned_count == data.fivenines_agent_releases.missing.matching_count
}
