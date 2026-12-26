#!/usr/bin/env bash
# Destructive: drop all opencc tables so AutoMigrate can create the v2 schema.
# Development only. Requires an explicit --yes.
set -euo pipefail

if [[ "${1:-}" != "--yes" ]]; then
  echo "Refusing to drop tables without --yes" >&2
  echo "Usage: OPENCC_DB_HOST=... OPENCC_DB_USER=... OPENCC_DB_PASSWORD=... OPENCC_DB_NAME=opencc $0 --yes" >&2
  exit 1
fi

: "${OPENCC_DB_HOST:?set OPENCC_DB_HOST}"
: "${OPENCC_DB_USER:?set OPENCC_DB_USER}"
: "${OPENCC_DB_PASSWORD:?set OPENCC_DB_PASSWORD}"
OPENCC_DB_NAME="${OPENCC_DB_NAME:-opencc}"
OPENCC_DB_PORT="${OPENCC_DB_PORT:-3306}"

mysql --host="$OPENCC_DB_HOST" --port="$OPENCC_DB_PORT" \
  --user="$OPENCC_DB_USER" --password="$OPENCC_DB_PASSWORD" \
  "$OPENCC_DB_NAME" <<'SQL'
SET FOREIGN_KEY_CHECKS=0;
DROP TABLE IF EXISTS flow_run_steps, flow_runs, flow_releases, flows,
  queue_members, queues, disposition_codes, call_dispositions,
  calendars, caller_entries, caller_lists,
  outbound_routes, inbound_routes,
  trunks, recordings, agent_state_intervals, audit_logs, auth_sessions,
  report_call_rollups, report_queue_rollups, report_agent_state_rollups, report_agent_activity_rollups,
  report_buckets, report_watermarks, report_answered_calls,
  cdr_queue_attempts, cdr_legs, cdr_calls, users, devices,
  departments, role_permissions, roles, domains;
SET FOREIGN_KEY_CHECKS=1;
SQL

echo "Dropped opencc tables in $OPENCC_DB_NAME. Start opencc with auto_migrate=true to recreate them."
