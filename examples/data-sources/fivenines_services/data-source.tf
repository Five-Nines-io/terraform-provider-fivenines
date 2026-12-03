# Every service, by name
data "fivenines_services" "all" {}

# Server-side filter on a case-insensitive substring of the name
data "fivenines_services" "checkout" {
  query = "checkout"
}

# The services holding no instance at all
output "services_without_hosts" {
  value = [for s in data.fivenines_services.all.services : s.name if length(s.host_ids) == 0]
}
