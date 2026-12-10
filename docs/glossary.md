# Glossary

This project uses two core entities and one ACD projection. The words below are
the only names used in the public API and database.

| Term | Meaning | Key fields |
|---|---|---|
| **User** | A person and API login account. A user may be enabled for ACD. | `id`, `username`, `role`, `primary_device_number`, `acd_enabled` |
| **Device** | A SIP endpoint identified by its number. | `domain`, `number`, `enabled`, `revision` |
| **Device number** | The SIP number of a device. This replaces the old `extension` field. | `device_number` in references, `number` on the Device resource |
| **ACD state** | Runtime availability of a user for queue work. | `logged_out`, `available`, `paused`, `wrap_up` |
| **Agent view** | Read-only projection of a user's ACD state and current device. | `GET /api/v1/agents`; `user_id`, `acd_state`, `current_device_number` |
| **Call** | One call, identified by `call_id` within one FreeSWITCH node. | `call_id`, `node`, `state` |
| **Leg** | One FreeSWITCH channel, identified by `leg_id`. | `leg_id`, `device_number`, `user_id`, `leg_role` |
| **Queue** | ACD queue. | `name`, `strategy` |
| **Queue member** | A user assigned to a queue. | `queue_id`, `user_id`, `penalty` |
| **Queue attempt** | One wait in a queue. | `queue_name`, `result`, `answered_leg_id` |
| **Supervisor** | A user role that can monitor devices. | `role: supervisor` |
| **Registrar** | SIP registration node or edge. | `registrar` |
| **Disposition** | Terminal outcome of a call: use `state=ended` plus `end_reason`. | `end_reason` |

## Rules

- `extension` is no longer an API or database entity. Use `device.number` or
  `device_number`.
- `agent` is no longer a persisted entity or API resource. Use
  `user.role=agent`, `user.acd_enabled`, and the read-only `/agents` view.
- A queue member is a user. ACD selects a user, then resolves that user's
  current device.
- A call's `leg_role` is `caller`, `callee`, `agent`, or `supervisor`.
- `call_id` and `leg_id` replace `call_uuid` and `leg_uuid`.
- `revision` is the optimistic-lock field for users, devices, queues, trunks and
  routes. Flow definitions keep `version`.
- API timestamps use `*_at`; database event timestamps use `*_epoch`; durations
  use `*_seconds`; counts use `*_count` or a documented statistic name.
