# Flow Engine

## 存储

流程定义存放在数据库 `flows` 表：

```text
flows (
  id, domain, flow_id, name, version, definition LONGTEXT,
  enabled, created_at, updated_at
)
```

唯一键：`(domain, flow_id, version)`。`auto_migrate` 开启时，
`store.Migrate` 在还没有 `default` 流程时用 `ivr.DefaultFlow()` 写入
`default/default` v1。

`/fs/xml` entry dialplan 根据 inbound route 设置：

```text
cc_flow_id=<route flow_id，fallback default>
cc_flow_version=<route flow_version，fallback 0>
```

`InboundRouteProvider` 按 `domain + destination_number` 查 `inbound_routes`；
没有命中或路由禁用时回退到 `default` flow。route 的 `flow_version=0` 表示最新
enabled 版本。

`ivr.Manager` 按 `domain + flow_id + version` 加载、编译并缓存；运行中的通话
固定使用启动时的版本。修改 flow 或 inbound route 后，新通话立即生效。

`default` flow 允许跨 domain 回退：某个 domain 没有自己的 `default` flow 时，
先使用 `domain='default'` 的行，再回退到代码内置 flow。非 `default` 的 flow
不会跨 domain 回退。

## 定义格式

```json
{
  "flow_id": "support",
  "name": "support ivr",
  "start": "welcome",
  "fallback": "apology",
  "nodes": [
    {"id": "welcome", "runnable": "playback", "arguments": {"sound": "spec/welcome.wav"},
     "transitions": [{"result": "@success", "next": "menu"}]},
    {"id": "menu", "runnable": "input",
     "arguments": {"sound": "spec/menu.wav", "min": 1, "max": 1},
     "transitions": [
       {"result": "1", "next": "queue"},
       {"result": "9", "next": "hangup"},
       {"result": "@timeout", "next": "hangup"},
       {"result": "@invalid", "next": "apology"}
     ]},
    {"id": "queue", "runnable": "queue", "arguments": {"queue_name": "support"},
     "transitions": [
       {"result": "@timeout", "next": "apology"},
       {"result": "@overflow", "next": "apology"},
       {"result": "@error", "next": "apology"}
     ]},
    {"id": "apology", "runnable": "playback", "arguments": {"sound": "spec/busy.wav"},
     "transitions": [{"result": "@success", "next": "hangup"}, {"result": "@error", "next": "hangup"}]},
    {"id": "hangup", "runnable": "hangup"}
  ]
}
```

- `start`：起始节点，必填；
- `fallback`：可选，流程级兜底节点，一次执行最多进入一次；
- `nodes`：最多 500 个；ID 必须匹配 `[A-Za-z0-9][A-Za-z0-9_.-]{0,63}`，
  `title` 最长 128 字符；
- `runnable`：节点类型，见[节点](#节点)；
- `arguments`：节点参数，未知参数是编译错误；
- `transitions`：`result` 精确匹配节点结果，字符串比较，不允许前后空白。

> 上面是创建流程请求体的格式。数据库 `definition` 里对应的是 `id` 和
> `version`，`version` 由服务端分配。

## 结果与路由

节点结果有两类：

- `@` 开头的结果由引擎定义，每种节点能产生哪些结果是固定的；
- 其余结果是主叫输入的值，例如按键 `1`、`4821`、`*`，只有 `input` 会产生。

一个结果按下面的顺序找下一节点，命中即停：

1. 与结果完全相同的 transition；
2. 失败类结果没有专用边时，取该节点的 `@error` 边；
3. `input` 的输入值没有按键边认领时，取 `@success` 边；
4. 都没有：进入流程的 `fallback`；没有 fallback 或已经用过，挂断。

失败类结果：`@timeout`、`@invalid`、`@overflow`、`@no_answer`、`@busy`、`@error`。

## 变量与模板

字符串参数可以写 `${name}`，运行时替换成变量的值：

- `name` 是流程变量，由 `input.store_variable` 和 `assignment.variable` 写入；
- `call.id`、`call.domain`、`call.caller_number`、`call.caller_name`、
  `call.destination` 是只读的呼叫属性，来自 PARK 事件。

支持模板的参数见[节点参数](#节点参数)。规则：

- 模板里引用的变量必须由流程中某个节点写入，或是 `call.*`，否则编译错误
  `UNKNOWN_VARIABLE`；
- 运行时变量还没有值（写入它的节点不在这条路径上），节点返回 `@error`，
  不会把未解析的 `${...}` 交给 FreeSWITCH；
- 变量的值不会再被当作模板展开。值里带 `${` 时节点返回 `@error`，主叫姓名
  之类的来自 SIP 头的内容因此无法借用 FreeSWITCH 自己的变量展开；
- `condition` 比较的值是字面量，不是模板。

```json
{
  "flow_id": "callback",
  "name": "collect an account number",
  "start": "ask",
  "nodes": [
    {"id": "ask", "runnable": "input",
     "arguments": {"sound": "spec/ask_account.wav", "store_variable": "account", "min": 3, "max": 8},
     "transitions": [
       {"result": "@success", "next": "confirm"},
       {"result": "@timeout", "next": "sorry"},
       {"result": "@invalid", "next": "sorry"},
       {"result": "@error", "next": "sorry"}
     ]},
    {"id": "confirm", "runnable": "assignment",
     "arguments": {"variable": "greeting", "value": "spec/hello_${account}_from_${call.caller_number}.wav"},
     "transitions": [{"result": "@success", "next": "play"}, {"result": "@error", "next": "sorry"}]},
    {"id": "play", "runnable": "playback", "arguments": {"sound": "${greeting}"},
     "transitions": [
       {"result": "@success", "next": "route"},
       {"result": "@timeout", "next": "route"},
       {"result": "@error", "next": "route"}
     ]},
    {"id": "route", "runnable": "condition",
     "arguments": {"variable": "account", "matches": "^1[0-9]{2}$"},
     "transitions": [{"result": "@true", "next": "vip"}, {"result": "@false", "next": "handoff"}]},
    {"id": "vip", "runnable": "queue", "arguments": {"queue_name": "vip"},
     "transitions": [
       {"result": "@timeout", "next": "sorry"},
       {"result": "@overflow", "next": "sorry"},
       {"result": "@error", "next": "sorry"}
     ]},
    {"id": "handoff", "runnable": "transfer",
     "arguments": {"target": "${account}", "transfer_mode": "dialplan"},
     "transitions": [{"result": "@error", "next": "sorry"}]},
    {"id": "sorry", "runnable": "hangup", "arguments": {"cause": "NORMAL_CLEARING"}}
  ]
}
```

## 编译

发布和加载走同一个 `Compile(def) (*Flow, LintResult)`：

- 结构检查：节点 ID、`start`、边和 fallback 的目标；
- 每个节点的 `arguments` 解码成该类型的参数结构，数字不经过浮点；
- 按节点能产生的结果检查每条边和每个结果；
- 引用的变量必须存在；
- 产生 error 时 `Flow` 为 nil。

发布时 error 必须为空，返回 `400 FLOW_INVALID`；warning 允许发布并随响应返回。
加载时编译失败的流程不可用：这一通会挂断，不会退回到别的流程。

### 错误码

| 范围 | code | 含义 |
|---|---|---|
| 流程 | `NO_NODES` / `TOO_MANY_NODES` | 没有节点，或超过 500 个 |
| 流程 | `MISSING_START` / `MISSING_START_NODE` | `start` 未设置，或指向不存在的节点 |
| 流程 | `MISSING_FALLBACK_NODE` | `fallback` 指向不存在的节点 |
| 节点 | `MISSING_NODE_ID` / `INVALID_NODE_ID` / `DUPLICATE_NODE_ID` | 节点 ID 缺失、格式不对或重复 |
| 节点 | `NODE_TITLE_TOO_LONG` | `title` 超过 128 字符 |
| 节点 | `MISSING_RUNNABLE` / `UNKNOWN_RUNNABLE` | 没有类型，或类型不存在 |
| 参数 | `UNKNOWN_ARGUMENT` | 未知的参数名，通常是拼写错误 |
| 参数 | `INVALID_ARGUMENTS` | `arguments` 不是 JSON 对象 |
| 参数 | `MISSING_<参数名>` | 必填参数缺失，或为空 |
| 参数 | `INVALID_<参数名>` | 类型、范围、枚举或格式不对 |
| 参数 | `INVALID_DIGIT_RANGE` | `input` 的 `min` 大于 `max` |
| 参数 | `CONDITION_NO_OPERATOR` / `CONDITION_MULTIPLE_OPERATORS` | `condition` 必须且只能有一个比较符 |
| 参数 | `CONDITION_EMPTY_IN` | `condition.in` 不能是空数组 |
| 参数 | `INVALID_TARGET` | `device` 模式的 `target` 不是合法设备号 |
| 变量 | `UNKNOWN_VARIABLE` | 模板或 `condition` 引用了没人写入、也不是 `call.*` 的变量 |
| 边 | `EMPTY_TRANSITION_RESULT` / `INVALID_TRANSITION_RESULT` / `DUPLICATE_TRANSITION_RESULT` | 结果为空、带前后空白或重复 |
| 边 | `IMPOSSIBLE_TRANSITION` | 这条边的结果该节点永远不会产生，例如 `queue` 的 `@success`，或超出 `min`/`max`、不匹配 `regexp` 的按键 |
| 边 | `MISSING_TRANSITION_TARGET` | `next` 指向不存在的节点 |
| 边 | `MISSING_SUCCESS_EDGE` / `MISSING_TRUE_EDGE` / `MISSING_FALSE_EDGE` | 正常结果没有边，流程也没有 fallback |
| 边 | `NO_ERROR_EDGE` | 节点可能失败，但没有失败结果的边、没有 `@error` 边、也没有 fallback |
| 边 | `MISSING_INPUT_EDGE` | `input` 既没有按键边也没有 `@success` 边，流程也没有 fallback |
| 结构 | `UNREACHABLE_NODE` | 从 `start` 和 `fallback` 都走不到 |
| 结构 | `FALLBACK_NO_ERROR_EDGE` | fallback 节点可能失败，但某个失败结果没有边 |
| 结构 | `FALLBACK_NO_EXIT` | fallback 节点的正常结果没有边 |
| API | `QUEUE_NOT_FOUND` | validate 接口额外检查：`queue_name` 引用的队列不存在 |

`UNREACHABLE_NODE` 是 error 而不是 warning：写错的边目标、永远走不到的节点，在
发布时就应该被拦下。

### 警告

| code | 含义 |
|---|---|
| `NO_FALLBACK` | 没有 fallback，没被路由的结果会直接挂断 |
| `SLEEP_TOO_LONG` | `sleep` 超过 300 秒 |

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

- 新版本默认 `enabled=1`，最新 enabled 版本就是 `flow_version=0` 加载的版本；
- `DELETE` 是软禁用版本，不物理删除历史；
- 写操作成功后由 API 调用 `ivr.Manager.InvalidateFlow`；
- 运行中的通话继续使用已加载的 `*Flow`，只有新通话重新加载；
- `POST .../reload` 用于手工改库后强制清缓存；
- `POST .../validate` 是发布前 dry-run，不落库、不清缓存。

共享的 `default` flow 存放在 `default` domain；修改它会影响所有回退到默认
flow 的 domain。

## 节点

| 节点 | 结果 | 结束流程 | 说明 |
|---|---|---|---|
| `playback` | `@success` `@timeout` `@error` | | 播放一个声音 |
| `input` | 输入值 `@success` `@timeout` `@invalid` `@error` | | 放提示音并收号 |
| `condition` | `@true` `@false` | | 比较一个变量 |
| `assignment` | `@success` `@error` | | 写一个流程变量 |
| `sleep` | `@success` | | 等待 |
| `queue` | `@timeout` `@overflow` `@error` | 是 | 进入 ACD 队列，坐席接听后流程结束 |
| `transfer` | `@no_answer` `@busy` `@error` | 是 | 转到分机或 dialplan |
| `hangup` | `@hangup` | 是 | 挂断并结束 |

“结束流程”的节点只有失败结果需要连边。成功时不产生结果，流程直接结束，通话
由队列、坐席或 dialplan 接管。

### 节点参数

| 节点 | 参数 | 必填 | 校验 |
|---|---|---|---|
| `playback` | `sound` | 是 | 不含空白、引号、反斜杠、控制字符，最长 512，可写模板 |
| | `timeout_seconds` | 否 | 1–300，默认 60 |
| `input` | `sound` | 是 | 同 `playback.sound` |
| | `invalid_sound` | 否 | 同上，默认 `silence_stream://250` |
| | `store_variable` | 否 | `[A-Za-z0-9_]{1,64}`，默认 `result` |
| | `min` / `max` | 否 | 1–32，`min <= max`，默认 1 |
| | `tries` | 否 | 1–10，默认 1 |
| | `timeout_ms` / `digit_timeout_ms` | 否 | 1000–60000，默认 5000 |
| | `terminator` | 否 | 数字、`*`、`#`，1–8 位，默认 `#` |
| | `regexp` | 否 | 整串匹配输入值，默认 `\d+` |
| | `timeout_seconds` | 否 | 整个节点的上限，1–600；不填时为 `tries × (timeout_ms + digit_timeout_ms + 60s) + 10s` |
| `condition` | `variable` | 是 | 流程变量名或 `call.<属性>` |
| | `equals` / `not_equals` / `in` / `matches` / `empty` | 选一个 | 字面量：字符串、数字、布尔；`in` 是非空数组；`matches` 是 Go 正则搜索 |
| `assignment` | `variable` | 是 | `[A-Za-z0-9_]{1,64}` |
| | `value` | 是 | 字符串、数字、布尔，可写模板 |
| `sleep` | `seconds` | 是 | 1–86400 |
| `queue` | `queue_name` | 是 | `[A-Za-z0-9_.-]{1,64}`，可写模板 |
| | `max_wait_seconds` | 否 | 0–3600，0 用队列配置（上限即 ACD 的最大等待 3600 秒） |
| `transfer` | `target` | 是 | 不含空白，最长 128，可写模板 |
| | `transfer_mode` | 是 | `device` 或 `dialplan` |
| | `target_domain` | 否 | 默认当前 domain，仅 `device` |
| | `timeout_seconds` | 否 | 1–55，默认 30，仅 `device` |
| | `context` | 否 | 默认 `default`，仅 `dialplan` |
| `hangup` | `cause` | 否 | FreeSWITCH 定义的 cause 名，默认 `NORMAL_CLEARING` |

数字写成 JSON 数字。`assignment.value` 和 `condition` 的比较值也接受数字和
布尔，按原文保存，`13800138000` 不会变成 `13800138000.0` 或科学计数法。

### playback

FreeSWITCH `playback`。按 `PLAYBACK_STOP` 的 `Playback-Status` 判断成败，
`done` 和 `break` 都是 `@success`；没有 `PLAYBACK_STOP` 时看完成事件的
`Application-Response` 是否为 `FILE PLAYED`。

超过 `timeout_seconds` 仍未完成：先发 `uuid_break <leg> all` 并等它的完成事件，
再返回 `@timeout`。被打断的播放约 20ms 补出完成事件，这段时间不算在下一个
节点里。

### input

FreeSWITCH `play_and_get_digits`。结果判定：

| 情况 | 结果 |
|---|---|
| 收到的值匹配 `regexp` | 输入值本身；存入 `store_variable` |
| 值不匹配 `regexp` | `@invalid` |
| `tries` 次都没有收齐 | `@timeout` |
| 展开声音参数失败，或 FreeSWITCH 没有执行 | `@error` |

`regexp` 是整串匹配。FreeSWITCH 自己只在值里搜索，`\d+` 会放过 `1*`，所以
引擎把它包成 `^(?:regexp)$` 再交给 FreeSWITCH，编译检查按键边时用同一个
正则（见 `docs/spike0-events.md`）。

看门狗：

- 设了 `timeout_seconds` 就用它；
- 否则是 `tries × (timeout_ms + digit_timeout_ms + 60s) + 10s`，每次尝试有 60 秒
  的提示音余量。

看门狗不能打断 FreeSWITCH 还在进行的尝试，所以宁可偏长：提示音加无效提示音
超过 60 秒的节点要显式设置 `timeout_seconds`。

看门狗到点时，收号不会因为 `uuid_break` 而结束。引擎在 `uuid_break` 之后
注入 `min` 个 `0` 和终止键作为占位按键，让 FreeSWITCH 立即补出完成事件，并在
返回 `@timeout` 之前把它消费掉，占位按键不会进入流程变量。

### queue

```json
{
  "id": "queue_support",
  "runnable": "queue",
  "arguments": {"queue_name": "support", "max_wait_seconds": 120},
  "transitions": [
    {"result": "@timeout", "next": "announce"},
    {"result": "@overflow", "next": "announce"},
    {"result": "@error", "next": "hangup"}
  ]
}
```

- 队列成员、strategy、等待音乐等全部来自数据库 `queues` / `queue_members`，
  按 `domain + name` 隔离；flow 只引用队列名；
- 坐席接听后流程结束，通话不挂断；之后同一通电话再带着同一个
  `flow_id@version` 被 park，流程不会从头再跑；
- 排队超时返回 `@timeout`；队列满返回 `@overflow`；队列不存在、不可用，或
  等待被取消，返回 `@error`。只有“满”才是 `@overflow`，配置错误不该让主叫
  走“坐席全忙”的分支；
- caller 挂断时流程结束，并取消排队。

### transfer

```json
{
  "id": "transfer_agent",
  "runnable": "transfer",
  "arguments": {"target": "1002", "transfer_mode": "device", "timeout_seconds": 25},
  "transitions": [
    {"result": "@no_answer", "next": "apology"},
    {"result": "@busy", "next": "apology"},
    {"result": "@error", "next": "apology"}
  ]
}
```

`device`：opencc 呼叫目标分机，等到对方应答才算成功，流程随即结束。

| 情况 | 结果 |
|---|---|
| 目标在 `timeout_seconds` 内应答 | 流程结束，通话桥接给目标 |
| 目标返回忙（`USER_BUSY`） | `@busy` |
| 超时，或目标没有应答、拒接 | `@no_answer` |
| 提交失败或其他错误 | `@error` |

流程因为 `@no_answer` / `@busy` / `@error` 继续时，目标一路已经取消，不会有
一路电话在后台继续振铃。

```json
{
  "id": "transfer_external",
  "runnable": "transfer",
  "arguments": {"target": "9999", "transfer_mode": "dialplan", "context": "default"},
  "transitions": [{"result": "@error", "next": "apology"}]
}
```

`dialplan`：`uuid_transfer <leg> <target> XML <context>`，控制权交给 FreeSWITCH
dialplan。引擎先清掉通道上的 `cc_flow_id`，dialplan 再 park 这通电话时不会被
当成流程入口。`uuid_transfer` 被拒绝时返回 `@error`。

### hangup

`cause` 必须是 FreeSWITCH 定义的 cause 名（`NORMAL_CLEARING`、`USER_BUSY`、
`NO_ANSWER` 等）。挂断命令被 FreeSWITCH 拒绝时最多发 3 次，仍失败则强制关闭
这通电话，由通话管理器完成拆线：主叫不会停在 park 上没有 Actor。

## 运行模型

- 每个 Call 一个 Actor，从 `telephony.Manager` 的 `CallEventSink` 接收事件；
- `CHANNEL_PARK` + `cc_flow_id` 启动。流程把通话交出去之后（队列接通、转接
  成功），同一通电话再带着同一个 `flow_id@version` 被 park 不会重新启动；
- 每次执行应用前 `uuid_setvar <leg> cc_flow_exec <token>`，只接受带当前
  token 的完成事件，上一个应用迟到的完成事件不会被当成本次的；
- 主叫挂断立即结束流程，不再发送挂断命令；即使挂断事件在收件箱满时被
  挤掉，也一样立即结束；
- Actor 收件箱（1024）满时丢弃事件并计数 `ivr_flow_events_dropped_total`。
  事件只是捷径，节点都有自己的看门狗，丢事件不会丢通话；
- 一次执行最多 100 个节点，超过时进入 fallback（reason=`max_steps`）；
- 结果没有边可走时进入 fallback（reason=`no_route`）；fallback 只进入一次，
  之后再无路可走就挂断。

## 指标

```text
ivr_flow_node_total{domain,flow_id,flow_version,node_id,runnable,result}
ivr_flow_node_duration_ms_total{domain,flow_id,flow_version,node_id,runnable,result}
ivr_flow_completed_total{domain,flow_id,flow_version,result}
ivr_flow_fallback_total{domain,flow_id,flow_version,reason}
ivr_flow_events_dropped_total{domain}
ivr_flow_hangup_failed_total{domain}
```

- `ivr_flow_completed_total.result`：`hangup`（流程挂断或主叫已挂断）、
  `handoff`（队列接通或转接成功）、`canceled`（服务关闭）、`no_route`、
  `fallback_failed`、`max_steps`；
- `ivr_flow_fallback_total.reason`：`no_route`、`max_steps`；
- `ivr_flow_node_total.result`：`@` 开头的结果保留原值；主叫输入的值归一为
  `input`，避免按键放大 Prometheus 基数，原始值仍写 `cdr_flows.result`；
- 耗时是累计毫秒 counter，平均耗时用 `rate(sum)/rate(count)` 计算。

## cdr_flows

每个节点执行写一行：

```text
domain, node, call_id, exec_id, flow_id, flow_version, flow_node_id, title,
runnable, arguments, result, error, started_epoch, ended_epoch
```

- `arguments` 是节点配置快照，不是运行时变量；
- `flow_id` / `flow_version` 用于按流程聚合；
- 由 `cdr.FlowWriter` 异步批量写入，不阻塞 Actor；队列满时记录告警并丢弃。

开发库由 `auto_migrate` 创建列和索引。生产库 `auto_migrate=false` 时需要执行：

```sql
ALTER TABLE cdr_flows
  ADD COLUMN flow_id VARCHAR(64) NOT NULL DEFAULT '' AFTER exec_id,
  ADD COLUMN flow_version BIGINT NOT NULL DEFAULT 0 AFTER flow_id;

CREATE INDEX idx_cdr_flows_domain_flow_started
  ON cdr_flows (domain, flow_id, started_epoch);
```

## 当前限制

- `queue` 接通、`transfer` 成功后流程即结束。通话结束后的继续（回主菜单、
  满意度评价、`after_bridge`）属于阶段 B；
- 队列等待期间不支持按键、留言、队内菜单，属于阶段 B；
- 没有发布模型（草稿 / 发布 / 指针），编译后的 Flow 也没有进入
  `ConfigSnapshot`，属于阶段 C；
- 流程没有运行记录和 `end_reason`，只有逐节点的 `cdr_flows`，属于阶段 D；
- 没有 `schedule`、`http`、`voicemail`、`subflow` 等运营节点；
- 变量只在流程内有效，不会导出到坐席 leg；
- 被打断的应用如果拖过两次等待（各 2 秒）才补出完成事件，这个事件带的是
  下一个应用的 token，会被当成下一个应用的完成事件。实测被打断的 `playback`
  约 20 毫秒补出完成事件，收号在占位按键之后立即补出；
- 按 [节点参数](#节点参数) 写的模板和正则只在 opencc 一侧编译，FreeSWITCH
  用的 PCRE 与 Go 正则在常见写法上一致，但后行断言这类 Go 不支持的语法会被
  拒绝。
