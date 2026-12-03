# DEPRECATED: use the fivenines_services data source, or fivenines_service to
# read one by name.

# Every host group, by name
data "fivenines_host_groups" "all" {}

# Server-side filter on a case-insensitive substring of the group name
data "fivenines_host_groups" "production" {
  query = "prod"
}
