# A ROW IS NOT A CONNECTED CLIENT: rows persist after a disconnect (and are
# reaped after 30 days), so filter on `connected` rather than counting rows.
data "fivenines_openvpn_clients" "connected" {
  instance_id = fivenines_instance.vpn.id
  connected   = true
}

output "connected_clients" {
  value = [
    for c in data.fivenines_openvpn_clients.connected.openvpn_clients : c.qualified_name
  ]
}

# The sites that dropped and have not come back, with since when. A list, not a
# map keyed on qualified_name: the identity is socket + common_name +
# identity_source, so two rows can share a qualified name.
data "fivenines_openvpn_clients" "dropped" {
  instance_id = fivenines_instance.vpn.id
  connected   = false
}

output "dropped_clients" {
  value = [
    for c in data.fivenines_openvpn_clients.dropped.openvpn_clients :
    { client = c.qualified_name, socket = c.socket, since = c.disconnected_at }
  ]
}

# Scope to ONE daemon with its socket: a daemon name is not unique on a host.
data "fivenines_openvpn_clients" "office" {
  instance_id = fivenines_instance.vpn.id
  socket      = "/run/openvpn-server/office.sock"
}
