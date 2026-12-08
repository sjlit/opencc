# Flow Engine

## 存储

流程定义存放在 MySQL `flows` 表：

```sql
flows (
  id, domain, flow_id, name, version, definition LONGTEXT,
  enabled, created_at, updated_at
)
```

唯一键：`(domain, flow_id, version)`。migration `00003_flows.sql` 会插入
`default` v1 流程。

`/fs/xml` entry dialplan 设置：

```text
cc_flow_id=default
cc_flow_version=1
```

`ivr.Manager` 按 `domain + flow_id + version` 从 MySQL 加载并缓存；运行中的
通话固定使用启动时的版本。`/fs/xml` 目前统一设置 `cc_flow_id=default`，后续
再按 domain 配置默认流程。

`default` flow 允许跨 domain 回退：某个 domain 没有自己的 `default` flow 时，
先使用 `domain='default'` 的行，再回退到代码内置 flow。非 `default` 的 flow
不会跨 domain 回退。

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
| `transfer` | `uuid_transfer` 到目标后结束 Flow，通话继续 |
| `hangup` | 挂断当前 leg 并结束 Flow |

`transfer` 示例节点：

```json
{
  "id": "transfer_agent",
  "runable": "transfer",
  "args": {"target": "1002", "context": "default"}
}
```

`transfer` 不会在 Flow 结束时挂断通话，控制权交回 FreeSWITCH dialplan。

## cdr_flows

每个节点执行写一行：

```text
domain, fs_node, call_uuid, node_id, name, type, arguments, result, error,
start_epoch, end_epoch
```

由 `cdr.FlowWriter` 异步批量写入，不阻塞 FlowActor；队列满时记录告警并丢弃。

## 当前限制

- queue / ACD 节点尚未实现；
- 流程定义没有 CRUD/reload API，运行中修改需重启缓存；
- 真实 SIP 分机上的 bridge/DTMF 还需要验证；
- FlowActor 目前同步发送 ESL 命令（等待命令回复，不等待媒体），后续可拆
  command executor。
