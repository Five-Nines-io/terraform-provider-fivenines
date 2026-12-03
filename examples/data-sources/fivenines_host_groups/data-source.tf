# Every host group, in the dashboard's display order
data "fivenines_host_groups" "all" {}

# Server-side filter on a case-insensitive substring of the group name
data "fivenines_host_groups" "production" {
  query = "prod"
}

# Look a group id up by name instead of hardcoding the integer
output "production_group_id" {
  value = one([
    for g in data.fivenines_host_groups.production.host_groups :
    g.id if lower(g.name) == "production"
  ])
}
