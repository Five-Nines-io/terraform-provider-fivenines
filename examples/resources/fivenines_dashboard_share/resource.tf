resource "fivenines_dashboard" "status_wall" {
  name = "Status wall"
}

# Publishes the dashboard: anyone holding share_url reads it without signing
# in. Destroying this resource revokes the link. Removing it from the
# configuration is therefore how a dashboard stops being public, and
# `terraform apply -replace=fivenines_dashboard_share.status_wall` rotates a
# leaked link (a revoked one never resolves again).
resource "fivenines_dashboard_share" "status_wall" {
  dashboard_id = fivenines_dashboard.status_wall.id
}

# share_url is sensitive: the slug in it is the credential.
output "status_wall_link" {
  value     = fivenines_dashboard_share.status_wall.share_url
  sensitive = true
}
