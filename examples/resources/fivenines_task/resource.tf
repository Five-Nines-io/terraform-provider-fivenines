resource "fivenines_task" "backup_check" {
  name                 = "Nightly Backup"
  schedule_type        = "cron"
  schedule             = "0 2 * * *"
  time_zone            = "America/New_York"
  grace_period_minutes = 30
}

resource "fivenines_task" "heartbeat" {
  name                 = "App Heartbeat"
  schedule_type        = "interval"
  interval_seconds     = 300
  grace_period_minutes = 10
}

# Pausing suspends alerting without destroying the task or rotating its ping key.
resource "fivenines_task" "seasonal_import" {
  name             = "Seasonal Import"
  schedule_type    = "interval"
  interval_seconds = 3600
  paused           = true
}

# Report both outcomes from a cron wrapper. A POST to ping_url says the run
# succeeded; a POST to fail_url says it ran and FAILED: the schedule still
# advances, monitoring_status reads "failed" until the next success, and the
# request body becomes last_failure_reason (the API keeps 4000 characters and
# ignores a body over 64 KB, hence the tail). The wrapper keeps the job's own
# exit status, so cron and systemd still see the failure, and logs to a private
# temporary file. Filter the log before sending it if the job can print
# credentials. Both URLs embed the ping key, so the output that carries them is
# sensitive.
output "backup_wrapper" {
  sensitive = true
  value     = <<-EOT
    #!/bin/sh
    log=$(mktemp) || exit 1
    trap 'rm -f "$log"' EXIT
    /usr/local/bin/backup.sh > "$log" 2>&1
    rc=$?
    if [ "$rc" -eq 0 ]; then
      curl -fsS -m 10 --retry 3 -X POST '${fivenines_task.backup_check.ping_url}'
    else
      tail -c 4000 "$log" | curl -fsS -m 10 --retry 3 -H 'Content-Type: text/plain' --data-binary @- '${fivenines_task.backup_check.fail_url}'
    fi
    exit "$rc"
  EOT
}
