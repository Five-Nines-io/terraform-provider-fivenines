# A minimal instance: register the host, then install the agent (see
# fivenines_enrollment_token for scripted installs).
resource "fivenines_instance" "web_server" {
  display_name = "Web Server (Production)"
  description  = "Primary web tier"
}

# The full monitoring configuration is writable too. Collector settings not
# listed here keep their server-side values — including choices made in the
# dashboard — so manage the ones you care about and leave the rest alone.
resource "fivenines_instance" "db_server" {
  display_name = "PostgreSQL Primary"
  cluster_name = "eu-west-1"

  smart_storage_health_enabled = true
  systemd_enabled              = true

  postgresql_enabled  = true
  postgresql_host     = "127.0.0.1"
  postgresql_port     = 5432
  postgresql_user     = "monitoring"
  postgresql_database = "app"

  # Write-only: the API never returns a credential, so `postgresql_password_set`
  # is what reports that one is stored. Dropping this attribute later leaves the
  # stored value alone, and neither Terraform nor the dashboard can clear it: set
  # a new value to replace it. Turning postgresql_enabled off stops sending it to
  # the agent, but the server keeps it stored.
  postgresql_password = var.postgresql_monitoring_password
}

# MongoDB and OpenVPN. Each agent reads the mongod of its own machine, so the
# host is local: a host name, an IP address, or a unix socket path ending in
# .sock. A replica set's members each enable it on their own instance and are
# merged into one fivenines_mongodb_deployment.
resource "fivenines_instance" "mongo_primary" {
  display_name = "MongoDB rs0 member 1"

  mongodb_enabled        = true
  mongodb_host           = "127.0.0.1"
  mongodb_port           = 27017
  mongodb_username       = "fivenines" # needs clusterMonitor on admin
  mongodb_password       = var.mongodb_monitoring_password
  mongodb_auth_mechanism = "SCRAM-SHA-256"
  mongodb_tls            = true
  mongodb_tls_ca_file    = "/etc/ssl/mongodb-ca.pem"

  # Each OpenVPN 2.x daemon needs a management unix socket the agent's group
  # can open; read the result with fivenines_openvpn_instances.
  openvpn_enabled = true
}

# X.509: the identity comes from the client certificate, so TLS and the
# certificate file are required, and no password is set. `""` clears a
# username, an auth mechanism or a TLS file the instance stores.
resource "fivenines_instance" "mongo_x509" {
  display_name = "MongoDB rs0 member 2"

  mongodb_enabled                  = true
  mongodb_host                     = "/var/run/mongodb/mongod.sock"
  mongodb_username                 = ""
  mongodb_auth_mechanism           = "MONGODB-X509"
  mongodb_tls                      = true
  mongodb_tls_certificate_key_file = "/etc/ssl/mongodb-client.pem"
}
