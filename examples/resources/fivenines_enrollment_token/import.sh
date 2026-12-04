# Enrollment tokens are imported by numeric ID.
#
# The API returns a token's value only when it is created, so `token` and
# `install_command` are null on an imported resource and stay null. Import to
# manage a token's lifecycle — not to recover a secret you have lost.
terraform import fivenines_enrollment_token.web_fleet 42

# The organization's default token (the one the dashboard's Add instance hands
# out) can be imported too, and reads `default = true`. Terraform never destroys
# or replaces it: revoking it would stop every new agent install. To stop
# managing it, use a `removed` block with `lifecycle { destroy = false }`
# (Terraform 1.7+) or `terraform state rm fivenines_enrollment_token.default`.
terraform import fivenines_enrollment_token.default 1
