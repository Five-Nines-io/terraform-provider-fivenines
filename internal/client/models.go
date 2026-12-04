package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// PaginationMeta represents pagination metadata in list responses.
//
// These are the current field names. The envelope used to be count/total/offset;
// when it changed, the old struct decoded to all zeros and the `count+offset >=
// total` exit condition read `0 >= 0`, so every list in the provider silently
// stopped after one page. See morePages for the guard that keeps a future rename
// from truncating instead of erroring.
type PaginationMeta struct {
	CurrentPage int `json:"current_page"`
	TotalPages  int `json:"total_pages"`
	TotalCount  int `json:"total_count"`
	PerPage     int `json:"per_page"`
}

// Instance represents a monitored server (Host).
//
// Fields the API documents as nullable are pointers so a null round-trips to
// types.StringNull()/types.Int64Null() instead of collapsing to "" or 0. The
// collector settings are pointers even where the swagger says non-nullable:
// most of those columns carry a database default but no NOT NULL, so a host
// predating a collector's migration really can report null for its toggle.
type Instance struct {
	ID          string  `json:"id"` // UUID
	DisplayName string  `json:"display_name"`
	Description *string `json:"description"`
	Hostname    *string `json:"hostname"`
	// Deprecated by the API and read-only: the legacy host group id, derived
	// from the host's services. Absent or null once the API stops sending it.
	HostGroupID *int64 `json:"host_group_id"`
	// The services this host belongs to: the WHOLE set, as the API serves it.
	ServiceIDs          []string `json:"service_ids"`
	ClusterName         *string  `json:"cluster_name"`
	Enabled             bool     `json:"enabled"`
	MaintenanceMode     bool     `json:"maintenance_mode"`
	OperatingSystemName *string  `json:"operating_system_name"`
	KernelVersion       *string  `json:"kernel_version"`
	CPUArchitecture     *string  `json:"cpu_architecture"`
	CPUModel            *string  `json:"cpu_model"`
	CPUCount            *int64   `json:"cpu_count"`
	MemorySize          *int64   `json:"memory_size"`
	IPv4                *string  `json:"ipv4"`
	IPv6                *string  `json:"ipv6"`
	Source              *string  `json:"source"`
	ClientVersion       *string  `json:"client_version"`
	Status              string   `json:"status"`
	LastSyncAt          *string  `json:"last_sync_at"`
	FirstSyncAt         *string  `json:"first_sync_at"`
	LastRequestAt       *string  `json:"last_request_at"`
	CreatedAt           string   `json:"created_at"`
	UpdatedAt           string   `json:"updated_at"`

	// Collector settings — the writable surface of InstanceInput, read back.

	// Storage / virtualization
	SmartStorageHealthEnabled *bool   `json:"smart_storage_health_enabled"`
	RaidStorageHealthEnabled  *bool   `json:"raid_storage_health_enabled"`
	ZFSEnabled                *bool   `json:"zfs_enabled"`
	CephEnabled               *bool   `json:"ceph_enabled"`
	QemuEnabled               *bool   `json:"qemu_enabled"`
	QemuURI                   *string `json:"qemu_uri"`
	ProxmoxEnabled            *bool   `json:"proxmox_enabled"`
	ProxmoxHost               *string `json:"proxmox_host"`
	ProxmoxPort               *int64  `json:"proxmox_port"`
	ProxmoxTokenID            *string `json:"proxmox_token_id"`
	ProxmoxVerifySSL          *bool   `json:"proxmox_verify_ssl"`

	// Containers
	DockerEnabled   *bool   `json:"docker_enabled"`
	DockerSocketURL *string `json:"docker_socket_url"`

	// Caches
	RedisEnabled     *bool   `json:"redis_enabled"`
	RedisPort        *int64  `json:"redis_port"`
	MemcachedEnabled *bool   `json:"memcached_enabled"`
	MemcachedHost    *string `json:"memcached_host"`
	MemcachedPort    *int64  `json:"memcached_port"`

	// Databases
	PostgreSQLEnabled  *bool   `json:"postgresql_enabled"`
	PostgreSQLHost     *string `json:"postgresql_host"`
	PostgreSQLPort     *int64  `json:"postgresql_port"`
	PostgreSQLUser     *string `json:"postgresql_user"`
	PostgreSQLDatabase *string `json:"postgresql_database"`
	MySQLEnabled       *bool   `json:"mysql_enabled"`
	MySQLHost          *string `json:"mysql_host"`
	MySQLPort          *int64  `json:"mysql_port"`
	MySQLUser          *string `json:"mysql_user"`
	MySQLDatabase      *string `json:"mysql_database"`
	MySQLSocket        *string `json:"mysql_socket"`
	// MongoDB. The server stores these in a side table and normalizes a write:
	// a blank host reads back as 127.0.0.1 and a blank auth source as admin,
	// while a blank username, auth mechanism or TLS file reads back as null.
	MongoDBEnabled                     *bool   `json:"mongodb_enabled"`
	MongoDBHost                        *string `json:"mongodb_host"`
	MongoDBPort                        *int64  `json:"mongodb_port"`
	MongoDBUsername                    *string `json:"mongodb_username"`
	MongoDBAuthSource                  *string `json:"mongodb_auth_source"`
	MongoDBAuthMechanism               *string `json:"mongodb_auth_mechanism"`
	MongoDBTLS                         *bool   `json:"mongodb_tls"`
	MongoDBTLSCAFile                   *string `json:"mongodb_tls_ca_file"`
	MongoDBTLSCertificateKeyFile       *string `json:"mongodb_tls_certificate_key_file"`
	MongoDBTLSAllowInvalidCertificates *bool   `json:"mongodb_tls_allow_invalid_certificates"`

	// Web / application servers
	NginxEnabled        *bool   `json:"nginx_enabled"`
	NginxStatusPageURL  *string `json:"nginx_status_page_url"`
	ApacheEnabled       *bool   `json:"apache_enabled"`
	ApacheStatusPageURL *string `json:"apache_status_page_url"`
	CaddyEnabled        *bool   `json:"caddy_enabled"`
	CaddyAdminAPIURL    *string `json:"caddy_admin_api_url"`
	PHPFPMEnabled       *bool   `json:"php_fpm_enabled"`
	PHPFPMStatusPageURL *string `json:"php_fpm_status_page_url"`
	HAProxyEnabled      *bool   `json:"haproxy_enabled"`
	HAProxyStatsURL     *string `json:"haproxy_stats_url"`
	HAProxyStatsSocket  *string `json:"haproxy_stats_socket"`
	HAProxyUsername     *string `json:"haproxy_username"`

	// Messaging
	RabbitMQEnabled       *bool   `json:"rabbitmq_enabled"`
	RabbitMQManagementURL *string `json:"rabbitmq_management_url"`
	RabbitMQUsername      *string `json:"rabbitmq_username"`
	RabbitMQVhostFilter   *string `json:"rabbitmq_vhost_filter"`

	// Observability meta-monitoring + AI inference serving
	TSDBEnabled           *bool   `json:"tsdb_enabled"`
	TSDBURL               *string `json:"tsdb_url"`
	TSDBAuthHeaderName    *string `json:"tsdb_auth_header_name"`
	TSDBBasicAuthUsername *string `json:"tsdb_basic_auth_username"`
	TSDBVerifySSL         *bool   `json:"tsdb_verify_ssl"`
	VLLMEnabled           *bool   `json:"vllm_enabled"`
	VLLMMetricsURL        *string `json:"vllm_metrics_url"`
	VLLMAuthHeaderName    *string `json:"vllm_auth_header_name"`
	VLLMVerifySSL         *bool   `json:"vllm_verify_ssl"`
	SGLangEnabled         *bool   `json:"sglang_enabled"`
	SGLangMetricsURL      *string `json:"sglang_metrics_url"`
	SGLangAuthHeaderName  *string `json:"sglang_auth_header_name"`
	SGLangVerifySSL       *bool   `json:"sglang_verify_ssl"`

	// VPN / host-level collectors
	WireguardEnabled *bool   `json:"wireguard_enabled"`
	TailscaleEnabled *bool   `json:"tailscale_enabled"`
	OpenVPNEnabled   *bool   `json:"openvpn_enabled"`
	SystemdEnabled   *bool   `json:"systemd_enabled"`
	Fail2banEnabled  *bool   `json:"fail2ban_enabled"`
	NvidiaGPUEnabled *bool   `json:"nvidia_gpu_enabled"`
	IPv6Enabled      *bool   `json:"ipv6_enabled"`
	LogsEnabled      *bool   `json:"logs_enabled"`
	LogsUnitsCSV     *string `json:"logs_units_csv"`

	// Secret presence. The credentials themselves are write-only — the API
	// reports only whether one is stored, never the value.
	RedisPasswordSet         bool `json:"redis_password_set"`
	PostgreSQLPasswordSet    bool `json:"postgresql_password_set"`
	MySQLPasswordSet         bool `json:"mysql_password_set"`
	MongoDBPasswordSet       bool `json:"mongodb_password_set"`
	RabbitMQPasswordSet      bool `json:"rabbitmq_password_set"`
	HAProxyPasswordSet       bool `json:"haproxy_password_set"`
	ProxmoxTokenSecretSet    bool `json:"proxmox_token_secret_set"`
	TSDBAuthHeaderValueSet   bool `json:"tsdb_auth_header_value_set"`
	TSDBBasicAuthPasswordSet bool `json:"tsdb_basic_auth_password_set"`
	VLLMAuthHeaderValueSet   bool `json:"vllm_auth_header_value_set"`
	SGLangAuthHeaderValueSet bool `json:"sglang_auth_header_value_set"`
}

// InstanceSettingsInput carries every host setting the API accepts on both
// create and update — the shared half of InstanceInput. Embedded (anonymous)
// in the create and update inputs so its fields marshal flat.
//
// Every field is omitted when nil so an unset attribute leaves the stored
// value alone.
//
// There is deliberately no host_group_id field. Since the API made a host a
// member of many services, POST and PATCH /instances refuse any body whose
// instance object carries that KEY, null included, with 422
// deprecated_parameter. Membership is written through service_ids; the legacy
// group id is read-only, on Instance.
//
// The eleven secret fields are write-only: the API never returns them and treats
// a blank value as "keep the stored secret", so the provider never sends ""
// — a nil omits the key entirely and a non-empty value rotates the secret.
type InstanceSettingsInput struct {
	Description *string `json:"description,omitempty"`
	ClusterName *string `json:"cluster_name,omitempty"`

	// Storage / virtualization
	SmartStorageHealthEnabled *bool   `json:"smart_storage_health_enabled,omitempty"`
	RaidStorageHealthEnabled  *bool   `json:"raid_storage_health_enabled,omitempty"`
	ZFSEnabled                *bool   `json:"zfs_enabled,omitempty"`
	CephEnabled               *bool   `json:"ceph_enabled,omitempty"`
	QemuEnabled               *bool   `json:"qemu_enabled,omitempty"`
	QemuURI                   *string `json:"qemu_uri,omitempty"`
	ProxmoxEnabled            *bool   `json:"proxmox_enabled,omitempty"`
	ProxmoxHost               *string `json:"proxmox_host,omitempty"`
	ProxmoxPort               *int64  `json:"proxmox_port,omitempty"`
	ProxmoxTokenID            *string `json:"proxmox_token_id,omitempty"`
	ProxmoxTokenSecret        *string `json:"proxmox_token_secret,omitempty"`
	ProxmoxVerifySSL          *bool   `json:"proxmox_verify_ssl,omitempty"`

	// Containers
	DockerEnabled   *bool   `json:"docker_enabled,omitempty"`
	DockerSocketURL *string `json:"docker_socket_url,omitempty"`

	// Caches
	RedisEnabled     *bool   `json:"redis_enabled,omitempty"`
	RedisPort        *int64  `json:"redis_port,omitempty"`
	RedisPassword    *string `json:"redis_password,omitempty"`
	MemcachedEnabled *bool   `json:"memcached_enabled,omitempty"`
	MemcachedHost    *string `json:"memcached_host,omitempty"`
	MemcachedPort    *int64  `json:"memcached_port,omitempty"`

	// Databases
	PostgreSQLEnabled  *bool   `json:"postgresql_enabled,omitempty"`
	PostgreSQLHost     *string `json:"postgresql_host,omitempty"`
	PostgreSQLPort     *int64  `json:"postgresql_port,omitempty"`
	PostgreSQLUser     *string `json:"postgresql_user,omitempty"`
	PostgreSQLPassword *string `json:"postgresql_password,omitempty"`
	PostgreSQLDatabase *string `json:"postgresql_database,omitempty"`
	MySQLEnabled       *bool   `json:"mysql_enabled,omitempty"`
	MySQLHost          *string `json:"mysql_host,omitempty"`
	MySQLPort          *int64  `json:"mysql_port,omitempty"`
	MySQLUser          *string `json:"mysql_user,omitempty"`
	MySQLPassword      *string `json:"mysql_password,omitempty"`
	MySQLDatabase      *string `json:"mysql_database,omitempty"`
	MySQLSocket        *string `json:"mysql_socket,omitempty"`
	// A pointer to "" is sent (omitempty only drops a nil pointer): that is
	// how a configured "" clears the username, the auth mechanism or a TLS
	// file, which the server then stores as null.
	MongoDBEnabled                     *bool   `json:"mongodb_enabled,omitempty"`
	MongoDBHost                        *string `json:"mongodb_host,omitempty"`
	MongoDBPort                        *int64  `json:"mongodb_port,omitempty"`
	MongoDBUsername                    *string `json:"mongodb_username,omitempty"`
	MongoDBPassword                    *string `json:"mongodb_password,omitempty"`
	MongoDBAuthSource                  *string `json:"mongodb_auth_source,omitempty"`
	MongoDBAuthMechanism               *string `json:"mongodb_auth_mechanism,omitempty"`
	MongoDBTLS                         *bool   `json:"mongodb_tls,omitempty"`
	MongoDBTLSCAFile                   *string `json:"mongodb_tls_ca_file,omitempty"`
	MongoDBTLSCertificateKeyFile       *string `json:"mongodb_tls_certificate_key_file,omitempty"`
	MongoDBTLSAllowInvalidCertificates *bool   `json:"mongodb_tls_allow_invalid_certificates,omitempty"`

	// Web / application servers
	NginxEnabled        *bool   `json:"nginx_enabled,omitempty"`
	NginxStatusPageURL  *string `json:"nginx_status_page_url,omitempty"`
	ApacheEnabled       *bool   `json:"apache_enabled,omitempty"`
	ApacheStatusPageURL *string `json:"apache_status_page_url,omitempty"`
	CaddyEnabled        *bool   `json:"caddy_enabled,omitempty"`
	CaddyAdminAPIURL    *string `json:"caddy_admin_api_url,omitempty"`
	PHPFPMEnabled       *bool   `json:"php_fpm_enabled,omitempty"`
	PHPFPMStatusPageURL *string `json:"php_fpm_status_page_url,omitempty"`
	HAProxyEnabled      *bool   `json:"haproxy_enabled,omitempty"`
	HAProxyStatsURL     *string `json:"haproxy_stats_url,omitempty"`
	HAProxyStatsSocket  *string `json:"haproxy_stats_socket,omitempty"`
	HAProxyUsername     *string `json:"haproxy_username,omitempty"`
	HAProxyPassword     *string `json:"haproxy_password,omitempty"`

	// Messaging
	RabbitMQEnabled       *bool   `json:"rabbitmq_enabled,omitempty"`
	RabbitMQManagementURL *string `json:"rabbitmq_management_url,omitempty"`
	RabbitMQUsername      *string `json:"rabbitmq_username,omitempty"`
	RabbitMQPassword      *string `json:"rabbitmq_password,omitempty"`
	RabbitMQVhostFilter   *string `json:"rabbitmq_vhost_filter,omitempty"`

	// Observability meta-monitoring + AI inference serving
	TSDBEnabled           *bool   `json:"tsdb_enabled,omitempty"`
	TSDBURL               *string `json:"tsdb_url,omitempty"`
	TSDBAuthHeaderName    *string `json:"tsdb_auth_header_name,omitempty"`
	TSDBAuthHeaderValue   *string `json:"tsdb_auth_header_value,omitempty"`
	TSDBBasicAuthUsername *string `json:"tsdb_basic_auth_username,omitempty"`
	TSDBBasicAuthPassword *string `json:"tsdb_basic_auth_password,omitempty"`
	TSDBVerifySSL         *bool   `json:"tsdb_verify_ssl,omitempty"`
	VLLMEnabled           *bool   `json:"vllm_enabled,omitempty"`
	VLLMMetricsURL        *string `json:"vllm_metrics_url,omitempty"`
	VLLMAuthHeaderName    *string `json:"vllm_auth_header_name,omitempty"`
	VLLMAuthHeaderValue   *string `json:"vllm_auth_header_value,omitempty"`
	VLLMVerifySSL         *bool   `json:"vllm_verify_ssl,omitempty"`
	SGLangEnabled         *bool   `json:"sglang_enabled,omitempty"`
	SGLangMetricsURL      *string `json:"sglang_metrics_url,omitempty"`
	SGLangAuthHeaderName  *string `json:"sglang_auth_header_name,omitempty"`
	SGLangAuthHeaderValue *string `json:"sglang_auth_header_value,omitempty"`
	SGLangVerifySSL       *bool   `json:"sglang_verify_ssl,omitempty"`

	// VPN / host-level collectors
	WireguardEnabled *bool   `json:"wireguard_enabled,omitempty"`
	TailscaleEnabled *bool   `json:"tailscale_enabled,omitempty"`
	OpenVPNEnabled   *bool   `json:"openvpn_enabled,omitempty"`
	SystemdEnabled   *bool   `json:"systemd_enabled,omitempty"`
	Fail2banEnabled  *bool   `json:"fail2ban_enabled,omitempty"`
	NvidiaGPUEnabled *bool   `json:"nvidia_gpu_enabled,omitempty"`
	IPv6Enabled      *bool   `json:"ipv6_enabled,omitempty"`
	LogsEnabled      *bool   `json:"logs_enabled,omitempty"`
	LogsUnitsCSV     *string `json:"logs_units_csv,omitempty"`
}

// InstanceSecretKeys is the provider-side mirror of the server's
// Host::BLANK_MEANS_KEEP_SECRET_PARAM_KEYS: the eleven write-only credentials on
// InstanceSettingsInput. The API never returns any of them — only a paired
// `<key>_set` boolean — and reads a blank as "keep the stored secret". Every
// test that needs the secret list derives it from here, so a twelfth
// credential is added in exactly one place.
var InstanceSecretKeys = []string{
	"proxmox_token_secret", "redis_password", "postgresql_password",
	"mysql_password", "mongodb_password", "haproxy_password", "rabbitmq_password",
	"tsdb_auth_header_value", "tsdb_basic_auth_password",
	"vllm_auth_header_value", "sglang_auth_header_value",
}

// CreateInstanceInput is the request body for creating an instance.
type CreateInstanceInput struct {
	DisplayName     string `json:"display_name"`
	Enabled         *bool  `json:"enabled,omitempty"`
	MaintenanceMode *bool  `json:"maintenance_mode,omitempty"`
	// ServiceIDs REPLACES the host's whole service membership; nil omits the
	// key, which leaves it alone, and a pointer to an empty slice sends the `[]`
	// that empties it. The provider sets it only when the configuration does,
	// which is why it sits here and not in InstanceSettingsInput: it is built
	// from the configuration, not from the plan.
	ServiceIDs *[]string `json:"service_ids,omitempty"`
	InstanceSettingsInput
}

// UpdateInstanceInput is the request body for updating an instance.
type UpdateInstanceInput struct {
	DisplayName     *string `json:"display_name,omitempty"`
	Enabled         *bool   `json:"enabled,omitempty"`
	MaintenanceMode *bool   `json:"maintenance_mode,omitempty"`
	// ServiceIDs: see CreateInstanceInput.
	ServiceIDs *[]string `json:"service_ids,omitempty"`
	InstanceSettingsInput
}

// Task represents a cron/heartbeat monitor.
type Task struct {
	ID                 string  `json:"id"` // UUID
	Name               string  `json:"name"`
	ScheduleType       string  `json:"schedule_type"`
	Schedule           *string `json:"schedule"`
	IntervalSeconds    *int64  `json:"interval_seconds"`
	TimeZone           *string `json:"time_zone"`
	GracePeriodMinutes int     `json:"grace_period_minutes"`
	Status             string  `json:"status"`
	MonitoringStatus   string  `json:"monitoring_status"`
	PingKey            string  `json:"ping_key"`
	PingURL            string  `json:"ping_url"`
	// FailURL is ping_url with /fail appended: the same secret, to call when a
	// run FAILED. Never null server-side.
	FailURL        string  `json:"fail_url"`
	HostID         *string `json:"host_id"`
	ExpectedPingAt *string `json:"expected_ping_at"`
	LastPingAt     *string `json:"last_ping_at"`
	// LastOutcome is what the last ping reported: "unreported" until the first
	// ping, "success" for a plain ping, "failure" for a POST to fail_url. A
	// failure sticks until the next success.
	LastOutcome string `json:"last_outcome"`
	// LastFailureAt is when the last failure ping arrived; null until one has,
	// and kept after the next success.
	LastFailureAt *string `json:"last_failure_at"`
	// LastFailureReason is the body of the last failure ping as the server
	// stores it (trimmed, capped at 4000 characters), null when that ping
	// carried none. It is text written by whoever holds the ping key: the
	// provider maps it unchanged and never logs it.
	LastFailureReason *string `json:"last_failure_reason"`
	CreatedAt         string  `json:"created_at"`
	UpdatedAt         string  `json:"updated_at"`
}

// TaskListOptions holds the index filters accepted by GET /api/v1/tasks.
// Zero-valued fields are not sent — see TaskListOptions.query for why omitting
// beats sending a blank. An UNKNOWN key is a different matter: the index answers
// 400 rather than ignoring it, so nothing may be added here speculatively.
type TaskListOptions struct {
	// Status filters on the lifecycle status: "active" or "paused".
	Status string
	// ScheduleType filters on "cron" or "interval".
	ScheduleType string
	// Query is a substring match on the task NAME only (the "q" param). Neither
	// the cron expression nor the host is searched.
	Query string
	// UpdatedSince keeps only tasks with updated_at >= this ISO8601 timestamp.
	// The boundary is inclusive by contract: feed back the newest updated_at you
	// received and a task updated in that same instant is returned again rather
	// than falling through the gap.
	UpdatedSince string
	// Order is the column to sort on -- "created_at" (the API default),
	// "updated_at" or "name". Direction is "asc" or "desc" (default "desc").
	Order     string
	Direction string
	// Limit caps how many tasks are returned, and with them how many requests
	// the walk costs. 0 means unbounded. Pair it with Order/Direction: without a
	// sort the API's own default decides which rows the cap keeps.
	Limit int
}

// CreateTaskInput is the request body for creating a task.
type CreateTaskInput struct {
	Name               string `json:"name"`
	ScheduleType       string `json:"schedule_type"`
	Schedule           string `json:"schedule,omitempty"`
	IntervalSeconds    *int64 `json:"interval_seconds,omitempty"`
	GracePeriodMinutes *int   `json:"grace_period_minutes,omitempty"`
	TimeZone           string `json:"time_zone,omitempty"`
	HostID             string `json:"host_id,omitempty"`
}

// UpdateTaskInput is the request body for updating a task.
//
// host_id carries NO omitempty, following the same convention as the
// protocol-scoped uptime monitor fields: it is Optional-only, so the provider
// owns it end to end and a nil pointer marshals as an explicit null that clears
// the association. schedule/interval_seconds are Optional+Computed — the API
// keeps the counterpart it already stored across a schedule_type switch (#8) —
// so they keep omitempty and are omitted when unset.
type UpdateTaskInput struct {
	Name               *string `json:"name,omitempty"`
	ScheduleType       *string `json:"schedule_type,omitempty"`
	Schedule           *string `json:"schedule,omitempty"`
	IntervalSeconds    *int64  `json:"interval_seconds,omitempty"`
	GracePeriodMinutes *int    `json:"grace_period_minutes,omitempty"`
	TimeZone           *string `json:"time_zone,omitempty"`
	HostID             *string `json:"host_id"`
}

// Workflow represents an automation definition. ManagedBy is what manages it
// from outside the dashboard: "terraform" (ManagedByTerraform) or null.
type Workflow struct {
	ID                 int64             `json:"id"`
	Name               string            `json:"name"`
	Description        *string           `json:"description"`
	Status             string            `json:"status"`
	IntervalSeconds    *int64            `json:"interval_seconds"`
	TriggerType        *string           `json:"trigger_type"`
	TriggerTypeLabel   *string           `json:"trigger_type_label"`
	PublishedVersionID *int64            `json:"published_version_id"`
	ManagedBy          *string           `json:"managed_by"`
	NextEvaluationAt   *string           `json:"next_evaluation_at"`
	LastEvaluationAt   *string           `json:"last_evaluation_at"`
	CreatedAt          string            `json:"created_at"`
	UpdatedAt          string            `json:"updated_at"`
	Versions           []WorkflowVersion `json:"versions,omitempty"`
}

// WorkflowVersion represents a versioned snapshot of a workflow. The list
// embedded in a workflow response carries only the metadata; ExecutionGraph and
// CanvasData are populated by GetWorkflowVersion.
type WorkflowVersion struct {
	ID             int64                  `json:"id"`
	VersionNumber  int                    `json:"version_number"`
	ExecutionGraph map[string]interface{} `json:"execution_graph"`
	CanvasData     map[string]interface{} `json:"canvas_data"`
	// Alert is the same graph in the alert page's format, derived by the
	// server on each read (fivenines_alert's read back). Kept as raw bytes so
	// a number reads back exactly as the server wrote it: 900 and 900.0 are
	// two values to the server's "Not kept as sent" check. JSON null when the
	// page cannot read the graph, AlertRefusal then says why.
	Alert        json.RawMessage `json:"alert,omitempty"`
	AlertRefusal *AlertRefusal   `json:"alert_refusal,omitempty"`
	CreatedAt    string          `json:"created_at"`
}

// HasAlert reports whether the version reads as an alert (Alert is neither
// absent nor JSON null).
func (v *WorkflowVersion) HasAlert() bool {
	trimmed := bytes.TrimSpace(v.Alert)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

// AlertRefusal is why the alert page cannot read a version's graph: a stable
// code, the page's message, and the node that breaks the grammar when there is
// one (a string id, or an integer in a legacy graph).
type AlertRefusal struct {
	Code    string          `json:"code"`
	Message string          `json:"message"`
	NodeID  json.RawMessage `json:"node_id,omitempty"`
}

// WriteAlertInput is the body of PUT /api/v1/workflows/{id}/alert. Alert is
// sent as the configuration wrote it (raw JSON), never re-encoded: the server
// compares every value sent with its read back.
type WriteAlertInput struct {
	Alert json.RawMessage `json:"alert"`
	// IntervalSeconds is omitted when nil: the workflow keeps its interval.
	IntervalSeconds *int64 `json:"interval_seconds,omitempty"`
	// ManagedBy is omitted when nil, which keeps the mark as it is.
	ManagedBy *string `json:"managed_by,omitempty"`
}

// CreateWorkflowInput is the request body for creating a workflow.
type CreateWorkflowInput struct {
	Name string `json:"name"`
	// Description is a pointer so that an empty string reaches the API. As a
	// plain string, omitempty dropped `description = ""` from the body, the
	// nullable column stored NULL, and the read answered null against a config
	// that said "" — an inconsistent-result abort on every apply.
	Description     *string `json:"description,omitempty"`
	IntervalSeconds *int64  `json:"interval_seconds,omitempty"`
	// ManagedBy marks the workflow as Terraform's (TerraformManaged).
	ManagedBy *string `json:"managed_by,omitempty"`
}

// UpdateWorkflowInput is the request body for updating a workflow.
type UpdateWorkflowInput struct {
	Name            *string `json:"name,omitempty"`
	Description     *string `json:"description,omitempty"`
	IntervalSeconds *int64  `json:"interval_seconds,omitempty"`
	// ManagedBy is omitted when nil, which keeps the workflow's mark as it is:
	// only an explicit null clears it, and the provider never sends one.
	ManagedBy *string `json:"managed_by,omitempty"`
}

// ManagedByTerraform is the `managed_by` value that marks an alert (a
// workflow) as Terraform's: the dashboard shows "Managed by Terraform" on it
// and asks before an edit, since the next apply overwrites that edit. A label,
// never a permission. The server takes it on POST and PATCH /workflows (inside
// `workflow`) and on PUT /workflows/{id}/alert (at the top level); omitted, the
// mark stays as it is, and an explicit null clears it.
const ManagedByTerraform = "terraform"

// TerraformManaged is the `managed_by` every write of a Terraform resource that
// owns an alert sends, on create and on every update, so the mark is set
// whichever way the alert was first written.
func TerraformManaged() *string {
	v := ManagedByTerraform
	return &v
}

// WorkflowListOptions holds the server-side filters accepted by the workflows
// index. Zero values are omitted from the query string.
type WorkflowListOptions struct {
	// Status filters by lifecycle state: draft, active, paused or archived.
	// Archived workflows are hidden unless explicitly requested.
	Status string
	// UpdatedSince keeps only workflows updated at or after this timestamp.
	UpdatedSince string
	// Order is the column to sort on, Direction is "asc" or "desc".
	Order     string
	Direction string
	// Q is a free-text search over name and description.
	Q string
}

// WorkflowRunListOptions holds the server-side filters accepted by the workflow
// runs index. Zero values are omitted from the query string.
type WorkflowRunListOptions struct {
	// Status filters by run state: running, completed, failed or cancelled.
	Status string
	// UpdatedSince keeps only runs updated at or after this timestamp.
	UpdatedSince string
	// Order is the column to sort on, Direction is "asc" or "desc".
	Order     string
	Direction string
}

// WorkflowTemplate is a prebuilt workflow that can be instantiated by slug.
type WorkflowTemplate struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Category    string `json:"category"`
	TriggerType string `json:"trigger_type"`
	// Icon is the catalogue's icon name, null when the template has none.
	Icon *string `json:"icon"`

	// Raw is the untouched API object, exposed so callers can reach fields the
	// provider does not model yet.
	Raw json.RawMessage `json:"-"`
}

// NodeType describes a node kind available to execution graphs.
type NodeType struct {
	Type     string `json:"type"`
	Category string `json:"category"`
	// Schema is the JSON Schema of the node's data fields, kept as the raw
	// bytes the API sent.
	Schema json.RawMessage `json:"schema"`
	// Available is whether the calling organization may use the type (some
	// are gated on a plan or rollout flag). Nil when the API does not say.
	Available *bool `json:"available"`
	// Name and Description are no longer returned by the API (the catalogue
	// serializes type, category, schema and available only), so both decode
	// to "". Kept for the deprecated data source attributes that read them.
	Name        string `json:"name"`
	Description string `json:"description"`

	// Raw is the untouched API object, which carries the node's configuration
	// schema and any other fields the provider does not model yet.
	Raw json.RawMessage `json:"-"`
}

// WorkflowRun represents a single execution of a workflow. This is the header
// shape the runs index returns; WorkflowRunDetail adds the per-step detail.
type WorkflowRun struct {
	ID     int64  `json:"id"`
	Status string `json:"status"`
	// ResourceKey names the subject a fan-out run is for (one run per host,
	// guest, pool, ...). NULL on a workflow that dispatches once, so it is a
	// pointer: as a plain string the null collapsed to "" and a config could
	// not tell "dispatched once" from "fan-out over an empty key".
	ResourceKey *string `json:"resource_key"`
	WorkflowID  int64   `json:"workflow_id"`
	// WorkflowVersionID is the version that was executed, not necessarily the
	// currently published one.
	WorkflowVersionID int64   `json:"workflow_version_id"`
	StartedAt         *string `json:"started_at"`
	CompletedAt       *string `json:"completed_at"`
	// DurationSeconds is whole seconds. For a run still running this is the
	// elapsed time so far, not a final duration.
	DurationSeconds *int64 `json:"duration_seconds"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
}

// WorkflowRunDetail is a single run with its per-step detail, returned by
// GET /workflows/{id}/runs/{run_id}. The runs index returns headers only, so
// "status: failed" there says a run broke but not where.
type WorkflowRunDetail struct {
	WorkflowRun
	// Error is the run-level failure message. A run can fail BETWEEN steps, in
	// which case no step explains it and this is the only account of what happened.
	Error         *string                `json:"error"`
	TriggerOutput map[string]interface{} `json:"trigger_output"`
	Steps         []WorkflowRunStep      `json:"steps"`
}

// WorkflowRunStep is one node's execution inside a run.
type WorkflowRunStep struct {
	ID           int64   `json:"id"`
	NodeID       string  `json:"node_id"`
	NodeType     string  `json:"node_type"`
	Status       string  `json:"status"`
	ErrorMessage *string `json:"error_message"`
	// OutputData is whatever the node produced, its shape depending on NodeType.
	OutputData  map[string]interface{} `json:"output_data"`
	StartedAt   *string                `json:"started_at"`
	CompletedAt *string                `json:"completed_at"`
	// DurationSeconds has millisecond resolution and is null — never 0 — while
	// the step has not both started and finished.
	DurationSeconds *float64 `json:"duration_seconds"`
	CreatedAt       string   `json:"created_at"`
}

// CreateWorkflowVersionInput is the request body for creating a workflow version.
// CanvasData holds the React Flow layout; the API generates one when it is omitted.
type CreateWorkflowVersionInput struct {
	ExecutionGraph map[string]interface{} `json:"execution_graph"`
	CanvasData     map[string]interface{} `json:"canvas_data,omitempty"`
}

// StatusPaused is the status both tasks and uptime monitors report while their
// checks are suspended. Uptime monitors report one of: unknown, up, down,
// paused, recovering, degraded.
const StatusPaused = "paused"

// UptimeMonitor represents an uptime monitoring check.
//
// Exempt from the nullable-fields-are-pointers rule above: its nullable strings
// stay plain because #9 handles null-vs-empty in mapToState instead, using the
// prior state to tell an unset attribute from one a config pinned to "" — which
// a pointer cannot express. Do not pointerise these without moving that logic.
type UptimeMonitor struct {
	ID         string `json:"id"` // UUID
	Name       string `json:"name"`
	Protocol   string `json:"protocol"`
	Status     string `json:"status"`
	URL        string `json:"url"`
	Hostname   string `json:"hostname"`
	Port       *int   `json:"port"`
	HTTPMethod string `json:"http_method"`
	// IPVersion is the deprecated alias of IPFamilies (#57): `auto` reads both.
	IPVersion string `json:"ip_version"`
	// IPFamilies is the versions the monitor checks, IPv4 first; Families the
	// per-version state, [] on a monitor that runs a single check.
	IPFamilies          []string              `json:"ip_families"`
	Families            []UptimeMonitorFamily `json:"families"`
	IntervalSeconds     int                   `json:"interval_seconds"`
	TimeoutSeconds      int                   `json:"timeout_seconds"`
	ConfirmationCount   int                   `json:"confirmation_count"`
	Keyword             string                `json:"keyword"`
	KeywordAbsent       bool                  `json:"keyword_absent"`
	FollowRedirects     bool                  `json:"follow_redirects"`
	ExpectedStatusCodes []int                 `json:"expected_status_codes"`
	ProbeRegionIDs      []int64               `json:"probe_region_ids"`
	// HostIDs is the instances the monitor is linked to (context only). The
	// API always serialises it, [] when there is none.
	HostIDs []string `json:"host_ids"`
	// DNS protocol fields
	DNSRecordType      string   `json:"dns_record_type"`
	DNSExpectedRecords []string `json:"dns_expected_records"`
	// Custom HTTP fields
	CustomHeaders map[string]string `json:"custom_headers"`
	CustomBody    string            `json:"custom_body"`
	ContentType   string            `json:"content_type"`
	// Recovery
	RecoveryCount int `json:"recovery_count"`
	// Read-only
	SSLExpiresAt *string `json:"ssl_expires_at"`
	// SSLIssuedAt is the notBefore of the certificate SSLExpiresAt reports, and
	// SSLCertificate its details; both null until a check has read them.
	SSLIssuedAt    *string                   `json:"ssl_issued_at"`
	SSLCertificate *UptimeMonitorCertificate `json:"ssl_certificate"`
	LastError      *string                   `json:"last_error"`
	NextCheckAt    *string                   `json:"next_check_at"`
	LastCheckAt    *string                   `json:"last_check_at"`
	CreatedAt      string                    `json:"created_at"`
	UpdatedAt      string                    `json:"updated_at"`
}

// UptimeMonitorFamily is one IP version of a monitor that checks each version
// separately (the `families` entries of the UptimeMonitor schema). Status is
// null while the version is off, and DisabledReason says why.
type UptimeMonitorFamily struct {
	Family         string                    `json:"family"`
	Enabled        bool                      `json:"enabled"`
	Status         *string                   `json:"status"`
	DisabledReason *string                   `json:"disabled_reason"`
	Address        *string                   `json:"address"`
	LastResultAt   *string                   `json:"last_result_at"`
	LastError      *string                   `json:"last_error"`
	Certificate    *UptimeMonitorCertificate `json:"certificate"`
}

// UptimeMonitorCertificate is the UptimeMonitorCertificate schema: a TLS
// certificate as the checks read it. Every detail is nullable, and the two
// name lists tell null ("not read") from [] ("a certificate naming none"), so
// they stay plain slices: JSON null decodes to nil, [] to an empty slice.
type UptimeMonitorCertificate struct {
	Fingerprint        *string                         `json:"fingerprint"`
	CommonName         *string                         `json:"common_name"`
	DNSNames           []string                        `json:"dns_names"`
	IPAddresses        []string                        `json:"ip_addresses"`
	NamesTruncated     *bool                           `json:"names_truncated"`
	Serial             *string                         `json:"serial"`
	Issuer             *string                         `json:"issuer"`
	IssuedAt           *string                         `json:"issued_at"`
	ExpiresAt          *string                         `json:"expires_at"`
	SignatureAlgorithm *string                         `json:"signature_algorithm"`
	PublicKey          *UptimeMonitorPublicKey         `json:"public_key"`
	TLSVersion         *string                         `json:"tls_version"`
	Cipher             *string                         `json:"cipher"`
	Chain              []UptimeMonitorCertificateChain `json:"chain"`
}

// UptimeMonitorPublicKey is a certificate's public key type and size, never
// the key itself.
type UptimeMonitorPublicKey struct {
	Type  *string `json:"type"`
	Bits  *int64  `json:"bits"`
	Curve *string `json:"curve"`
}

// UptimeMonitorCertificateChain is one certificate of the chain the server
// sent, leaf first.
type UptimeMonitorCertificateChain struct {
	Subject     *string `json:"subject"`
	Issuer      *string `json:"issuer"`
	Fingerprint *string `json:"fingerprint"`
	IssuedAt    *string `json:"issued_at"`
	ExpiresAt   *string `json:"expires_at"`
	IsCA        *bool   `json:"is_ca"`
}

// CreateUptimeMonitorInput is the request body for creating an uptime monitor.
type CreateUptimeMonitorInput struct {
	Name                string            `json:"name"`
	Protocol            string            `json:"protocol"`
	URL                 string            `json:"url,omitempty"`
	Hostname            string            `json:"hostname,omitempty"`
	Port                *int              `json:"port,omitempty"`
	HTTPMethod          string            `json:"http_method,omitempty"`
	IPVersion           string            `json:"ip_version,omitempty"`
	IPFamilies          []string          `json:"ip_families,omitempty"`
	IntervalSeconds     *int              `json:"interval_seconds,omitempty"`
	TimeoutSeconds      *int              `json:"timeout_seconds,omitempty"`
	ConfirmationCount   *int              `json:"confirmation_count,omitempty"`
	Keyword             string            `json:"keyword,omitempty"`
	KeywordAbsent       *bool             `json:"keyword_absent,omitempty"`
	FollowRedirects     *bool             `json:"follow_redirects,omitempty"`
	ExpectedStatusCodes []int             `json:"expected_status_codes,omitempty"`
	ProbeRegionIDs      []int64           `json:"probe_region_ids,omitempty"`
	HostIDs             []string          `json:"host_ids,omitempty"`
	DNSRecordType       string            `json:"dns_record_type,omitempty"`
	DNSExpectedRecords  []string          `json:"dns_expected_records,omitempty"`
	CustomHeaders       map[string]string `json:"custom_headers,omitempty"`
	CustomBody          string            `json:"custom_body,omitempty"`
	ContentType         string            `json:"content_type,omitempty"`
	RecoveryCount       *int              `json:"recovery_count,omitempty"`
}

// UpdateUptimeMonitorInput is the request body for updating an uptime monitor.
//
// The fields below fall into three buckets, and the JSON tag alone does not tell
// them apart — read the per-bucket comments before changing a tag.
//
//  1. Protocol-scoped SCALARS carry NO omitempty: they are always serialised, and
//     a nil pointer marshals as an explicit JSON null, which the API reads as
//     "clear this". That is what makes `protocol` updatable in place — switching
//     an https monitor to tcp has to actively clear `keyword` and `content_type`,
//     or the server keeps echoing values the Terraform plan says are null and
//     every apply fails with "Provider produced inconsistent result after apply".
//     `NilClass` is a Rails permitted scalar, so the null survives strong params.
//
//  2. Protocol-scoped COLLECTIONS carry omitempty and are cleared by sending an
//     EMPTY collection, never a null — strong params drops a null on a key
//     permitted as a collection. See their own comment below.
//
//  3. Everything else keeps omitempty because it is Computed or defaulted, so the
//     plan always carries a concrete value and there is nothing to clear.
//
// Terraform resolves Optional-only attributes before calling Update, so the plan
// value is always known by the time it reaches this struct.
type UpdateUptimeMonitorInput struct {
	Name                *string `json:"name,omitempty"`
	Protocol            *string `json:"protocol,omitempty"`
	URL                 *string `json:"url,omitempty"`
	Hostname            *string `json:"hostname,omitempty"`
	HTTPMethod          *string `json:"http_method,omitempty"`
	IPVersion           *string `json:"ip_version,omitempty"`
	IntervalSeconds     *int    `json:"interval_seconds,omitempty"`
	TimeoutSeconds      *int    `json:"timeout_seconds,omitempty"`
	ConfirmationCount   *int    `json:"confirmation_count,omitempty"`
	KeywordAbsent       *bool   `json:"keyword_absent,omitempty"`
	FollowRedirects     *bool   `json:"follow_redirects,omitempty"`
	ExpectedStatusCodes []int   `json:"expected_status_codes,omitempty"`
	RecoveryCount       *int    `json:"recovery_count,omitempty"`

	// A pointer so that an empty list could travel: nil omits the key and
	// keeps the stored regions. The provider never sends [] (the schema refuses
	// `probe_region_ids = []`: the API reads it as every active region on a
	// create and leaves a monitor no region checks on an update).
	ProbeRegionIDs *[]int64 `json:"probe_region_ids,omitempty"`

	// The IP versions (#57) and the instance links (#64) are sent only when
	// the plan changes them, so nil omits the key and keeps the stored value.
	// Both are pointers so that an empty list could travel: host_ids clears
	// with [] (the API drops a null on it, a silent no-op), and ip_families
	// never is empty (its validator refuses [], which the API answers 422).
	// IPFamilies and IPVersion are never both set: the schema makes the two
	// attributes conflict, and the plan modifier leaves the other one unknown.
	IPFamilies *[]string `json:"ip_families,omitempty"`
	HostIDs    *[]string `json:"host_ids,omitempty"`

	// Protocol-scoped SCALARS: nil marshals as null and clears the stored value.
	// `NilClass` is a Rails permitted scalar, so strong params keeps the null and
	// the assignment goes through.
	Port          *int    `json:"port"`
	Keyword       *string `json:"keyword"`
	DNSRecordType *string `json:"dns_record_type"`
	CustomBody    *string `json:"custom_body"`
	ContentType   *string `json:"content_type"`

	// Protocol-scoped COLLECTIONS: a null does NOT clear these, so the caller
	// must always send a real collection — an empty one to clear.
	//
	// `monitor_params` permits them as `dns_expected_records: []` and
	// `custom_headers: {}`, and strong params' hash_filter skips a null on a
	// collection key. The PATCH is accepted, the stored value survives, and the
	// API keeps echoing values the plan says are null — "Provider produced
	// inconsistent result after apply" on the next apply. The server's own
	// swagger says so for the array key: "NOT nullable, which is the difference
	// that matters on a PATCH; strong params drops an explicit null sent to an
	// array key, so it is a silent no-op that leaves the stored expectation in
	// place." An empty array is normalised to null server-side, which is the end
	// state a cleared field wants.
	//
	// They stay pointers only so an UNKNOWN plan value can omit the key
	// entirely; Update never assigns nil for any other reason.
	DNSExpectedRecords *[]string          `json:"dns_expected_records,omitempty"`
	CustomHeaders      *map[string]string `json:"custom_headers,omitempty"`
}

// UptimeMonitorStatus is the lightweight payload returned by
// GET /api/v1/uptime_monitors/{id}/status. It is intended as a cheap polling
// target: it carries the liveness fields only, not the monitor configuration.
//
// Every optional field is a pointer so that a key the API omits decodes to nil
// and surfaces as null rather than as a misleading zero value.
//
// It has no ssl_expires_at: the endpoint has never served one (its first
// version, fivenines_server #967, rendered id, status, response_time_ms,
// last_error, last_check_at and next_check_at), so the field this struct used
// to decode was always nil. The certificate's expiry is on UptimeMonitor.
type UptimeMonitorStatus struct {
	ID          string  `json:"id"`
	Status      string  `json:"status"`
	LastCheckAt *string `json:"last_check_at"`
	NextCheckAt *string `json:"next_check_at"`
	LastError   *string `json:"last_error"`
	// ResponseTimeMs is the last SUCCESSFUL check's latency: a failing check
	// does not move it, so a monitor that is down reports the latency from
	// before the outage.
	ResponseTimeMs *int64                      `json:"response_time_ms"`
	Families       []UptimeMonitorStatusFamily `json:"families"`
}

// UptimeMonitorStatusFamily is one IP version in the status payload: a
// narrower entry than UptimeMonitorFamily.
type UptimeMonitorStatusFamily struct {
	Family       string  `json:"family"`
	Enabled      bool    `json:"enabled"`
	Status       *string `json:"status"`
	LastResultAt *string `json:"last_result_at"`
}

// ListUptimeMonitorsOptions holds the index filters accepted by
// GET /api/v1/uptime_monitors. Zero-valued fields are not sent.
type ListUptimeMonitorsOptions struct {
	// Status filters by current status: unknown, up, down, paused, recovering or degraded.
	Status string
	// Protocol filters by protocol: https, tcp, icmp or dns.
	Protocol string
	// Query is a case-insensitive substring match on the monitor NAME (the "q"
	// param). It does not search the url or hostname — IndexFilters::UPTIME_MONITORS
	// declares Search.new("q", columns: %i[name]).
	Query string
	// UpdatedSince returns only monitors updated at or after this ISO8601 timestamp.
	UpdatedSince string
	// HostID returns only the monitors linked to this instance (a uuid).
	HostID string
	// Order is the column to sort by, Direction is "asc" or "desc".
	Order     string
	Direction string
}

// ProbeRegion represents a monitoring probe region.
type ProbeRegion struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Slug   string `json:"slug"`
	Status string `json:"status"`
}

// Integration represents a notification channel.
//
// The API never serializes an integration's metadata (webhook URLs and signing
// secrets, verification tokens, PagerDuty routing keys), so none of the secrets
// accepted by CreateIntegration can ever be read back.
type Integration struct {
	ID        int64  `json:"id"`
	Type      string `json:"type"` // Backing class name, e.g. "WebhookIntegration"
	Name      string `json:"name"`
	Provider  string `json:"provider"`
	Enabled   bool   `json:"enabled"`
	Verified  bool   `json:"verified"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// IntegrationListOptions holds the server-side filters accepted by the
// integrations index. Zero values are omitted from the query string.
type IntegrationListOptions struct {
	// Type is the backing class name the `type` field returns
	// ("SlackIntegration"), not the short key CreateIntegrationInput takes
	// ("slack"). An unrecognised value is a 400, never an empty list.
	Type string
	// Enabled filters on the enabled flag. A pointer because false is a real
	// filter value and has to stay distinct from "not filtering".
	Enabled *bool
	// Q is a substring match on the name COLUMN only. A channel that was never
	// given a name is not matched: the name the API returns for one is the
	// channel's own identifier, which is not searchable.
	Q string
	// UpdatedSince keeps only channels updated at or after this timestamp.
	UpdatedSince string
	// Order is the column to sort on, Direction is "asc" or "desc".
	Order     string
	Direction string
}

// CreateIntegrationInput is the request body for creating an integration.
// Which fields are required depends on Type; see CreateIntegration.
type CreateIntegrationInput struct {
	Type       string `json:"type"`
	Name       string `json:"name,omitempty"`
	URL        string `json:"url,omitempty"`         // webhook, mattermost
	Secret     string `json:"secret,omitempty"`      // webhook
	RoutingKey string `json:"routing_key,omitempty"` // pagerduty
	UserKey    string `json:"user_key,omitempty"`    // pushover
	AppToken   string `json:"app_token,omitempty"`   // pushover
	Email      string `json:"email,omitempty"`       // email
}

// WebhookVerification carries the one-shot webhook credentials returned by the
// call that mints them. They live in metadata and are never readable again.
type WebhookVerification struct {
	VerificationHeader         string `json:"verification_header"`
	VerificationToken          string `json:"verification_token"`
	VerificationTokenExpiresAt string `json:"verification_token_expires_at"`
	Instructions               string `json:"instructions"`
	// Secret is the HMAC-SHA256 signing key, returned on webhook creation only.
	Secret string `json:"secret"`
}

// EmailVerification is returned by CreateIntegration for type=email. No
// integration exists yet at that point: the ID addresses a pending
// verification code, not a channel.
type EmailVerification struct {
	ID         int64  `json:"id"`
	Email      string `json:"email"`
	ExpiresAt  string `json:"expires_at"`
	VerifyPath string `json:"verify_path"`
}

// CreateIntegrationResult is the outcome of CreateIntegration.
//
// Exactly one of Integration or EmailVerification is set: type=email returns
// 202 with a pending verification and no channel, every other type returns 201
// with the created channel. Webhook is set only for type=webhook.
type CreateIntegrationResult struct {
	Integration       *Integration
	Webhook           *WebhookVerification
	EmailVerification *EmailVerification
}

// IncidentListOptions holds the server-side filters accepted by the incidents
// index. Zero values are omitted from the query string.
//
// Every index rejects an unknown query parameter with a 400 listing the ones it
// accepts, so a mistyped filter can never be silently ignored and read back as
// "there are none". That makes the set of keys sent here part of the contract:
// only the fields below are ever put on the wire.
type IncidentListOptions struct {
	// Status filters by incident state: unknown, warning, resolved, open, muted
	// or acknowledged.
	Status string
	// Q is a case-insensitive substring match on the title.
	Q string
	// HostID, TaskID and UptimeMonitorID are uuids; WorkflowID is an integer, and
	// is a pointer so that "not filtering" stays distinct from workflow 0.
	HostID          string
	TaskID          string
	UptimeMonitorID string
	WorkflowID      *int64
	// From and To bound the incident's ACTIVE WINDOW, not its created_at: an
	// incident that opened last week and is still open matches a From of
	// yesterday. The range is half-open ([From, To)) and an inverted window is a
	// 400 from the API, not an empty list.
	From string
	To   string
	// UpdatedSince keeps only incidents updated at or after this timestamp.
	UpdatedSince string
	// Order is the column to sort on, Direction is "asc" or "desc".
	Order     string
	Direction string
}

// Incident represents an alert triggered by a workflow or manually.
type Incident struct {
	ID      int64  `json:"id"`
	Title   string `json:"title"`
	Summary string `json:"summary"`
	Status  string `json:"status"`
	// Public is whether the incident is shown on the organization's public
	// status pages. Set with PATCH /api/v1/incidents/{id}/visibility.
	Public bool `json:"public"`
	// Announcement marks an organization-wide incident: opened by hand with no
	// resource linked, shown on EVERY public status page of the organization.
	Announcement *bool `json:"announcement"`
	// PublishedAt is when the incident FIRST became public, null if never. The
	// first publication emails the status page subscribers; a later one does
	// not.
	PublishedAt     *string `json:"published_at"`
	HostID          *string `json:"host_id"`
	WorkflowID      *int64  `json:"workflow_id"`
	TaskID          *string `json:"task_id"`
	UptimeMonitorID *string `json:"uptime_monitor_id"`
	StartedAt       *string `json:"started_at"`
	EndedAt         *string `json:"ended_at"`
	// DurationSeconds is whole seconds: the model rounds it down, despite the
	// spec's fractional example.
	DurationSeconds *int64 `json:"duration_seconds"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
}

// NetworkDevice represents a monitored network device (SNMP).
type NetworkDevice struct {
	ID                string  `json:"id"` // UUID
	Name              string  `json:"name"`
	IPAddress         string  `json:"ip_address"`
	PollingHostID     *string `json:"polling_host_id"`
	DeviceType        *string `json:"device_type"`
	PollingInterval   int     `json:"polling_interval"`
	SNMPVersion       *string `json:"snmp_version"`
	SNMPUsername      *string `json:"snmp_username"`
	SNMPSecurityLevel *string `json:"snmp_security_level"`
	SNMPAuthProtocol  *string `json:"snmp_auth_protocol"`
	SNMPPrivProtocol  *string `json:"snmp_priv_protocol"`
	MaintenanceMode   bool    `json:"maintenance_mode"`
	Status            *string `json:"status"`
	// NotPolledReason says why nothing is polling the device right now, null
	// while it is being polled. When it is set, Status is the last poll's
	// result and stale.
	NotPolledReason *string `json:"not_polled_reason"`
	Vendor          *string `json:"vendor"`
	Model           *string `json:"model"`
	SysName         *string `json:"sys_name"`
	LastPolledAt    *string `json:"last_polled_at"`
	// Reachability. ConsecutiveFailures counts failed polls in a row and resets
	// on success; Status flips to "unreachable" at 3. LastErrorType/Message are
	// cleared on the next successful poll (message truncated at 500 chars).
	ConsecutiveFailures int     `json:"consecutive_failures"`
	LastErrorType       *string `json:"last_error_type"`
	LastErrorMessage    *string `json:"last_error_message"`
	CreatedAt           string  `json:"created_at"`
	UpdatedAt           string  `json:"updated_at"`
}

// CreateNetworkDeviceInput is the request body for creating a network device.
type CreateNetworkDeviceInput struct {
	Name              string  `json:"name"`
	IPAddress         string  `json:"ip_address"`
	PollingHostID     *string `json:"polling_host_id,omitempty"`
	DeviceType        string  `json:"device_type,omitempty"`
	PollingInterval   *int    `json:"polling_interval,omitempty"`
	SNMPVersion       string  `json:"snmp_version,omitempty"`
	SNMPCommunity     string  `json:"snmp_community,omitempty"`
	SNMPUsername      string  `json:"snmp_username,omitempty"`
	SNMPSecurityLevel string  `json:"snmp_security_level,omitempty"`
	SNMPAuthProtocol  string  `json:"snmp_auth_protocol,omitempty"`
	SNMPAuthPassword  string  `json:"snmp_auth_password,omitempty"`
	SNMPPrivProtocol  string  `json:"snmp_priv_protocol,omitempty"`
	SNMPPrivPassword  string  `json:"snmp_priv_password,omitempty"`
}

// UpdateNetworkDeviceInput is the request body for updating a network device.
//
// polling_host_id and snmp_username carry NO omitempty: they are Optional-only,
// so a nil pointer marshals as an explicit null and clears the stored value.
//
// The SNMP credentials keep omitempty on purpose. They are write-only — the API
// never returns them and treats a blank value as "keep what is stored" — so an
// unset plan value must omit the key. Sending null there would wipe a working
// credential on every unrelated update.
type UpdateNetworkDeviceInput struct {
	Name              *string `json:"name,omitempty"`
	IPAddress         *string `json:"ip_address,omitempty"`
	PollingHostID     *string `json:"polling_host_id"`
	DeviceType        *string `json:"device_type,omitempty"`
	PollingInterval   *int    `json:"polling_interval,omitempty"`
	SNMPVersion       *string `json:"snmp_version,omitempty"`
	SNMPCommunity     *string `json:"snmp_community,omitempty"`
	SNMPUsername      *string `json:"snmp_username"`
	SNMPSecurityLevel *string `json:"snmp_security_level,omitempty"`
	SNMPAuthProtocol  *string `json:"snmp_auth_protocol,omitempty"`
	SNMPAuthPassword  *string `json:"snmp_auth_password,omitempty"`
	SNMPPrivProtocol  *string `json:"snmp_priv_protocol,omitempty"`
	SNMPPrivPassword  *string `json:"snmp_priv_password,omitempty"`
}

// StatusPage represents a public status page.
type StatusPage struct {
	ID                          int64            `json:"id"`
	Name                        string           `json:"name"`
	Slug                        string           `json:"slug"`
	Description                 *string          `json:"description"`
	Public                      bool             `json:"public"`
	Uptime                      bool             `json:"uptime"`
	CustomDomain                *string          `json:"custom_domain"`
	CustomDomainEnabled         bool             `json:"custom_domain_enabled"`
	CustomFooter                *string          `json:"custom_footer"`
	CustomFooterEnabled         bool             `json:"custom_footer_enabled"`
	IncidentsHistoryEnabled     bool             `json:"incidents_history_enabled"`
	ThemeVariant                *string          `json:"theme_variant"`
	ContactURL                  *string          `json:"contact_url"`
	SubscriptionsEnabled        bool             `json:"subscriptions_enabled"`
	UptimeGreenToleranceSeconds int64            `json:"uptime_green_tolerance_seconds"`
	UptimeWindowDays            int64            `json:"uptime_window_days"`
	SearchIndexingEnabled       bool             `json:"search_indexing_enabled"`
	LogoURL                     *string          `json:"logo_url"`
	Sections                    []string         `json:"sections"`
	Items                       []StatusPageItem `json:"items"`
	CreatedAt                   string           `json:"created_at"`
	UpdatedAt                   string           `json:"updated_at"`

	// Read-only. Pointers because a server that predates them omits them, and
	// a missing key has to map to a Terraform null rather than "".
	BadgeVisibility          *string                             `json:"badge_visibility"`
	CustomDomainStatus       *string                             `json:"custom_domain_status"`
	CustomDomainVerification *StatusPageCustomDomainVerification `json:"custom_domain_verification"`
}

// StatusPageCustomDomainVerification is the DNS proof of ownership a custom
// domain needs before the page is served on it: the two records to publish and
// what the hourly check last saw. The API returns null until a saved domain has
// its TXT token, and for an organization the proof rule has not reached yet.
type StatusPageCustomDomainVerification struct {
	CNAMERecord   *StatusPageDNSRecord `json:"cname_record"`
	TXTRecord     *StatusPageDNSRecord `json:"txt_record"`
	VerifiedAt    *string              `json:"verified_at"`
	GraceUntil    *string              `json:"grace_until"`
	LastCheckedAt *string              `json:"last_checked_at"`
	LastError     *string              `json:"last_error"`
}

// StatusPageDNSRecord is one DNS record to publish at the domain's provider.
type StatusPageDNSRecord struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// StatusPageItem represents an item on a status page as the API reports it.
// Position is response-only: the API derives it from the order of the items
// array that was last written, and rejects it as an input.
type StatusPageItem struct {
	ItemType     string  `json:"item_type"`
	ItemID       string  `json:"item_id"`
	Position     int     `json:"position"`
	DisplayLabel *string `json:"display_label"`
	Description  *string `json:"description"`
	Section      *string `json:"section"`
}

// StatusPageItemInput is an item as sent to the API. There is no position: the
// array order is the display order. The nullable fields carry the "preserves on
// nil" tag because their Terraform attributes are Optional+Computed, so an
// omitted label keeps whatever was curated in the dashboard.
type StatusPageItemInput struct {
	ItemType     string  `json:"item_type"`
	ItemID       string  `json:"item_id"`
	DisplayLabel *string `json:"display_label,omitempty"`
	Description  *string `json:"description,omitempty"`
	Section      *string `json:"section,omitempty"`
}

// CreateStatusPageInput is the request body for creating a status page.
//
// The nullable strings are pointers for the same reason the update input uses
// them: as plain strings with omitempty an explicit `description = ""` is
// dropped from the body, the API stores null, and the read maps that back to a
// Terraform null the plan never asked for.
type CreateStatusPageInput struct {
	Name                        string                 `json:"name"`
	Description                 *string                `json:"description,omitempty"`
	Public                      *bool                  `json:"public,omitempty"`
	Uptime                      *bool                  `json:"uptime,omitempty"`
	CustomDomain                *string                `json:"custom_domain,omitempty"`
	CustomDomainEnabled         *bool                  `json:"custom_domain_enabled,omitempty"`
	CustomFooter                *string                `json:"custom_footer,omitempty"`
	CustomFooterEnabled         *bool                  `json:"custom_footer_enabled,omitempty"`
	IncidentsHistoryEnabled     *bool                  `json:"incidents_history_enabled,omitempty"`
	ThemeVariant                string                 `json:"theme_variant,omitempty"`
	ContactURL                  *string                `json:"contact_url,omitempty"`
	SubscriptionsEnabled        *bool                  `json:"subscriptions_enabled,omitempty"`
	UptimeGreenToleranceSeconds *int64                 `json:"uptime_green_tolerance_seconds,omitempty"`
	UptimeWindowDays            *int64                 `json:"uptime_window_days,omitempty"`
	SearchIndexingEnabled       *bool                  `json:"search_indexing_enabled,omitempty"`
	Logo                        *string                `json:"logo,omitempty"`
	Sections                    *[]string              `json:"sections,omitempty"`
	Items                       *[]StatusPageItemInput `json:"items,omitempty"`
}

// UpdateStatusPageInput is the request body for updating a status page.
//
// Items and Sections are pointers to slices, not plain slices: a nil pointer
// omits the key while a pointer to an empty slice marshals as an explicit [].
// Emptying a page needs that [] — a plain slice with omitempty marshals an
// empty list to nothing, which the API reads as "preserve the current items".
//
// Logo is the one field here that clears on nil. Its Terraform attribute is
// Optional-only because the API never echoes the image back, so there is
// nothing for a Computed value to resolve to and the configuration is the only
// source of truth: dropping `logo` from a configuration deletes the logo.
type UpdateStatusPageInput struct {
	Name                        *string                `json:"name,omitempty"`
	Description                 *string                `json:"description,omitempty"`
	Public                      *bool                  `json:"public,omitempty"`
	Uptime                      *bool                  `json:"uptime,omitempty"`
	CustomDomain                *string                `json:"custom_domain,omitempty"`
	CustomDomainEnabled         *bool                  `json:"custom_domain_enabled,omitempty"`
	CustomFooter                *string                `json:"custom_footer,omitempty"`
	CustomFooterEnabled         *bool                  `json:"custom_footer_enabled,omitempty"`
	IncidentsHistoryEnabled     *bool                  `json:"incidents_history_enabled,omitempty"`
	ThemeVariant                *string                `json:"theme_variant,omitempty"`
	ContactURL                  *string                `json:"contact_url,omitempty"`
	SubscriptionsEnabled        *bool                  `json:"subscriptions_enabled,omitempty"`
	UptimeGreenToleranceSeconds *int64                 `json:"uptime_green_tolerance_seconds,omitempty"`
	UptimeWindowDays            *int64                 `json:"uptime_window_days,omitempty"`
	SearchIndexingEnabled       *bool                  `json:"search_indexing_enabled,omitempty"`
	Logo                        *string                `json:"logo"`
	Sections                    *[]string              `json:"sections,omitempty"`
	Items                       *[]StatusPageItemInput `json:"items,omitempty"`
}

// ListHostGroupsOptions holds the index filters accepted by
// GET /api/v1/host_groups. Zero-valued fields are not sent — the endpoint
// rejects unknown query parameters with a 400 and the accepted list, so a
// mistyped filter can never be silently ignored and read back as "there are
// none".
type ListHostGroupsOptions struct {
	// Query is a case-insensitive substring match on the group name (the "q"
	// param). A "%" in the term matches a literal percent sign.
	Query string
	// UpdatedSince returns only groups updated at or after this ISO8601
	// timestamp. Inclusive, and it surfaces creates and updates only: a deleted
	// group leaves no tombstone. Repositioning writes position without touching
	// updated_at, so a reorder does not move this cursor.
	UpdatedSince string
	// Order is the column to sort by: position, name, created_at or updated_at.
	// Direction is "asc" or "desc".
	Order     string
	Direction string
}

// HostGroup represents a named group of monitored hosts.
//
// Position is a plain int64 rather than a pointer, against the nullable-fields
// convention above, because the API documents it as a column defaulting to 0
// rather than a nullable one: every group has a position, and 0 is the real
// value carried by groups that were never explicitly ordered.
type HostGroup struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Position  int64  `json:"position"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// CreateHostGroupInput is the request body for creating a host group.
type CreateHostGroupInput struct {
	Name string `json:"name"`
	// Position is 1-based. Omitted, the group is created on top of the list.
	Position *int64 `json:"position,omitempty"`
}

// UpdateHostGroupInput is the request body for updating a host group.
type UpdateHostGroupInput struct {
	Name     *string `json:"name,omitempty"`
	Position *int64  `json:"position,omitempty"`
}

// ListServicesOptions holds the index filters accepted by GET /api/v1/services:
// the same vocabulary as ListHostGroupsOptions, since the host group endpoint
// is a facade over the same table. Zero-valued fields are not sent; the
// endpoint rejects an unknown query parameter with a 400.
type ListServicesOptions struct {
	// Query is a case-insensitive substring match on the service name (the "q"
	// param). A "%" in the term matches a literal percent sign.
	Query string
	// UpdatedSince returns only services updated at or after this ISO8601
	// timestamp. Inclusive. A membership change and a rename move it; writing
	// the deprecated position does not.
	UpdatedSince string
	// Order is the column to sort by: name (the default), created_at,
	// updated_at, or the deprecated position. Direction is "asc" or "desc".
	Order     string
	Direction string
}

// Service is a named, many-to-many container of instances, uptime monitors,
// tasks and network devices: what the API used to call a host group.
//
// The deprecated `position` is not decoded: it orders nothing since the
// server's #2723, and the provider does not expose it on services.
type Service struct {
	ID          string  `json:"id"` // UUID
	Name        string  `json:"name"`
	Description *string `json:"description"`
	// HostGroupID is the integer this service answers to on the deprecated
	// /api/v1/host_groups facade, published for one release so a
	// fivenines_host_group state can be joined to the service. Null, or absent,
	// once the server drops it.
	HostGroupID      *int64   `json:"host_group_id"`
	HostIDs          []string `json:"host_ids"`
	UptimeMonitorIDs []string `json:"uptime_monitor_ids"`
	TaskIDs          []string `json:"task_ids"`
	NetworkDeviceIDs []string `json:"network_device_ids"`
	CreatedAt        string   `json:"created_at"`
	UpdatedAt        string   `json:"updated_at"`
}

// ServiceInput is the request body for creating and updating a service.
//
// Each member list REPLACES that type's membership on the server (only the
// members the token can reach), so they are pointers with omitempty: nil omits
// the key and leaves the membership alone, and a pointer to an empty slice
// sends the `[]` that empties it. Description has no omitempty: the provider
// owns it, so a nil sends the null that clears it.
type ServiceInput struct {
	Name             string    `json:"name"`
	Description      *string   `json:"description"`
	HostIDs          *[]string `json:"host_ids,omitempty"`
	UptimeMonitorIDs *[]string `json:"uptime_monitor_ids,omitempty"`
	TaskIDs          *[]string `json:"task_ids,omitempty"`
	NetworkDeviceIDs *[]string `json:"network_device_ids,omitempty"`
}

// MQTTBroker represents an MQTT broker watched by one of your agent hosts.
// Credentials are encrypted at rest and never returned: UsernameSet and
// PasswordSet report only whether one is stored.
type MQTTBroker struct {
	ID                string  `json:"id"` // UUID
	Name              string  `json:"name"`
	Host              string  `json:"host"`
	Port              int     `json:"port"`
	TLS               bool    `json:"tls"`
	UsernameSet       bool    `json:"username_set"`
	PasswordSet       bool    `json:"password_set"`
	WatcherHostID     *string `json:"watcher_host_id"`
	Status            string  `json:"status"`
	LastErrorMessage  *string `json:"last_error_message"`
	LastConnectedAt   *string `json:"last_connected_at"`
	LastSyncedAt      *string `json:"last_synced_at"`
	Stale             bool    `json:"stale"`
	TopicMonitorCount int     `json:"topic_monitor_count"`
	CreatedAt         string  `json:"created_at"`
	UpdatedAt         string  `json:"updated_at"`
}

// CreateMQTTBrokerInput is the request body for creating an MQTT broker.
//
// Nothing is stored yet, so every optional field is `,omitempty`: an absent
// credential or watcher is simply not mentioned rather than nulled.
type CreateMQTTBrokerInput struct {
	Name          string  `json:"name"`
	Host          string  `json:"host"`
	Port          *int    `json:"port,omitempty"`
	TLS           *bool   `json:"tls,omitempty"`
	Username      *string `json:"username,omitempty"`
	Password      *string `json:"password,omitempty"`
	WatcherHostID *string `json:"watcher_host_id,omitempty"`
}

// UpdateMQTTBrokerInput is the request body for updating an MQTT broker.
//
// Username and Password are write-only and preserve on nil, the same call the
// three SNMP credentials make: neither is readable over this API, so a caller
// that reads a broker back and PATCHes it has nothing to send for either one,
// and an explicit null would wipe a working credential on an unrelated edit.
// The server reads a blank string the same way, which is why the resource
// rejects one at plan time rather than sending it. Clearing a credential is
// therefore a dashboard action, not a Terraform one.
type UpdateMQTTBrokerInput struct {
	Name     *string `json:"name,omitempty"`
	Host     *string `json:"host,omitempty"`
	Port     *int    `json:"port,omitempty"`
	TLS      *bool   `json:"tls,omitempty"`
	Username *string `json:"username,omitempty"`
	Password *string `json:"password,omitempty"`
	// Readable, Optional-only, and the configuration owns it: dropping
	// watcher_host_id has to unassign the watcher, which only an explicit null
	// can do. Until one is assigned the broker collects nothing.
	WatcherHostID *string `json:"watcher_host_id"`
}

// MQTTTopicMonitor represents one topic filter watched on a broker, with a
// freshness timeout, a payload expectation, or both. Each one counts toward the
// organization's monitor limit.
type MQTTTopicMonitor struct {
	ID                string  `json:"id"` // UUID
	MQTTBrokerID      string  `json:"mqtt_broker_id"`
	TopicFilter       string  `json:"topic_filter"`
	StaleAfterSeconds *int64  `json:"stale_after_seconds"`
	MatchKind         *string `json:"match_kind"`
	ExpectedValue     *string `json:"expected_value"`
	JSONKey           *string `json:"json_key"`
	CapturePayload    bool    `json:"capture_payload"`
	// Derived server-side
	EffectiveCapturePayload bool    `json:"effective_capture_payload"`
	FreshnessCheck          bool    `json:"freshness_check"`
	PayloadCheck            bool    `json:"payload_check"`
	ExactTopic              bool    `json:"exact_topic"`
	SubscribedSince         *string `json:"subscribed_since"`
	Capped                  bool    `json:"capped"`
	CreatedAt               string  `json:"created_at"`
	UpdatedAt               string  `json:"updated_at"`
}

// CreateMQTTTopicMonitorInput is the request body for creating a topic monitor.
type CreateMQTTTopicMonitorInput struct {
	TopicFilter       string  `json:"topic_filter"`
	StaleAfterSeconds *int64  `json:"stale_after_seconds,omitempty"`
	MatchKind         *string `json:"match_kind,omitempty"`
	ExpectedValue     *string `json:"expected_value,omitempty"`
	JSONKey           *string `json:"json_key,omitempty"`
	CapturePayload    *bool   `json:"capture_payload,omitempty"`
}

// UpdateMQTTTopicMonitorInput is the request body for updating a topic monitor.
//
// The checks are Optional-only and the configuration owns them: dropping
// stale_after_seconds or match_kind has to remove that check, which only an
// explicit null can do. A monitor must keep at least one, so clearing the only
// one is a 422 — ValidateConfig catches that at plan time.
type UpdateMQTTTopicMonitorInput struct {
	TopicFilter       *string `json:"topic_filter,omitempty"`
	StaleAfterSeconds *int64  `json:"stale_after_seconds"`
	MatchKind         *string `json:"match_kind"`
	ExpectedValue     *string `json:"expected_value"`
	JSONKey           *string `json:"json_key"`
	// Optional+Computed with a schema default, so the plan always holds a
	// concrete value and nil never reaches this tag. It stays omitempty because
	// the column is NOT NULL and an explicit null is a documented 400.
	CapturePayload *bool `json:"capture_payload,omitempty"`
}

// APIToken represents a bearer credential for this API.
//
// The plaintext value is NOT part of this struct's normal life: the server
// stores only a SHA-256 digest, so `Token` is populated by CreateAPIToken and
// by nothing else, ever. `TokenPrefix` (the first 8 characters) is what
// identifies a row against a secret you already hold.
type APIToken struct {
	ID          int64    `json:"id"`
	Name        string   `json:"name"`
	TokenPrefix string   `json:"token_prefix"`
	Scopes      []string `json:"scopes"`
	ExpiresAt   *string  `json:"expires_at"`
	LastUsedAt  *string  `json:"last_used_at"`
	RevokedAt   *string  `json:"revoked_at"`
	Active      bool     `json:"active"`
	CreatedAt   string   `json:"created_at"`
	UpdatedAt   string   `json:"updated_at"`
	// Token is the plaintext bearer value, returned by the create call only.
	Token string `json:"token,omitempty"`
}

// CreateAPITokenInput is the request body for creating an API token.
//
// There is no update counterpart: the API exposes create, list and revoke, so
// every field here is immutable once minted.
type CreateAPITokenInput struct {
	Name string `json:"name"`
	// Scopes accepts "read" and/or "write". Omitted means ["read"]; an explicit
	// empty array is refused (422) rather than treated as the default.
	Scopes []string `json:"scopes,omitempty"`
	// ExpiresAt is ISO 8601 and must be in the future. Omitted means a token
	// that never expires.
	ExpiresAt *string `json:"expires_at,omitempty"`
}

// EnrollmentToken represents a bootstrap credential an agent presents to
// /collect to self-enroll a host.
type EnrollmentToken struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Active bool   `json:"active"`
	// Default marks the organization's default token, the one the dashboard's
	// Add instance hands out. The API never deletes it (DELETE answers 422,
	// the same status as a used token) and a revoked former default keeps the
	// flag. It is set when the token is created and never changes afterwards.
	Default              bool    `json:"default"`
	HostsRegisteredCount int64   `json:"hosts_registered_count"`
	LastUsedAt           *string `json:"last_used_at"`
	CreatedAt            string  `json:"created_at"`
	UpdatedAt            string  `json:"updated_at"`

	// Create-only. The API serializes these two for POST /enrollment_tokens and
	// nothing else: the index and revoke responses are metadata, so a read can
	// never be replayed into a host enrollment. Both are empty on every response
	// but the create one.
	Token          string `json:"token"`
	InstallCommand string `json:"install_command"`
}

// CreateEnrollmentTokenInput is the request body for creating an enrollment
// token. The API accepts a name and nothing else — there is no expiry or
// registration cap to set, and no update endpoint to change the name later.
type CreateEnrollmentTokenInput struct {
	Name string `json:"name"`
}

// --- Dashboards ---

// Dashboard is the full dashboard definition: its sections, its panels and the
// grid each panel sits in.
type Dashboard struct {
	ID                 int64              `json:"id"`
	Name               *string            `json:"name"`
	Description        *string            `json:"description"`
	Shared             bool               `json:"shared"`
	ShareURL           *string            `json:"share_url"`
	SectionCount       int64              `json:"section_count"`
	VisualizationCount int64              `json:"visualization_count"`
	Sections           []DashboardSection `json:"sections"`
	Visualizations     []Visualization    `json:"visualizations"`
	CreatedAt          string             `json:"created_at"`
	UpdatedAt          string             `json:"updated_at"`
}

// DashboardSection is a collapsible group of panels (a Grafana-style row).
type DashboardSection struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Position  int64  `json:"position"`
	Collapsed bool   `json:"collapsed"`
}

// Visualization is one panel on a dashboard, in the API's published shape:
// layout + targets + an allowlisted options object, with chart_type hoisted to
// the top level.
type Visualization struct {
	ID          int64                `json:"id"`
	Title       *string              `json:"title"`
	Description *string              `json:"description"`
	Metric      string               `json:"metric"`
	TargetKind  string               `json:"target_kind"`
	ChartType   string               `json:"chart_type"`
	Section     *string              `json:"section"`
	Layout      VisualizationLayout  `json:"layout"`
	Targets     VisualizationTargets `json:"targets"`
	// HostScope is which instances the panel reads: "organization" or
	// "selected" on a CVE panel (never null there); "organization" or null on
	// an instance metric's panel, where null means it charts targets.hosts;
	// null for every other metric.
	HostScope *string `json:"host_scope"`
	// SelectedHostsDeleted is read-only: host_scope is "selected" and none of
	// those instances exists any more, so the panel answers nothing.
	SelectedHostsDeleted bool                 `json:"selected_hosts_deleted"`
	Options              VisualizationOptions `json:"options"`
	QueryResources       []string             `json:"query_resources"`
	CreatedAt            string               `json:"created_at"`
	UpdatedAt            string               `json:"updated_at"`
}

// VisualizationLayout is a panel's grid geometry in 24-column gridstack space,
// relative to the panel's own section. Omitted fields fall back to the
// dashboard's own placement on create.
type VisualizationLayout struct {
	X *int64 `json:"x,omitempty"`
	Y *int64 `json:"y,omitempty"`
	W *int64 `json:"w,omitempty"`
	H *int64 `json:"h,omitempty"`
}

// VisualizationTargets is the read shape of a panel's entities. All six keys
// are always present; at most one is ever non-empty (a CVE panel's optional
// instance filter aside).
type VisualizationTargets struct {
	Hosts           []string `json:"hosts"`
	UptimeMonitors  []string `json:"uptime_monitors"`
	Tasks           []string `json:"tasks"`
	NetworkDevices  []string `json:"network_devices"`
	CephClusters    []string `json:"ceph_clusters"`
	ProxmoxClusters []string `json:"proxmox_clusters"`
}

// VisualizationTargetsInput is the write shape of a panel's entities. The
// pointers are load-bearing: on PATCH a kind that is omitted is left alone and
// a kind that is sent is replaced, so clearing one requires sending an explicit
// empty array rather than dropping the key.
type VisualizationTargetsInput struct {
	Hosts           *[]string `json:"hosts,omitempty"`
	UptimeMonitors  *[]string `json:"uptime_monitors,omitempty"`
	Tasks           *[]string `json:"tasks,omitempty"`
	NetworkDevices  *[]string `json:"network_devices,omitempty"`
	CephClusters    *[]string `json:"ceph_clusters,omitempty"`
	ProxmoxClusters *[]string `json:"proxmox_clusters,omitempty"`
}

// VisualizationOptions is a panel's settings, on read and on write alike.
//
// None of these carry omitempty on purpose. The API's null contract says an
// option the panel does not store reads back as null and an explicit null on
// write clears it back to the metric's default, so a nil pointer must marshal
// to `null` rather than vanish - that is what makes the block declarative.
type VisualizationOptions struct {
	Reducer         *string  `json:"reducer"`
	GroupBy         *string  `json:"group_by"`
	Dimensions      []string `json:"dimensions"`
	Limit           *int64   `json:"limit"`
	Stacked         *bool    `json:"stacked"`
	IncidentOverlay *bool    `json:"incident_overlay"`
	Sparkline       *bool    `json:"sparkline"`
	Max             *float64 `json:"max"`
	// ShowLegend: null (never set) is on, false hides the legend, and an
	// explicit null clears it back to on.
	ShowLegend *bool `json:"show_legend"`
	// SeriesLimit is how many series a time-series panel keeps, 1 to 50; null
	// is the metric's own cap. Not Limit, which is the top_n and pie cap.
	SeriesLimit *int64 `json:"series_limit"`
}

// CreateDashboardInput is the request body for creating a dashboard. Sections
// and panels are deliberately not included: they have their own endpoints, and
// the provider models them as their own resources.
type CreateDashboardInput struct {
	Name string `json:"name"`
	// Omitted rather than nulled when absent: there is nothing to clear on a
	// dashboard that does not exist yet, which is the same call CreateStatusPageInput
	// makes for its own description.
	Description *string `json:"description,omitempty"`
}

// UpdateDashboardInput is the request body for updating a dashboard. Only the
// dashboard's own fields - a body carrying sections or visualizations is
// refused with a 422.
type UpdateDashboardInput struct {
	Name        string  `json:"name"`
	Description *string `json:"description"`
}

// DashboardSectionInput is the request body for creating or updating a section.
// Position is the index the section should end up at, not a relative move.
type DashboardSectionInput struct {
	Name      string `json:"name,omitempty"`
	Collapsed *bool  `json:"collapsed,omitempty"`
	Position  *int64 `json:"position,omitempty"`
}

// VisualizationInput is the request body for creating or updating a panel.
// Metric is required on create only.
type VisualizationInput struct {
	Title       *string                    `json:"title"`
	Description *string                    `json:"description"`
	Metric      string                     `json:"metric,omitempty"`
	ChartType   string                     `json:"chart_type,omitempty"`
	Section     *string                    `json:"section"`
	Layout      *VisualizationLayout       `json:"layout,omitempty"`
	Targets     *VisualizationTargetsInput `json:"targets,omitempty"`
	// HostScope is omitted when the configuration does not set it: the API
	// then derives it from targets.hosts when those are sent and leaves it alone
	// otherwise, so sending nothing is what leaves a scope chosen in the
	// dashboard in place.
	HostScope *string               `json:"host_scope,omitempty"`
	Options   *VisualizationOptions `json:"options,omitempty"`
}

// DashboardTemplate is one entry in the dashboard-template catalog.
type DashboardTemplate struct {
	Slug              string   `json:"slug"`
	Name              string   `json:"name"`
	Description       string   `json:"description"`
	Category          string   `json:"category"`
	Icon              string   `json:"icon"`
	TargetKinds       []string `json:"target_kinds"`
	PanelCount        int64    `json:"panel_count"`
	SectionCount      int64    `json:"section_count"`
	Available         bool     `json:"available"`
	UnavailableReason *string  `json:"unavailable_reason"`
}

// InstantiateDashboardTemplateInput is the request body for building a template.
type InstantiateDashboardTemplateInput struct {
	Slug        string `json:"slug"`
	Name        string `json:"name,omitempty"`
	DashboardID *int64 `json:"dashboard_id,omitempty"`
}

// DashboardTemplateResult is what a template instantiation actually built.
// Skipped is the honest half: a template declares panels for software the
// organization may not run, and those are dropped rather than created blank.
type DashboardTemplateResult struct {
	Dashboard    Dashboard               `json:"dashboard"`
	Section      *DashboardSection       `json:"section"`
	CreatedCount int64                   `json:"created_count"`
	Skipped      []DashboardTemplateSkip `json:"skipped"`
	SkipSummary  []string                `json:"skip_summary"`
}

// DashboardTemplateSkip is one panel a template instantiation did not create.
type DashboardTemplateSkip struct {
	Title  string `json:"title"`
	Reason string `json:"reason"`
}

// Machine-readable error codes from the public API contract's error table —
// the vocabulary for reading APIError.Code, so callers match a constant instead
// of a string literal.
//
// Two things are true about them and both matter. The PUBLIC envelope currently
// DISCARDS the code (only the partner envelope renders one), so APIError.Code
// is empty against today's server on every path. And no decision in this client
// branches on a code: IsNotFound deliberately reads the STATUS alone, because a
// predicate that authorises removing a resource from Terraform state must not
// widen onto a field the transport does not guarantee. Codes are surfaced in
// Error() and available to callers; nothing may REQUIRE one to work.
const (
	ErrCodeUnknownParameter    = "unknown_parameter"
	ErrCodeInvalidFilter       = "invalid_filter"
	ErrCodeInvalidBody         = "invalid_body"
	ErrCodeMissingParameter    = "missing_parameter"
	ErrCodeInvalidDryRunHeader = "invalid_dry_run_header"
	ErrCodeForbidden           = "forbidden"
	ErrCodeNotFound            = "not_found"
)

// APIError represents an error response from the API.
//
// The public API (/api/v1) error envelope is `{"error", "request_id"}`, except
// on a 422 validation failure, which renders `{"errors": [...]}` alone — no
// message and no request_id. RequestID therefore falls back to the X-Request-Id
// response header (set on every response); see parseError.
type APIError struct {
	StatusCode int
	Message    string   `json:"error"`
	Errors     []string `json:"errors"`
	// Code is the machine-readable code from the contract's error table. Empty
	// against a server whose public envelope drops it — always keep a
	// status-code fallback when branching on it.
	Code string `json:"code"`
	// RequestID is what a support ticket should quote.
	RequestID string `json:"request_id"`
}

func (e *APIError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "API error %d", e.StatusCode)
	if e.Code != "" {
		fmt.Fprintf(&b, " [%s]", e.Code)
	}
	if len(e.Errors) > 0 {
		fmt.Fprintf(&b, ": %v", e.Errors)
	} else if e.Message != "" {
		fmt.Fprintf(&b, ": %s", e.Message)
	}
	// Appended here rather than at each call site so every diagnostic that
	// renders err.Error() carries it without the resource layer opting in.
	if e.RequestID != "" {
		fmt.Fprintf(&b, " (request_id: %s)", e.RequestID)
	}
	return b.String()
}

// AsAPIError returns err as an *APIError, or nil if it is not one.
func AsAPIError(err error) *APIError {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr
	}
	return nil
}

// IsNotFound reports whether err is a 404 — the resource is gone and Terraform
// should drop it from state rather than fail.
//
// The STATUS decides, never Code. This predicate authorises state removal, so a
// false positive silently drops a live resource out of Terraform's management;
// the status is the one signal the transport guarantees. Matching Code too
// would widen that authority onto a field the public envelope does not even
// emit, and it would buy nothing: every `not_found` the server renders is
// already paired with a 404.
func IsNotFound(err error) bool {
	apiErr := AsAPIError(err)
	return apiErr != nil && apiErr.StatusCode == http.StatusNotFound
}

// IsForbidden reports whether err is a 403 — the plan gate on the security
// endpoints, which answers one rather than an empty list precisely so a caller
// can tell "you may not ask" from "nothing found".
//
// The STATUS decides, as it does for IsNotFound: the public error envelope
// discards the machine-readable code, so the message is all a client would have
// to match on and the status is the one signal the transport guarantees.
func IsForbidden(err error) bool {
	apiErr := AsAPIError(err)
	return apiErr != nil && apiErr.StatusCode == http.StatusForbidden
}

// StatusPageMaintenanceWindow represents a scheduled maintenance window on a status page.
type StatusPageMaintenanceWindow struct {
	ID            int64                           `json:"id"`
	StatusPageID  int64                           `json:"status_page_id"`
	Title         string                          `json:"title"`
	Body          *string                         `json:"body"`
	StartsAt      string                          `json:"starts_at"`
	EndsAt        string                          `json:"ends_at"`
	TimeZone      string                          `json:"time_zone"`
	Status        string                          `json:"status"`
	State         string                          `json:"state"`
	AffectedItems []MaintenanceWindowAffectedItem `json:"affected_items"`
	CreatedAt     string                          `json:"created_at"`
	UpdatedAt     string                          `json:"updated_at"`
}

// MaintenanceWindowAffectedItem references an item impacted by a maintenance
// window. ItemID is the durable id of the underlying resource (host, uptime
// monitor or task), not the status page item id.
type MaintenanceWindowAffectedItem struct {
	ItemType string `json:"item_type"`
	ItemID   string `json:"item_id"`
}

// CreateStatusPageMaintenanceWindowInput is the request body for creating a maintenance window.
type CreateStatusPageMaintenanceWindowInput struct {
	Title         string                           `json:"title"`
	Body          *string                          `json:"body,omitempty"`
	StartsAt      string                           `json:"starts_at"`
	EndsAt        string                           `json:"ends_at"`
	AffectedItems *[]MaintenanceWindowAffectedItem `json:"affected_items,omitempty"`
}

// UpdateStatusPageMaintenanceWindowInput is the request body for updating a
// maintenance window. PATCH is partial server-side: an omitted key is left
// untouched. Body therefore has no omitempty — a nil pointer marshals to JSON
// null, which clears the body. AffectedItems replaces the list wholesale when
// sent, and an empty (non-nil) slice clears it.
type UpdateStatusPageMaintenanceWindowInput struct {
	Title         *string                          `json:"title,omitempty"`
	Body          *string                          `json:"body"`
	StartsAt      *string                          `json:"starts_at,omitempty"`
	EndsAt        *string                          `json:"ends_at,omitempty"`
	AffectedItems *[]MaintenanceWindowAffectedItem `json:"affected_items,omitempty"`
}

// --- Organization ---

// Organization represents the organization the API key belongs to. There is no
// collection and no id in the path: a key resolves exactly one organization.
// `name` is the only writable field.
type Organization struct {
	ID                      int64   `json:"id"`
	Name                    *string `json:"name"`
	Slug                    string  `json:"slug"`
	DisplayName             string  `json:"display_name"`
	Plan                    string  `json:"plan"`
	Trialing                bool    `json:"trialing"`
	SeatsUsed               int64   `json:"seats_used"`
	SeatsTotal              *int64  `json:"seats_total"`
	SeatsRemaining          int64   `json:"seats_remaining"`
	MembersCount            int64   `json:"members_count"`
	PendingInvitationsCount int64   `json:"pending_invitations_count"`
	CreatedAt               string  `json:"created_at"`
	UpdatedAt               string  `json:"updated_at"`

	// RestrictionReason says why the organization is locked, null when it is
	// not: suspended, trial_expired, canceled or payment_uncollectible. One
	// reason even when several apply, most specific first.
	RestrictionReason *string `json:"restriction_reason"`

	// The monitor and status page accounting. A nil limit is "no limit
	// enforced" (the app fails open), never zero, and the matching remaining
	// count is nil with it. These move on their own as monitors come and go,
	// which is why only the data source exposes them.
	MonitorsUsed         int64                 `json:"monitors_used"`
	MonitorsLimit        *int64                `json:"monitors_limit"`
	MonitorsRemaining    *int64                `json:"monitors_remaining"`
	MonitorsByType       *OrganizationMonitors `json:"monitors_by_type"`
	StatusPagesUsed      int64                 `json:"status_pages_used"`
	StatusPagesLimit     *int64                `json:"status_pages_limit"`
	StatusPagesRemaining *int64                `json:"status_pages_remaining"`

	// UptimeMinIntervalSeconds is the floor on an uptime monitor's check
	// interval, not a quota. Null on legacy plans, which set none.
	UptimeMinIntervalSeconds *int64 `json:"uptime_min_interval_seconds"`
	DataRetentionMonths      int64  `json:"data_retention_months"`

	// Features is every plan-gated feature and whether the calling user's
	// organization has it, keyed by the flag the app gates on.
	Features map[string]bool `json:"features"`
}

// OrganizationMonitors is `monitors_used` broken out by what produced it; the
// six counts sum to it. A pointer per kind, so a kind a server does not report
// reads as null rather than as a zero that would understate the total.
type OrganizationMonitors struct {
	Servers           *int64 `json:"servers"`
	Tasks             *int64 `json:"tasks"`
	Uptime            *int64 `json:"uptime"`
	NetworkDevices    *int64 `json:"network_devices"`
	MQTTTopicMonitors *int64 `json:"mqtt_topic_monitors"`
	OdooDatabases     *int64 `json:"odoo_databases"`
}

// UpdateOrganizationInput renames the organization. Name is Required on the
// resource, so nil never reaches the tag; omitempty only documents that.
type UpdateOrganizationInput struct {
	Name *string `json:"name,omitempty"`
}

// OrganizationMember represents one membership. ID is the membership id — the
// id PATCH and DELETE address — while UserID is the durable identity: a
// membership row disappears and reappears when someone leaves and rejoins.
type OrganizationMember struct {
	ID               int64  `json:"id"`
	UserID           int64  `json:"user_id"`
	Email            string `json:"email"`
	Role             string `json:"role"`
	TwoFactorEnabled bool   `json:"two_factor_enabled"`
	JoinedAt         string `json:"joined_at"`
	UpdatedAt        string `json:"updated_at"`
}

// UpdateOrganizationMemberInput carries a role change. The API accepts admin
// and member only — owner is readable but never assignable, and assigning it is
// a 422 rather than an authorization failure.
type UpdateOrganizationMemberInput struct {
	Role string `json:"role"`
}

// OrganizationInvitation represents a seat offered but not yet taken. The
// acceptance token is never serialized by the API: holding it is enough to join
// the organization.
type OrganizationInvitation struct {
	ID        int64   `json:"id"`
	Email     string  `json:"email"`
	Role      string  `json:"role"`
	Status    string  `json:"status"`
	InvitedBy *string `json:"invited_by"`
	ExpiresAt string  `json:"expires_at"`
	// ExpiresInHours is how long the link lasts as it was sent, in whole
	// hours: what the invite asked for, 168 (7 days) by default. A resend gives
	// the new link the same lifetime.
	ExpiresInHours *int64  `json:"expires_in_hours"`
	AcceptedAt     *string `json:"accepted_at"`
	CreatedAt      string  `json:"created_at"`
	UpdatedAt      string  `json:"updated_at"`
}

// CreateOrganizationInvitationInput invites an address. The endpoint is an
// upsert: inviting an address that already has a pending invitation refreshes
// it rather than colliding, which is what makes it safe to retry.
type CreateOrganizationInvitationInput struct {
	Email string `json:"email"`
	// Role is Optional+Computed with a schema default, so the plan always holds
	// a value and the zero string never reaches the tag. There is nothing to
	// clear on an invitation that does not exist yet.
	Role string `json:"role,omitempty"`
	// ExpiresInHours is the link's lifetime, 1 to 336. Omitted, the server
	// uses 168. The endpoint is an upsert that re-sends the invitation, so a
	// re-send for a role change must carry the current value or the link's
	// lifetime silently falls back to the default.
	ExpiresInHours *int64 `json:"expires_in_hours,omitempty"`
}

// SecurityPolicy is the organization's sign-in policy. Read-only over the API:
// PATCH is always refused with 403, so a stolen token cannot disarm the control
// that makes a stolen password survivable.
type SecurityPolicy struct {
	RequireTwoFactor        bool    `json:"require_two_factor"`
	TwoFactorEnforcedAt     *string `json:"two_factor_enforced_at"`
	MembersCount            int64   `json:"members_count"`
	MembersWithTwoFactor    int64   `json:"members_with_two_factor"`
	MembersPendingTwoFactor int64   `json:"members_pending_two_factor"`
	SSOEnforced             bool    `json:"sso_enforced"`
}

// SAMLConfiguration is the organization's SAML SSO posture. Read-only over the
// API: PATCH and DELETE are always refused with 403, since rewriting the IdP
// URL and certificate repoints the organization's identity provider outright.
// Every key is present even when no configuration exists.
type SAMLConfiguration struct {
	Configured              bool     `json:"configured"`
	Enabled                 bool     `json:"enabled"`
	EnforceSSO              bool     `json:"enforce_sso"`
	AutoProvisionUsers      bool     `json:"auto_provision_users"`
	AllowIdpInitiated       bool     `json:"allow_idp_initiated"`
	IdpEntityID             *string  `json:"idp_entity_id"`
	IdpSSOURL               *string  `json:"idp_sso_url"`
	IdpSLOURL               *string  `json:"idp_slo_url"`
	IdpMetadataURL          *string  `json:"idp_metadata_url"`
	MetadataLastFetchedAt   *string  `json:"metadata_last_fetched_at"`
	IdpCertificatePresent   bool     `json:"idp_certificate_present"`
	IdpCertificateExpiresAt *string  `json:"idp_certificate_expires_at"`
	NameIDFormat            *string  `json:"name_id_format"`
	DefaultUserRole         *string  `json:"default_user_role"`
	SessionDurationHours    *int64   `json:"session_duration_hours"`
	Domains                 []string `json:"domains"`
	UpdatedAt               *string  `json:"updated_at"`
}

// --- Metrics ---

// MetricsTimeRange is the ISO 8601 window the /api/v1/metrics/* endpoints take.
// Both bounds are optional: each endpoint applies its own default, clamps "to"
// to the current time and caps the span.
type MetricsTimeRange struct {
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
}

// MetricsQuerySpec is the "query" object of a metrics query request.
type MetricsQuerySpec struct {
	Resource       string              `json:"resource"`
	Format         string              `json:"format"`
	Aggregation    string              `json:"aggregation"`
	GroupBy        string              `json:"group_by,omitempty"`
	Limit          *int64              `json:"limit,omitempty"`
	MergeLabels    *bool               `json:"merge_labels,omitempty"`
	MergeMetrics   *bool               `json:"merge_metrics,omitempty"`
	ScrapeInterval *int64              `json:"scrape_interval,omitempty"`
	Filters        map[string][]string `json:"filters,omitempty"`
	Exclude        map[string][]string `json:"exclude,omitempty"`
}

// MetricsQueryRequest is the body of POST /api/v1/metrics/query. The API
// requires the time_range key to be present, so it is not omitted when empty.
type MetricsQueryRequest struct {
	Hosts     []string         `json:"hosts,omitempty"`
	Monitors  []string         `json:"monitors,omitempty"`
	Devices   []string         `json:"devices,omitempty"`
	Query     MetricsQuerySpec `json:"query"`
	TimeRange MetricsTimeRange `json:"time_range"`
}

// MetricsUptimeRequest is the body of POST /api/v1/metrics/uptime. Monitors take
// precedence over tasks, which take precedence over hosts.
type MetricsUptimeRequest struct {
	Hosts         []string          `json:"hosts,omitempty"`
	Monitors      []string          `json:"monitors,omitempty"`
	Tasks         []string          `json:"tasks,omitempty"`
	CollapseScope *bool             `json:"collapse_scope,omitempty"`
	Aggregation   string            `json:"aggregation,omitempty"`
	TimeRange     *MetricsTimeRange `json:"time_range,omitempty"`
}

// MetricsMonitorSSLRequest is the body of POST /api/v1/metrics/monitor_ssl. It
// is a "now" snapshot, so no time range applies.
type MetricsMonitorSSLRequest struct {
	Monitors      []string `json:"monitors,omitempty"`
	CollapseScope *bool    `json:"collapse_scope,omitempty"`
	Aggregation   string   `json:"aggregation,omitempty"`
}

// MetricsIncidentStatsRequest is the body of POST /api/v1/metrics/incident_stats.
type MetricsIncidentStatsRequest struct {
	Metric    string            `json:"metric"`
	Format    string            `json:"format,omitempty"`
	GroupBy   string            `json:"group_by,omitempty"`
	Limit     *int64            `json:"limit,omitempty"`
	TimeRange *MetricsTimeRange `json:"time_range,omitempty"`
}

// MetricsCveStatsRequest is the body of POST /api/v1/metrics/cve_stats. Hosts is
// an optional instance filter; omit it for the whole organization.
type MetricsCveStatsRequest struct {
	Metric    string            `json:"metric"`
	Format    string            `json:"format,omitempty"`
	GroupBy   string            `json:"group_by,omitempty"`
	Limit     *int64            `json:"limit,omitempty"`
	Hosts     []string          `json:"hosts,omitempty"`
	TimeRange *MetricsTimeRange `json:"time_range,omitempty"`
}

// MetricsItem is one reduced value in an aggregated metrics response.
//
// Which id field is populated depends on the endpoint and the target kind:
// /metrics/query fills host_id or monitor_id, /metrics/uptime fills whichever of
// host_id / monitor_id / task_id matches the requested targets,
// /metrics/monitor_ssl fills monitor_id, and the organization-wide stats
// endpoints fill none. Collapsed results describe no single entity either.
type MetricsItem struct {
	Name        string   `json:"name"`
	HostID      *string  `json:"host_id"`
	MonitorID   *string  `json:"monitor_id"`
	TaskID      *string  `json:"task_id"`
	Value       *float64 `json:"value"`
	Formatted   string   `json:"formatted"`
	Aggregation string   `json:"aggregation"`
}

// EntityID returns the id of the entity an item describes, whichever per-kind id
// field the endpoint populated. Empty when the item covers no single entity.
func (i MetricsItem) EntityID() string {
	return firstNonEmptyID(i.HostID, i.MonitorID, i.TaskID)
}

// MetricsSeries is one time series in a time_series metrics response. Data holds
// [unix timestamp, value] pairs.
type MetricsSeries struct {
	Name      string      `json:"name"`
	HostID    *string     `json:"host_id"`
	MonitorID *string     `json:"monitor_id"`
	TaskID    *string     `json:"task_id"`
	Data      [][]float64 `json:"data"`
}

// EntityID returns the id of the entity a series describes, whichever per-kind
// id field the endpoint populated. Empty when the series covers no single entity.
func (s MetricsSeries) EntityID() string {
	return firstNonEmptyID(s.HostID, s.MonitorID, s.TaskID)
}

// MetricsResult is the response of every metrics endpoint except /metrics/uptime:
// items for the aggregated format, series for time_series.
type MetricsResult struct {
	Result struct {
		Type   string          `json:"type"`
		Unit   string          `json:"unit"`
		Items  []MetricsItem   `json:"items"`
		Series []MetricsSeries `json:"series"`
	} `json:"result"`
}

// MetricsUptimeBlock is one bucket of an availability timeline.
type MetricsUptimeBlock struct {
	From   int64   `json:"from"`
	To     int64   `json:"to"`
	Status string  `json:"status"`
	Uptime float64 `json:"uptime"`
}

// MetricsUptimeSeries is one entity's bucketed up/partial/down timeline.
type MetricsUptimeSeries struct {
	Name      string               `json:"name"`
	HostID    *string              `json:"host_id"`
	MonitorID *string              `json:"monitor_id"`
	TaskID    *string              `json:"task_id"`
	Blocks    []MetricsUptimeBlock `json:"blocks"`
}

// EntityID returns the id of the entity a timeline describes, whichever per-kind
// id field the endpoint populated.
func (s MetricsUptimeSeries) EntityID() string {
	return firstNonEmptyID(s.HostID, s.MonitorID, s.TaskID)
}

// MetricsUptimeResult is the response of POST /api/v1/metrics/uptime: the
// availability percentage per entity in items, the timeline behind it in series.
type MetricsUptimeResult struct {
	Result struct {
		Type   string                `json:"type"`
		Items  []MetricsItem         `json:"items"`
		Series []MetricsUptimeSeries `json:"series"`
	} `json:"result"`
}

func firstNonEmptyID(ids ...*string) string {
	for _, id := range ids {
		if id != nil && *id != "" {
			return *id
		}
	}
	return ""
}
