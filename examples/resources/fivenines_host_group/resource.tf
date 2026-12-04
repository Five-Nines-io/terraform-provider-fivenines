# DEPRECATED: a host group is a service now. Use fivenines_service, and move
# existing host groups to it with a `moved` block (see the fivenines_service
# documentation):
#
#   moved {
#     from = fivenines_host_group.production
#     to   = fivenines_service.production
#   }
resource "fivenines_host_group" "production" {
  name = "Production"
}

# `position` is deprecated and orders nothing: groups (services) are listed by
# name everywhere in FiveNines. Leave it out.
#
# Deleting a group only ungroups its hosts: the hosts themselves are never
# removed.
