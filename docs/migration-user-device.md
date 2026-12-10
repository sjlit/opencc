# User / Device Migration

This release replaces the old `extension`-centric model with `user` + `device`.
The schema change is intentionally breaking; there is no compatibility layer.

## Tables

| Old | New |
|---|---|
| `devices.extension` | `devices.number` |
| `devices.contact` | removed (use runtime `registration.contact`) |
| `users.extension` | `users.primary_device_number` |
| `users.version` | `users.revision` |
| `users` | add `acd_enabled` |
| `queue_members.extension` | `queue_members.user_id` |
| `queues.max_wait` | `queues.max_wait_seconds` |
| `queues.ring_timeout` | `queues.ring_timeout_seconds` |
| `queues.retry_delay` | `queues.retry_delay_seconds` |
| `queues.wrap_up` | `queues.wrap_up_seconds` |
| `queues.max_waiting` | `queues.max_waiting_calls` |
| `queues.service_level` | `queues.service_level_target_seconds` |
| `queues.announce_interval` | `queues.announce_interval_seconds` |
| config-table `version` | `revision` |
| `cdr_calls.call_uuid` | `cdr_calls.call_id` |
| `cdr_calls.device` | `cdr_calls.caller_device_number` |
| `cdr_calls.last_agent` | `cdr_calls.last_agent_user_id` + `last_agent_username` |
| `cdr_calls.last_queue` | `cdr_calls.last_queue_name` |
| `cdr_calls.status` | `cdr_calls.state` + `end_reason` |
| `cdr_legs.leg_uuid` | `cdr_legs.leg_id` |
| `cdr_legs.device` | `cdr_legs.device_number` |
| `cdr_legs.role` | `cdr_legs.leg_role` |
| `cdr_legs.queue` | `cdr_legs.queue_name` |
| `cdr_flows.fs_node` | `cdr_flows.node` |
| `cdr_flows.node_id` | `cdr_flows.flow_node_id` |
| `cdr_flows.name` | `cdr_flows.title` |
| `cdr_flows.type` | `cdr_flows.runnable` |
| `cdr_queue_attempts.call_uuid` | `cdr_queue_attempts.call_id` |
| `cdr_queue_attempts.queue` | `cdr_queue_attempts.queue_name` |
| `cdr_queue_attempts.final` | `cdr_queue_attempts.finished` |

## Order

1. Stop opencc.
2. Back up `users`, `devices`, `queue_members` and CDR tables.
3. For a development database, drop the affected tables and let
   `auto_migrate` recreate them. **GORM AutoMigrate does not rename or drop old
   columns.**
4. For data that must be kept:
   - rename device/queue columns;
   - map `queue_members.extension` to `users.primary_device_number`; abort if a
     member has no matching user;
   - map `cdr_calls.status=completed` to `state=ended,end_reason=normal`;
   - map `status=interrupted` to `state=ended,end_reason=interrupted`;
   - leave historical `last_agent_user_id` empty if no reliable mapping exists.
5. Rewrite `flows.definition` JSON:
   - `runable` -> `runnable`;
   - `nexts` -> `transitions`, `target` -> `next`;
   - `args` -> `arguments`;
   - `condition.value` -> `equals`;
   - `queue` arg -> `queue_name`;
   - `max_wait` -> `max_wait_seconds`;
   - `menu.timeout` -> `timeout_ms`, `digit_timeout` -> `digit_timeout_ms`,
     `node_timeout` -> `node_timeout_seconds`.
6. Update Kamailio/edge headers to `X-CC-Call-ID` and
   `X-CC-Device-Number`, and registration push fields to `device_number`,
   `sip_call_id`, `expires_in_seconds`.
7. Update pjsua test users: every ACD agent needs a `users` row with
   `role=agent`, `acd_enabled=true`, and `primary_device_number`.

## ACD state

Agent state (`logged_out/available/paused/wrap_up`), current device, SIP
registration, current call and assignments are runtime state. Restarting opencc
logs everyone out; users must log in again.

## Development reset

If the data is disposable, stop opencc and reset the schema with
`scripts/reset-dev-db.sh` (requires `--yes` and DB env variables). This leaves
the database empty; the next start recreates tables and seeds the default flow.

```sql
SET FOREIGN_KEY_CHECKS=0;
DROP TABLE IF EXISTS audit_logs, auth_sessions, cdr_calls, cdr_flows,
  cdr_legs, cdr_queue_attempts, devices, flows, inbound_routes,
  outbound_routes, queue_members, queues, trunks, users;
SET FOREIGN_KEY_CHECKS=1;
```

For PostgreSQL, drop the same tables with `DROP TABLE IF EXISTS ... CASCADE;`.
After reset, recreate the administrator via `auth.bootstrap`, create devices,
then create agent users with `acd_enabled=true` and
`primary_device_number`.
