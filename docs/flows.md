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

## 定义格式

```json
{
  "id": "support",
  "name": "support ivr",
  "version": 1,
  "start": "start",
  "fallback": "apology",
  "nodes": [
    {"id": "start", "runnable": "start", "transitions": [{"result": "@success", "next": "menu"}]},
    {"id": "menu", "runnable": "menu", "arguments": {"sound": "spec/welcome.wav", "regexp": "[12]"},
     "transitions": [{"result": "1", "next": "queue"}, {"result": "@error", "next": "apology"}]},
    {"id": "queue", "runnable": "queue", "arguments": {"queue_name": "support"},
     "transitions": [{"result": "@timeout", "next": "apology"}]},
    {"id": "apology", "runnable": "playback", "arguments": {"sound": "spec/busy.wav"},
     "transitions": [{"result": "@success", "next": "hangup"}]},
    {"id": "hangup", "runnable": "hangup", "arguments": {"cause": "NORMAL_CLEARING"}}
  ]
}
```

- `start`：起始节点；为空时运行时会找 `start` 节点，再退回第一个节点；
- `fallback`：可选，流程级兜底节点；
- `nodes`：最多 500 个节点；节点 ID 必须匹配
  `[A-Za-z0-9][A-Za-z0-9_.-]{0,63}`，`title` 最长 128 字符；
- 每个节点的 `transitions` 用 `result` 匹配节点执行结果；
- `@timeout` / `@overflow` 没有专用边时自动走 `@error`；
- 结果按字符串精确匹配，按键结果（`1`、`2`、`*`、`#`）也是普通 result；
- transition result 不允许前后空白，避免“校验通过但运行时永远不命中”。

> 上面的 JSON 是数据库 `definition` 的格式（包含 `id`/`version`）。创建流程或
> 新增版本的请求体使用 `flow_id`，`version` 由服务端分配，不要把 `id`/`version`
> 直接提交到创建接口。

## CRUD / reload

流程通过 API 管理，版本不可变：

```http
GET    /api/v1/flows
POST   /api/v1/flows
GET    /api/v1/flows/{flow_id}
GET    /api/v1/flows/{flow_id}/versions
GET    /api/v1/flows/{flow_id}/versions/{version}
POST   /api/v1/flows/{flow_id}/versions
PUT    /api/v1/flows/{flow_id}/versions/{version}/enabled
DELETE /api/v1/flows/{flow_id}/versions/{version}
POST   /api/v1/flows/{flow_id}/reload
POST   /api/v1/flows/{flow_id}/validate
```

- 新版本默认 `enabled=1`；
- 最新 enabled 版本是当前版本，`cc_flow_version=0` 会加载它；
- `DELETE` 是软禁用版本，不物理删除历史；
- 写操作成功后由 API 调用 `ivr.Manager.InvalidateFlow`；
- 运行中的 FlowActor 继续使用已加载的 `*Flow`，只有新通话重新加载；
- `POST .../reload` 用于手工改库后强制清缓存；
- `POST .../validate` 是发布前 dry-run，不落库、不清缓存。

共享的 `default` flow 存放在 `default` domain；修改它会影响所有回退到默认
flow 的 domain。

## 校验与发布

校验分两层：

1. `Flow.Validate()`：运行时结构校验，加载流程时执行；
2. `Flow.Lint()`：发布策略校验，创建/新增版本时执行。

`Validate` 检查：

- 节点 ID 非空、格式合法且不重复；
- 节点 title 不超过 128 字符；
- runnable 已知；
- 参数类型、必填、范围、枚举、正则；`menu`/`getdigit` 的 `min <= max`；
- transition result 非空、无前后空白且不重复；
- transition target 和 fallback target 存在。

`Lint` 在 `Validate` 之上增加：

| 级别 | 规则 |
|---|---|
| error | `playback` / `menu` / `getdigit` / `condition` / `queue` / `transfer` 没有 `@error` 边且没有 fallback |
| error | 节点从 start/fallback 不可达 |
| error | 非终止节点没有出边且没有 fallback |
| error | `condition` 没有 `equals` |
| error | `menu` / `getdigit` 没有合法按键边且没有 fallback |
| warning | `start` / `playback` / `condition` / `assignment` / `sleep` 没有 `@success` 边且没有 fallback |
| warning | `start` 未显式设置 |
| warning | 没有 fallback |
| warning | `sleep` 超过 300 秒 |
| warning | 节点参数不在 typed schema 中（通常是拼写错误） |

发布行为：

- 创建流程或新增版本时，`Lint` error 返回 `400 FLOW_INVALID`，错误信息包含
  issue code，例如 `play: NO_ERROR_EDGE: ...`；
- `Lint` warning 允许发布，创建响应带 `warnings` 数组；
- 运行时加载只做 `Validate`，不会因为新的 lint 规则拒绝已有流程。

校验接口：

```http
POST /api/v1/flows/{flow_id}/validate
```

- 带 JSON body：校验提交的定义，格式与创建版本一致；
- 不带 body：校验已存储版本，`?version=N` 指定版本，默认最新 enabled 版本。

响应：

```json
{
  "flow_id": "support",
  "valid": false,
  "errors": [
    {"node_id": "play", "code": "NO_ERROR_EDGE", "message": "..."}
  ],
  "warnings": [
    {"node_id": "", "code": "NO_FALLBACK", "message": "..."}
  ]
}
```

`valid` 只表示没有 error；warning 不影响发布。queue 节点引用的队列不存在时，
validate 接口额外返回 `QUEUE_NOT_FOUND`。

存量审计示例：

```bash
TOKEN=$(curl -s -X POST http://127.0.0.1:32180/api/v1/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"admin12345"}' | jq -r .access_token)

curl -s -H "Authorization: Bearer $TOKEN" http://127.0.0.1:32180/api/v1/flows |
  jq -r '.flows[].flow_id' |
  while read -r id; do
    curl -s -X POST -H "Authorization: Bearer $TOKEN" \
      "http://127.0.0.1:32180/api/v1/flows/$id/validate" |
      jq -c '{flow_id, valid, errors: [.errors[].code], warnings: [.warnings[].code]}'
  done
```

## FlowActor

- 每个 Call 一个 FlowActor；
- 从 telephony.Manager 的 `CallEventSink` 接收事件；
- `CHANNEL_PARK` + `cc_flow_id` 启动；
- 节点执行前 `uuid_setvar <leg> cc_flow_exec <token>`；
- 只接受带当前 token 的事件；
- 节点超时、挂断、FlowManager 关闭会取消当前节点；
- 节点结果写入 `cdr_flows`。

### Fallback 与最大步数

- 任意非 `@hangup` 结果没有匹配 transition 时，进入 flow 级 `fallback`；
- 执行超过 100 步时，进入 fallback（reason=`max_steps`）；
- fallback 最多进入一次，避免 fallback 自身形成死循环；
- fallback 执行后仍无路可走，挂断并记录 cause `FLOW_FALLBACK_FAILED`；
- 没有配置 fallback 时保持旧行为：记录 `flow has no route` 并挂断；
- `@hangup`、`queue` 成功桥接、`transfer` 成功仍直接结束 Flow，不进入 fallback。

## 已支持节点

| 节点 | 说明 |
|---|---|
| `start` | 立即成功 |
| `playback` | `playback`，按 Playback-Status 判断 |
| `menu` | `play_and_get_digits`，按键结果作为下一条边 |
| `getdigit` | 同 menu，收号 |
| `condition` | `variable` + `equals` 判断，不匹配返回 `@error` |
| `assignment` | 设置流程变量 |
| `sleep` | 暂停，期间持续排空 Call 事件 |
| `queue` | 将当前 leg 放入 ACD 队列，分配坐席后 ConnectManager 桥接 |
| `transfer` | 分机目标走 ConnectManager originate+bridge；`transfer_mode=dialplan` 走 `uuid_transfer` |
| `hangup` | 挂断当前 leg 并结束 Flow |

### 节点参数

| 节点 | 参数 | 必填 | 校验 |
|---|---|---|---|
| `start` | 无 | - | - |
| `playback` | `sound` | 是 | 不能含空白、引号、反斜杠或控制字符，最长 512 |
| | `timeout_seconds` | 否 | 1–300 秒 |
| `menu` / `getdigit` | `sound` | 是 | 同上 |
| | `invalid_sound` | 否 | 默认 `silence_stream://250` |
| | `store_variable` | 否 | `[A-Za-z0-9_]{1,64}`，默认 `result` |
| | `min` / `max` | 否 | 1–32，且 `min <= max`（Validate 强制），默认 1 |
| | `tries` | 否 | 1–10，默认 1 |
| | `timeout_ms` / `digit_timeout_ms` | 否 | 1000–60000，默认 5000 |
| | `terminator` | 否 | 数字、`*`、`#`，1–8 位，默认 `#` |
| | `regexp` | 否 | 可编译、无空白/引号/控制字符、最长 128，默认 `\d+` |
| | `transfer_on_failure` | 否 | 合法设备号或空 |
| | `node_timeout_seconds` | 否 | 1–600 秒，默认 30 |
| `condition` | `variable` | 是 | 变量名格式 |
| | `equals` | 否 | 字符串/数字/布尔；Lint 要求必须提供 |
| `assignment` | `variable` | 是 | 变量名格式 |
| | `value` | 否 | 字符串/数字/布尔，支持 `${var}` 展开 |
| `sleep` | `seconds` | 否 | 1–86400 秒；Lint 超过 300 秒告警 |
| `queue` | `queue_name` | 是 | `[A-Za-z0-9_.-]{1,64}` |
| | `max_wait_seconds` | 否 | 0–86400 秒，0 表示使用队列配置 |
| `transfer` | `target` | 是 | 无空白，最长 128；device 模式要求合法设备号 |
| | `transfer_mode` | 否 | `device` / `dialplan` |
| | `target_domain` | 否 | 默认当前 domain |
| | `context` | 否 | dialplan 模式使用，默认 `default` |
| `hangup` | `cause` | 否 | `[A-Za-z0-9_]{0,64}`，默认 `NORMAL_CLEARING` |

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
  "arguments": {"target": "1002", "target_domain": "ssa.dialme.cn"},
  "transitions": [
    {"result": "@error", "next": "apology"}
  ]
}
```

目标看起来是分机号时默认走 `ConnectManager`：opencc originate 目标分机，
应答后 `uuid_bridge` 到当前 Flow leg；Flow 立即结束，桥接在后台完成。

> 注意：device 模式目前不等待目标应答。目标不接/忙/失败时 caller 可能停留在
> park；`@error` 只覆盖 originate 提交失败。目标无应答回退属于阶段 B，不在当前
> 版本承诺内。

需要转给外部 dialplan 时显式指定：

```json
{
  "id": "transfer_external",
  "runnable": "transfer",
  "arguments": {"target": "some-destination", "context": "default", "transfer_mode": "dialplan"},
  "transitions": [
    {"result": "@error", "next": "apology"}
  ]
}
```

`transfer_mode=dialplan` 时使用 `uuid_transfer`，控制权交回 FreeSWITCH dialplan；Flow
不会在结束时挂断通话。

## 指标

Flow 相关指标：

```text
ivr_flow_node_total{domain,flow_id,flow_version,node_id,runnable,result}
ivr_flow_node_duration_ms_total{domain,flow_id,flow_version,node_id,runnable,result}
ivr_flow_completed_total{domain,flow_id,flow_version,result}
ivr_flow_fallback_total{domain,flow_id,flow_version,reason}
```

- `ivr_flow_completed_total.result`：`finished`、`no_route`、`fallback_failed`、
  `max_steps`、`no_start`、`completed`；
- `ivr_flow_fallback_total.reason`：`no_route`、`max_steps`；
- `ivr_flow_node_total.result`：固定结果保留 `@success` / `@error` / `@timeout` /
  `@overflow` / `@hangup`；DTMF 等动态结果归一为 `input`，避免主叫按键放大
  Prometheus 基数；原始值仍写 `cdr_flows.result`；
- 耗时是累计毫秒 counter，平均耗时用 `rate(sum)/rate(count)` 计算；
- 归一化后标签基数由 flow 定义和固定结果集决定，节点数上限 500。

## cdr_flows

每个节点执行写一行：

```text
domain, node, call_id, exec_id, flow_id, flow_version, flow_node_id, title,
runnable, arguments, result, error, started_epoch, ended_epoch
```

- `arguments` 是节点配置快照，不是运行时变量；
- `flow_id` / `flow_version` 用于按流程聚合；
- 由 `cdr.FlowWriter` 异步批量写入，不阻塞 FlowActor；队列满时记录告警并丢弃。

开发库由 `auto_migrate` 创建列和索引。生产库 `auto_migrate=false` 时需要执行：

```sql
ALTER TABLE cdr_flows
  ADD COLUMN flow_id VARCHAR(64) NOT NULL DEFAULT '' AFTER exec_id,
  ADD COLUMN flow_version BIGINT NOT NULL DEFAULT 0 AFTER flow_id;

CREATE INDEX idx_cdr_flows_domain_flow_started
  ON cdr_flows (domain, flow_id, started_epoch);
```

## 当前限制

- queue/ACD 已实现 MVP，坐席登录/暂停接口已提供，坐席状态由
  `DeviceRegistry` 统一持有；队列配置已落数据库，等待音乐已接入，队列实时
  状态 API（waiting/assigned/坐席计数/统计）已接入；
- 流程 CRUD/reload/validate 已接入；共享 `default` flow 存放在 `default` domain；
- pjsua 已验证真实 SIP 的 playback/DTMF/bridge/queue；
- FlowActor 目前同步发送 ESL 命令（等待命令回复，不等待媒体），后续可拆
  command executor；
- `transfer` device 模式不等待目标应答，无应答回退属于阶段 B；
- queue 等待期间不支持按键回呼/留言/in-queue menu，属于阶段 B；
- 暂无 `schedule`、`http`、`voicemail`、`subflow` 等运营节点，属于阶段 C。
