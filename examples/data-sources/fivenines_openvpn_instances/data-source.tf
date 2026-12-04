data "fivenines_openvpn_instances" "all" {
  instance_id = fivenines_instance.vpn.id
}

# Key your own records on `socket`: `name` is the socket's basename and is not
# unique (openvpn-server@office and openvpn-client@office are both "office").
output "daemons" {
  value = {
    for d in data.fivenines_openvpn_instances.all.openvpn_instances : d.socket => d.mode
  }
}

# READ `reachable` FIRST: on an unreachable daemon every other field is the last
# successful reading, carried forward. `reachable = false` is the query for
# "something is wrong".
data "fivenines_openvpn_instances" "unreachable" {
  instance_id = fivenines_instance.vpn.id
  reachable   = false
}

output "unreachable_daemons" {
  value = {
    for d in data.fivenines_openvpn_instances.unreachable.openvpn_instances :
    d.socket => d.last_error_message
  }
}
