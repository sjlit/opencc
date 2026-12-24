# Glossary

This project uses three core entities (Domain, User, Device) and one ACD projection. The words below are
the only names used in the public API and database.

| Term | Meaning | Key fields |
|---|---|---|
| **Domain** | Tenant and configuration boundary; canonical lower-case name, primary key of `domains`. | `name` |
| **User** | A person and API login account. Username is globally unique across all domains. | `id`, `domain`, `username`, `role_id`, `department_id`, `primary_device_number`, `acd_enabled` |
| **Device** | A SIP endpoint identified by its number. | `domain`, `number`, `enabled`, `revision` |
| **Device number** | The SIP number of a device. This replaces the old `extension` field. | `device_number` in references, `number` on the Device resource |
| **ACD state** | Runtime availability of a user for queue work. | `logged_out`, `available`, `paused`, `wrap_up` |
| **Agent view** | Read-only projection of a user's ACD state and current device. | `GET /api/v1/agents`; `user_id`, `acd_state`, `current_device_number` |
| **Call** | One call, identified by `call_id` within one FreeSWITCH node. | `call_id`, `node`, `state` |
| **Leg** | One FreeSWITCH channel, identified by `leg_id`. | `leg_id`, `device_number`, `user_id`, `leg_role` |
| **Queue** | ACD queue. | `name`, `strategy` |
| **Queue member** | A user assigned to a queue in the same domain. | `domain`, `queue_id`, `user_id`, `penalty` |
| **Queue attempt** | One wait in a queue. | `queue_name`, `result`, `answered_leg_id` |
| **Supervisor** | 拥有监控/呼叫操作权限的普通角色配置。 | 由角色权限决定，不按角色名判断 |
| **Registrar** | SIP registration node or edge. | `registrar` |
| **Disposition** | Terminal outcome of a call: use `state=ended` plus `end_reason`. | `end_reason` |

## Rules

- `domain` is a first-class row in `domains`; users/devices/queues/trunks/routes/flows
  reference it with foreign keys. History tables keep the domain name as an immutable
  audit snapshot.
- `username` is the global login identity and is globally unique; login does not take
  a domain. Domain and username are immutable after account creation.
- `extension` is no longer an API or database entity. Use `device.number` or
  `device_number`.
- `agent` is no longer a persisted entity or API resource. Use
  `user.acd_enabled` (ACD eligibility), optional default device
  `primary_device_number`, and the read-only `/agents` view.
- A queue member is a user. ACD selects a user, then resolves that user's
  current device.
- A call's `leg_role` is `caller`, `callee`, `agent`, or `supervisor`.
- `call_id` and `leg_id` replace `call_uuid` and `leg_uuid`.
- `revision` is the optimistic-lock field for users, devices, queues, trunks and
  routes. Flow definitions keep `version`.
- API/database event timestamps use `*_at` in the operating system time zone; durations
  use `*_seconds`; counts use `*_count` or a documented statistic name.
