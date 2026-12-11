# Flow Engine

## 存储

流程定义存放在数据库 `flows` 表：

```sql
flows (
  id, domain, flow_id, name, version, definition LONGTEXT,
  enabled, created_at, updated_at
)
```

唯一键：`(domain, flow_id, version)`。migration `00003_flows.sql` 会插入
`default` v1 流程。

`/fs/xml` entry dialplan 根据 inbound route 设置：

```text
cc_flow_id=<route flow_id，fallback default>
cc_flow_version=<route flow_version，fallback 0>
```

`InboundRouteProvider` 按 `domain + destination_number` 查
`inbound_routes`；没有命中或路由禁用时回退到 `default` flow。route 的
`flow_version=0` 表示最新 enabled 版本。

`ivr.Manager` 按 `domain + flow_id + version` 从数据库加载并缓存；运行中的
通话固定使用启动时的版本。修改 flow 或 inbound route 后，新通话立即生效。

`default` flow 允许跨 domain 回退：某个 domain 没有自己的 `default` flow 时，
先使用 `domain='default'` 的行，再回退到代码内置 flow。非 `default` 的 flow
不会跨 domain 回退。

## CRUD / reload

流程通过 API 管理，版本不可变：

```http
GET    /api/v1/flows
POST   /api/v1/flows
GET    /api/v1/flows/{flow_id}
POST   /api/v1/flows/{flow_id}/versions
PUT    /api/v1/flows/{flow_id}/versions/{version}/enabled
DELETE /api/v1/flows/{flow_id}/versions/{version}
POST   /api/v1/flows/{flow_id}/reload
```

- 新版本默认 `enabled=1`；
- 最新 enabled 版本是当前版本，`cc_flow_version=0` 会加载它；
- `DELETE` 是软禁用版本，不物理删除历史；
- 写操作成功后由 API 调用 `ivr.Manager.InvalidateFlow`；
- 运行中的 FlowActor 继续使用已加载的 `*Flow`，只有新通话重新加载；
- `POST .../reload` 用于手工改库后强制清缓存。

共享的 `default` flow 存放在 `default` domain；修改它会影响所有回退到默认
flow 的 domain。

## FlowActor

- 每个 Call 一个 FlowActor；
- 从 telephony.Manager 的 `CallEventSink` 接收事件；
- `CHANNEL_PARK` + `cc_flow_id` 启动；
- 节点执行前 `uuid_setvar <leg> cc_flow_exec <token>`；
- 只接受带当前 token 的事件；
- 节点超时、挂断、FlowManager 关闭会取消当前节点；
- 节点结果写入 `cdr_flows`。

## 已支持节点

| 节点 | 说明 |
|---|---|
| `start` | 立即成功 |
| `playback` | `playback`，按 Playback-Status 判断 |
| `menu` | `play_and_get_digits`，按键结果作为下一条边 |
| `getdigit` | 同 menu，收号 |
| `condition` | `variable` + `equals` / `value` 判断 |
| `assignment` | 设置流程变量 |
| `sleep` | 暂停 |
| `queue` | 将当前 leg 放入 ACD 队列，分配坐席后 ConnectManager 桥接 |
| `transfer` | 分机目标走 ConnectManager originate+bridge；`transfer_mode=dialplan` 走 `uuid_transfer` |
| `hangup` | 挂断当前 leg 并结束 Flow |

`queue` 示例节点：

```json
{
  "id": "queue_support",
  "runnable": "queue",
  "arguments": {"queue_name": "support"},
  "transitions": [
    {"result": "@success", "next": "hangup"},
    {"result": "@timeout", "next": "busy"},
    {"result": "@overflow", "next": "busy"},
    {"result": "@error", "next": "hangup"}
  ]
}
```

- 队列成员、strategy、max_wait_seconds、ring_timeout_seconds、retry_delay_seconds、wrap_up_seconds 全部来自
  数据库 `queues`/`queue_members`，按 `domain + name` 严格隔离；
- 当前按单 FS/数据库 directory 设计，坐席用 `user/<ext>@<domain>` originate；
  设备注册在 Kamailio 时，endpoint 路由需要后续单独扩展；多节点不是当前生产
  边界，后续由 Kamailio 前置方案处理（见 `docs/deployment-boundaries.md`）；
- flow 节点只用队列名；`max_wait_seconds` 可以作为可选覆盖参数；
- `queue` 成功桥接后结束 Flow，但不挂断通话；
- 超时返回 `@timeout`；队列不存在/禁用/满返回 `@overflow`；
- 坐席必须先通过 `/extensions/{ext}/agent/login` 登录，`paused/logged_out`
  的坐席不会被分配；
- caller 等待期间默认播放 `local_stream://default`，队列可用 `moh` 覆盖，
  设为 `none` 关闭；
- 队列可配置 `announce_interval`、`tts_engine`、`tts_voice` 和
  `announce_template`，通过 FreeSWITCH TTS 播报排位；播报结束后恢复 MOH。

`transfer` 示例节点：

```json
{
  "id": "transfer_agent",
  "runnable": "transfer",
  "arguments": {"target": "1002", "target_domain": "ssa.dialme.cn"}
}
```

目标看起来是分机号时默认走 `ConnectManager`：opencc originate 目标分机，
应答后 `uuid_bridge` 到当前 Flow leg；Flow 立即结束，桥接在后台完成。

需要转给外部 dialplan 时显式指定：

```json
{
  "id": "transfer_external",
  "runnable": "transfer",
  "arguments": {"target": "some-destination", "context": "default", "transfer_mode": "dialplan"}
}
```

`transfer_mode=dialplan` 时使用 `uuid_transfer`，控制权交回 FreeSWITCH dialplan；Flow
不会在结束时挂断通话。

## cdr_flows

每个节点执行写一行：

```text
domain, node, call_id, flow_node_id, title, runnable, arguments, result, error,
started_epoch, ended_epoch
```

由 `cdr.FlowWriter` 异步批量写入，不阻塞 FlowActor；队列满时记录告警并丢弃。

## 当前限制

- queue/ACD 已实现 MVP，坐席登录/暂停接口已提供，坐席状态由
  `DeviceRegistry` 统一持有；队列配置已落数据库，等待音乐已接入，队列实时
  状态 API（waiting/assigned/坐席计数/统计）已接入；
- 流程 CRUD/reload 已接入；共享 `default` flow 存放在 `default` domain；
- pjsua 已验证真实 SIP 的 playback/DTMF/bridge/queue；
- FlowActor 目前同步发送 ESL 命令（等待命令回复，不等待媒体），后续可拆
  command executor。
