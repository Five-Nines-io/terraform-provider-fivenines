# Group your hosts by environment. Positions are 1-based and shared across the
# whole organization: slotting a group in renumbers the ones below it.
resource "fivenines_host_group" "production" {
  name     = "Production"
  position = 1
}

resource "fivenines_host_group" "staging" {
  name     = "Staging"
  position = 2
}

resource "fivenines_host_group" "lab" {
  name     = "Lab"
  position = 3
}

# Either pin every group, as above, or pin none of them:
#
#   resource "fivenines_host_group" "lab" {
#     name = "Lab"
#   }
#
# An unpinned group lands on top and renumbers the rest, so mixing the two in one
# configuration means the unpinned group pushes the pinned ones out of the slots
# they ask for, and every later plan shows a diff for them.

# A host group is a service now, and a host can belong to several, so
# membership is no longer written from the instance: the API refuses a
# host_group_id on an instance write, and fivenines_instance.host_group_id is
# read-only (deprecated). Add hosts to a group in the dashboard, or with the
# API's service_ids, for now.
#
# Deleting a group only ungroups its hosts: the hosts themselves are never
# removed. The API also drops a group on its own once its LAST host leaves, so a
# group that has held hosts can disappear outside Terraform; Read treats that as
# a removal and the next apply recreates it. A group that is never populated
# never makes that transition, so it stays put.
