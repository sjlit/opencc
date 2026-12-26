# Flow Engine

## 存储

流程定义存放在数据库 `flows` 表，每个 revision 不可变：

```text
flows (
  id, domain, flow_id, name, version, definition LONGTEXT,
  created_at, updated_at
)
flow_releases (
  id, domain, flow_id, active_version, revision, updated_at
)
```

唯一键：`(domain, flow_id, version)`；`flow_releases` 按
`(domain, flow_id)` 唯一，指向当前生效的 `active_version`。创建 revision 不会
生效，`publish` 移动 active 指针，`rollback` 就是把指针移回旧 revision。
开发库可以直接清空重建，不保留旧 schema 兼容逻辑。

每次流程执行创建一条 `flow_runs` 摘要，channel 上带 `cc_flow_run_id`；
节点执行追加到 `flow_run_steps`（节点执行事实的唯一来源，CDR 详情也读它）。
运行中的通话固定使用启动时解析出的具体版本。FlowRun 只用于观测/审计，不保存
流程变量、子流程调用栈或等待状态，不参与流程恢复；进程重启后按 clean-slate
策略中断通话并把遗留 run 标为 `interrupted`。

run 摘要和节点步骤均由后台异步写入器重试写入；终态 run 摘要和节点步骤会先落
磁盘 spool，数据库恢复或下次启动后幂等重放，因此不会阻塞 Actor 处理通话事件。

`store.Migrate` 只负责创建/更新 schema；应用启动时会为配置中的每个 domain
分别写入自己的 `default/default` v1 active release（含配置的 `default_domain`、
`telephony.domains` 和 bootstrap domain），不再无条件创建 `default` domain。
因此 flow 和 route 引用不会跨域解析。

`/fs/xml` entry dialplan 根据 inbound route 和 flow release 设置具体版本：

```text
cc_flow_id=<route flow_id，未命中时当前 domain 的 default>
cc_flow_version=<具体版本号>
```

`InboundRouteProvider` 按 `domain + destination_number` 查 `inbound_routes`；
没有命中或路由禁用时回退到 `default` flow。route 的 `flow_version=0` 表示跟随
active release，由 `ConfigSnapshot` 在生成 dialplan 时解析成具体版本。route
显式指定版本时固定使用该版本。

`ivr.Manager` 按 `domain + flow_id + 具体 version` 加载、编译并使用有界 LRU
缓存（默认 1024 条，可配置）；revision 不可变，缓存不需要手工失效，淘汰缓存
不会影响正在运行的通话。发布或回滚后，新通话立即使用新指针解析的版本。
子流程的 `version: 0` 在首次解析时通过 active resolver（生产接线到
`ConfigSnapshot`）取当前发布版本，并在本次通话内固定；没有 resolver 时对
active 解析结果做短暂缓存，避免同一版本重复访问存储。

`default` flow 按 domain 独立存在，不跨 domain 回退。若某 domain 缺少 local
default flow，加载失败时才使用代码内置 fallback（仅用于数据库不可用的容错）。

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
- `variables`：可选变量声明，`{"name":"x","type":"string|number|bool","default":"..."}`；
  声明的默认值在流程启动时写入变量作用域，声明过的变量可以在模板中引用；
- `exports`：可选导出声明，`{"variable":"account","name":"cc_var_account"}`；
  handoff 给队列坐席/转接目标/dialplan 时把变量写到 leg 的显式 channel 变量，
  `name` 必须匹配 `cc_var_[a-z0-9_]{1,55}`，避免覆盖系统变量；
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
4. 都没有：`queue`/`transfer` 成功这类可交接通话的节点直接结束 run（状态
   `handed_off`，通话继续）；其他情况进入流程的 `fallback`；没有 fallback 或
   已经用过，挂断。

失败类结果：`@timeout`、`@invalid`、`@overflow`、`@no_answer`、`@busy`、`@error`。

## 变量与模板

字符串参数可以写 `${name}`，运行时替换成变量的值：

- `name` 是流程变量，由 `input.store_variable` 和 `assignment.variable` 写入；
- `call.id`、`call.domain`、`call.caller_number`、`call.caller_name`、
  `call.destination` 是只读的呼叫属性，来自 PARK 事件。

支持模板的参数见[节点参数](#节点参数)。规则：

- 模板里引用的变量必须已声明、由流程中某个节点写入，或是 `call.*`，否则
  编译错误 `UNKNOWN_VARIABLE`；编译器还会做路径敏感分析，变量只在部分分支
  写入时给出 `VARIABLE_MAY_BE_UNSET` 警告，导出变量则给出 `EXPORT_MAY_BE_UNSET`；
- 运行时变量还没有值（声明后没有默认值且执行路径没有写入），或写入它的节点
  不在这条路径上，节点返回 `@error`，不会把未解析的 `${...}` 交给 FreeSWITCH；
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
- 引用的变量必须存在，并检查变量是否在所有路径上都已赋值（路径敏感警告）；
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
| 参数 | `INVALID_EXPRESSION` | `expression` 解析或校验失败 |
| 参数 | `SWITCH_NO_CASES` / `INVALID_SWITCH_CASE` / `DUPLICATE_SWITCH_CASE` | `switch` cases 为空、格式非法或重复 |
| 参数 | `INVALID_INPUT_NAME` / `INVALID_OUTPUT_NAME` | `subflow` 输入/输出变量名非法 |
| 参数 | `CONDITION_NO_OPERATOR` / `CONDITION_MULTIPLE_OPERATORS` | `condition` 必须且只能有一个比较符 |
| 参数 | `CONDITION_EMPTY_IN` | `condition.in` 不能是空数组 |
| 参数 | `INVALID_TARGET` | `device` 模式的 `target` 不是合法设备号 |
| 变量 | `UNKNOWN_VARIABLE` | 模板或 `condition` 引用了没有声明、没人写入、也不是 `call.*` 的变量 |
| 变量 | `INVALID_VARIABLE_NAME` / `DUPLICATE_VARIABLE` | 变量声明名非法或重复 |
| 变量 | `INVALID_VARIABLE_TYPE` / `INVALID_VARIABLE_DEFAULT` | 声明类型未知，或默认值不符合类型 |
| 变量 | `INVALID_EXPORT_NAME` / `DUPLICATE_EXPORT_NAME` | 导出 channel 变量名非法或重复 |
| 变量 | `INVALID_EXPORT_VARIABLE` | 导出声明的 `variable` 为空 |
| 变量 | `TOO_MANY_EXPORTS` | 导出变量超过 30 个（队列会额外占用 2 个内部变量，originate 上限 32） |
| 边 | `EMPTY_TRANSITION_RESULT` / `INVALID_TRANSITION_RESULT` / `DUPLICATE_TRANSITION_RESULT` | 结果为空、带前后空白或重复 |
| 边 | `RETURN_HAS_TRANSITIONS` | `return` 节点不允许配置出边 |
| 边 | `IMPOSSIBLE_TRANSITION` | 这条边的结果该节点永远不会产生，例如未知的 `@result`，或超出 `min`/`max`、不匹配 `regexp` 的按键 |
| 边 | `MISSING_TRANSITION_TARGET` | `next` 指向不存在的节点 |
| 边 | `MISSING_SUCCESS_EDGE` / `MISSING_TRUE_EDGE` / `MISSING_FALSE_EDGE` | 正常结果没有边，流程也没有 fallback |
| 边 | `NO_ERROR_EDGE` | 节点可能失败，但没有失败结果的边、没有 `@error` 边、也没有 fallback |
| 边 | `MISSING_INPUT_EDGE` | `input` 既没有按键边也没有 `@success` 边，流程也没有 fallback |
| 结构 | `UNREACHABLE_NODE` | 从 `start` 和 `fallback` 都走不到 |
| 结构 | `FALLBACK_NO_ERROR_EDGE` | fallback 节点可能失败，但某个失败结果没有边 |
| 结构 | `FALLBACK_NO_EXIT` | fallback 节点的正常结果没有边 |
| API | `QUEUE_NOT_FOUND` | `queue_name` 引用的队列不存在 |
| API | `SUBFLOW_NOT_FOUND` | `subflow.flow_id` 及指定版本/active 版本不存在 |
| API | `SUBFLOW_OUTPUT_UNKNOWN` | `subflow.outputs` 引用的子流程变量不存在且子流程也没有节点写入它 |

`UNREACHABLE_NODE` 是 error 而不是 warning：写错的边目标、永远走不到的节点，在
发布时就应该被拦下。

### 警告

| code | 含义 |
|---|---|
| `NO_FALLBACK` | 没有 fallback，没被路由的结果会直接挂断 |
| `SLEEP_TOO_LONG` | `sleep` 超过 300 秒 |
| `VARIABLE_MAY_BE_UNSET` | 模板、条件、表达式或 `switch` 引用的变量不是在所有路径上都已赋值 |
| `EXPORT_MAY_BE_UNSET` | `queue`/`transfer` 交接时的导出变量不是在所有路径上都已赋值 |
| `HANDOFF_MEDIA_NODE` | `queue`/`transfer` 的 `@success` 边在 `wait_bridge_end` 之前到达播放/收号/TTS/交接节点 |
| `SUBFLOW_INPUT_UNKNOWN` | `subflow.inputs` 映射的子流程变量不存在（子流程没有声明也没有节点写入） |

## 编辑器布局与节点元数据

流程定义可以选择携带 `layout`，只用于 Web 画布还原节点位置，引擎编译时忽略：

```json
"layout": {
  "nodes": {
    "welcome": {"x": 120, "y": 80},
    "queue": {"x": 420, "y": 80}
  }
}
```

- 随不可变版本一起保存；旧流程没有 `layout` 时编辑器自动布局；
- `GET /api/v1/flow-kinds` 返回所有注册节点的元数据（参数类型、必填、范围、
  枚举、默认值、固定结果、是否结束流程、是否由主叫输入决定结果以及流程级限制），
  与编译器的参数 tag 和注册表同源，供画布编辑器生成表单与出线口；
- 编译错误/警告在 `node_id`、`code`、`message` 之外，参数问题带 `field`，
  连线问题带 `transition_result`，方便前端定位。

## CRUD / reload

流程通过 API 管理，版本不可变：

```http
GET    /api/v1/flow-kinds
GET    /api/v1/flows
POST   /api/v1/flows
GET    /api/v1/flows/{flow_id}
GET    /api/v1/flows/{flow_id}/versions
GET    /api/v1/flows/{flow_id}/versions/{version}
POST   /api/v1/flows/{flow_id}/versions
POST   /api/v1/flows/{flow_id}/publish        {"version": 2}
POST   /api/v1/flows/{flow_id}/rollback       {"version": 1}
POST   /api/v1/flows/{flow_id}/validate

GET    /api/v1/flow-runs?call_id=&flow_id=&status=&limit=
GET    /api/v1/flow-runs/stats?flow_id=&status=&from=&to=
GET    /api/v1/flow-runs/{run_id}
```

- `POST /flows` 创建流程 v1 并把它设为 active；
- `POST /flows/{id}/versions` 只创建未发布 revision，不改变当前生效版本；
- `publish` 把 active 指针移动到指定 revision；`rollback` 使用同一个语义发布
  旧 revision；
- 发布/回滚成功后刷新 `ConfigSnapshot`，`/fs/xml` 为新通话解析到新版本；
- 运行中的通话继续使用已加载的 `*Flow`，FlowRun 记录具体版本；
- `POST .../validate` 是发布前 dry-run，不落库；
- flow-runs 查询按 token 所属 domain 隔离，需要 supervisor/admin 权限。

每个 domain 都有自己的 `default` flow 和 active release；修改并发布它只影响
该 domain 的路由回退，不会跨 domain 生效。

## 节点

| 节点 | 结果 | 结束流程 | 说明 |
|---|---|---|---|
| `playback` | `@success` `@timeout` `@error` | | 播放一个声音 |
| `speak` | `@success` `@timeout` `@error` | | 通过 FreeSWITCH `speak` 播放 TTS |
| `input` | 输入值 `@success` `@timeout` `@invalid` `@error` | | 放提示音并收号 |
| `condition` | `@true` `@false` | | 比较一个变量 |
| `expression` | `@true` `@false` `@error` | | 用小型无副作用表达式判断条件 |
| `switch` | 命中的 case 值 `@success` | | 按变量值匹配 cases；未命中走 `@success` 默认分支 |
| `subflow` | `@success` `@error` | | 调用子流程，可映射输入输出变量 |
| `return` | `@success` | 是 | 子流程结束并返回调用方 |
| `assignment` | `@success` `@error` | | 写一个流程变量 |
| `sleep` | `@success` | | 等待 |
| `queue` | `@success` `@digit` `@timeout` `@overflow` `@error` | 否 | 进入 ACD 队列；成功后可以继续；开启 dtmf 时按键返回 `@digit` |
| `transfer` | `@success` `@no_answer` `@busy` `@error` | 否 | 转到分机或 dialplan；成功后可以继续也可以无出边交接通话 |
| `wait_bridge_end` | `@ended` `@released` `@timeout` | 否 | 等待当前桥接结束；`@released` 需显式出边，表示坐席主动释放、客户回到流程 |
| `schedule` | `@open` `@closed` `@error` | 否 | 按数据库日历的工作日/例外规则分支 |
| `hangup` | `@hangup` | 是 | 挂断并结束 |

“可以交接通话”的节点（`queue`、`transfer`）成功结果 `@success` 如果有出边就
继续执行；没有出边就以 `handed_off` 结束 run，通话继续由坐席/队列/dialplan
接管。`hangup` 结束通话并直接把 run 记为 `completed`。

### 节点参数

| 节点 | 参数 | 必填 | 校验 |
|---|---|---|---|
| `playback` | `sound` | 是 | 不含空白、引号、反斜杠、控制字符，最长 512，可写模板 |
| | `timeout_seconds` | 否 | 1–300，默认 60 |
| `speak` | `engine` | 否 | TTS 引擎名，默认 `tts_commandline` |
| | `voice` | 否 | TTS voice，默认 `zh` |
| | `text` | 是 | 1–1024 字符，不含控制字符和 `|`，可写模板 |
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
| `expression` | `expression` | 是 | 无副作用表达式：`and` / `or` / `not`、`== != < <= > >=`、`matches`、`in [..]`，以及 `empty` / `exists` / `len` / `starts_with` / `ends_with` / `contains`、`in_list("名单名")`（按 `call.caller_number` 查号码名单） |
| `subflow` | `flow_id` | 是 | `[a-z0-9][a-z0-9_-]{0,63}` |
| | `version` | 否 | 具体版本；0 或省略表示 active release |
| | `inputs` | 否 | 子流程变量名 -> 父流程模板映射 |
| | `outputs` | 否 | 父流程变量名 -> 子流程变量名映射 |
| `switch` | `variable` | 是 | 流程变量名或 `call.<属性>` |
| | `cases` | 是 | 非空、无重复、无前后空白、不能以 `@` 开头 |
| `assignment` | `variable` | 是 | `[A-Za-z0-9_]{1,64}` |
| | `value` | 是 | 字符串、数字、布尔，可写模板 |
| `sleep` | `seconds` | 是 | 1–86400 |
| `queue` | `queue_name` | 是 | `[A-Za-z0-9_.-]{1,64}`，可写模板 |
| | `max_wait_seconds` | 否 | 0–3600，0 用队列配置（上限即 ACD 的最大等待 3600 秒） |
| | `dtmf` | 否 | 默认 false；为 true 时等待期间监听主叫 DTMF，按键立即取消排队并返回 `@digit`；需要 `@digit` 出边或流程 fallback，否则编译报 `MISSING_DIGIT_EDGE` |
| | `dtmf_variable` | 否 | 默认 `dtmf_digit`，保存触发的按键；`dtmf=true` 时由 queue 节点写入 |
| | `priority` | 否 | 默认 false；为 true 时优先于普通呼叫排队和跨队列调度，常用于释放后回队 |
| `schedule` | `calendar` | 是 | 本 domain 日历名 `[A-Za-z0-9_.-]{1,64}`，可写模板 |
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

### speak

通过 FreeSWITCH `speak` 应用播放 TTS，参数为 `<engine>|<voice>|<text>`；
`text` 先展开模板再校验。完成事件为 `Application=speak`，`Application-Response`
包含 `ERROR` 或 `-ERR` 时返回 `@error`，超时和播放中断与 `playback` 相同。
默认值对应队列已使用的 `tts_commandline` / `zh`，具体 voice 需在 FreeSWITCH
侧可用。

### input

FreeSWITCH `play_and_get_digits`。结果判定：

| 情况 | 结果 |
|---|---|
| 收到的值匹配 `regexp` | 输入值本身；存入 `store_variable` |
| 值不匹配 `regexp` | `@invalid` |
| `tries` 次都没有收齐 | `@timeout` |
| 展开声音参数失败，或 FreeSWITCH 没有执行 | `@error` |

`regexp` 是整串匹配，校验和 `tries` 重试由引擎负责。每次尝试执行一次
`play_and_get_digits`（`tries=1`）；值不匹配 `regexp` 时，若还有剩余次数，
引擎播放 `invalid_sound` 后再试一次。因此 FreeSWITCH 侧始终收到一个宽松的
按键正则，它既不会绕过引擎的校验，也能接受看门狗注入的占位按键（见
`docs/spike0-events.md`）。

看门狗：

- 设了 `timeout_seconds` 就用它；
- 否则是 `tries × (timeout_ms + digit_timeout_ms + 60s) + 10s`，每次尝试有 60 秒
  的提示音余量。

看门狗不能打断 FreeSWITCH 还在进行的尝试，所以宁可偏长：提示音加无效提示音
超过 60 秒的节点要显式设置 `timeout_seconds`。

看门狗到点时，收号不会因为 `uuid_break` 而结束。引擎在 `uuid_break` 之后
注入 `min` 个 `0` 和终止键作为占位按键，让 FreeSWITCH 立即补出完成事件，并在
返回 `@timeout` 之前把它消费掉，占位按键不会进入流程变量。因为 FreeSWITCH
收到的是宽松正则，即使流程自己的 `regexp` 拒绝 `0` 或长度不匹配，占位按键也
一定能让收号立即结束。

### expression

`expression` 用纯声明式表达式做复合条件判断，不执行任意脚本。表达式里的变量
必须在 flow 中声明或被节点写入，`call.*` 可直接引用；运行期求值失败返回
`@error`。字符串字面量支持 `\n`、`\t`、`\r`、`\\`、`\"`；其他反斜杠转义
（如 `\d`）会保留反斜杠，便于写 `matches` 正则。比较要求两侧类型一致：
字符串和数字不会隐式转换（例如字符串变量 `account` 的 `"1"` 与数字字面量
`1` 不相等，`account > 1` 返回 `@error`）；只有两侧都是 number 类型时才做数值
比较。声明为 number/bool 的变量按声明类型求值，其余按字符串求值。静态正则
在编译时缓存，只有动态正则才在运行期编译。

```json
{
  "id": "vip_check",
  "runnable": "expression",
  "arguments": {
    "expression": "not empty(call.caller_number) and call.caller_number matches \"^1\" and len(call.destination) >= 3"
  },
  "transitions": [
    {"result": "@true", "next": "vip"},
    {"result": "@false", "next": "normal"},
    {"result": "@error", "next": "normal"}
  ]
}
```

`in_list("vip")` 以 `call.caller_number` 判断是否命中该 domain 的号码名单。名单名必须是
`[A-Za-z0-9_.-]{1,64}` 的字面量；发布流程时校验名单存在（`CALLER_LIST_NOT_FOUND`）；运行时名单被删除或求值失败返回 `@error`。可组合使用，例如
`in_list("blacklist")` 命中则挂断、`in_list("vip")` 命中则进入 VIP 队列。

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

- 流程 `exports` 声明的变量会写入坐席 leg 的 channel 变量（例如 `cc_var_account`）；
- 队列成员、strategy、等待音乐等全部来自数据库 `queues` / `queue_members`，
  按 `domain + name` 隔离；flow 只引用队列名；
- 坐席接听后产生 `@success`，通话不挂断；没有 `@success` 出边时 run 以
  `handed_off` 结束，之后同一通电话再次 park 不会从头再跑；有出边时可以继续
  执行（典型是接 `wait_bridge_end` 做桥接结束后的满意度）。`@success` 直接接
  `wait_bridge_end` 时，`queue` 会在入队前给主叫 leg 设置
  `park_after_bridge=true`，保证坐席挂断后主叫仍被 park 而不是被 FreeSWITCH
  销毁；`wait_bridge_end` 结束时清除该变量；
- 排队超时返回 `@timeout`；队列满返回 `@overflow`；队列不存在、不可用，或
  等待被取消，返回 `@error`。只有“满”才是 `@overflow`，配置错误不该让主叫
  走“坐席全忙”的分支；
- caller 挂断时流程结束，并取消排队；
- `dtmf=true` 时等待期间收到主叫 `DTMF` 事件会取消排队，把按键存入
  `dtmf_variable` 并返回 `@digit`，可再接 `switch` 节点分支（例如按键 1 退队
  转满意度/留言，按键 2 继续等待需要流程自行重新入队）；
- `priority=true` 时该呼叫排在同队列普通呼叫之前，并在多个队列竞争空闲坐席时
  优先获得分配；同优先级仍按到达顺序（重试保留原顺序）。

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

`device`：opencc 呼叫目标分机，等到对方应答才算成功，流程随即结束；流程
`exports` 声明的变量会作为 originate 变量写到目标 leg，dialplan 模式则通过
`uuid_setvar` 写到当前 leg。

| 情况 | 结果 |
|---|---|
| 目标在 `timeout_seconds` 内应答 | 返回 `@success`；无出边时 run 以 `handed_off` 结束，通话桥接给目标 |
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

### subflow / return

`subflow` 调用另一个已发布流程作为可复用子流程。子流程有独立变量作用域，
可用 `inputs` 从父流程传入模板值，结束时通过 `outputs` 把子流程变量映射回父
流程变量；子流程使用 `return` 节点返回调用方。

```json
{
  "id": "call_subflow",
  "runnable": "subflow",
  "arguments": {
    "flow_id": "collect_account",
    "version": 0,
    "inputs": {"caller": "${call.caller_number}"},
    "outputs": {"account": "collected_account"}
  },
  "transitions": [
    {"result": "@success", "next": "next_node"},
    {"result": "@error", "next": "apology"}
  ]
}
```

```json
{
  "id": "return_to_caller",
  "runnable": "return"
}
```

- 子流程内 `hangup` 会结束整通电话；`queue`/`transfer` 无出边交接时整个 run
  以 `handed_off` 结束，不会继续父流程；
- 子流程加载失败、输入模板展开失败、输出变量未设置或类型不匹配时，子流程
  节点返回 `@error`；输出映射会先全部检查再一次性提交，失败不会写入部分父变量；
- 通过 API 创建/校验流程时会检查 `subflow` 引用的脚本和版本是否存在，输出
  变量必须是子流程声明或写入的变量；`inputs` 引用未声明变量给
  `SUBFLOW_INPUT_UNKNOWN` 警告；
- 嵌套深度上限 16（深度检查在加载子流程之前）；父流程和子流程共享一次运行
  100 个节点的步数上限，进入子流程或 fallback 都不会重置计数（因 max_steps
  进入 fallback 时整次运行最多额外获得一次同等预算）；子流程调用栈只在
  Actor 内存中，用于执行期深度/作用域管理，不持久化、不参与恢复；
- 子流程 `version: 0` 在一次通话内固定为首次解析出的具体版本，不会中途跟随
  active 变化；
- 子流程内失败的 fallback/no_route 返回 `@error` 给调用方；
- `return` 只在子流程中有意义，且不允许配置出边；根流程误用 `return` 会按
  `no_route` 处理并挂断，不会把主叫留在 park 状态。

### wait_bridge_end

等待当前桥接结束，返回 `@ended`；超过 `timeout_seconds` 返回 `@timeout`；
主叫挂断直接结束流程。进入节点时会先查询通道当前的 `bridge_uuid` 并确认对端
通道仍然存在；桥接已经结束（包括 FreeSWITCH 残留已销毁对端 UUID 的情况）就
直接返回 `@ended`，不会因为 `CHANNEL_UNBRIDGE` 丢失而等到超时；`CHANNEL_UNBRIDGE`
后的稳定窗口也用同样方式确认桥接是否真的结束。若流程
为该节点配置了 `@released` 出边，节点会设置 `cc_release_supported=true`，坐席
调用释放接口后客户 leg 的下一次拆桥返回 `@released`（而非 `@ended`），用于把
客户送回队列或主菜单；未配置 `@released` 出边时释放接口返回
`RELEASE_UNSUPPORTED`。典型用法是接在 `queue`/`transfer` 的 `@success` 后面，
在坐席或转接对象挂断后继续执行满意度、回主菜单等节点：

```json
{
  "id": "after_bridge",
  "runnable": "wait_bridge_end",
  "arguments": {"timeout_seconds": 3600},
  "transitions": [
    {"result": "@ended", "next": "survey"},
    {"result": "@timeout", "next": "hangup"}
  ]
}
```

桥接是由 `uuid_bridge` 在 opencc 外部建立的，主叫 leg 此时停在 dialplan 的
`park` 上。坐席挂断时如果没有任何保护，`park` 会立即返回，dialplan 结束并
销毁主叫通道，后接的满意度节点就会收到 `No such channel!`。因此：

- `queue`/`transfer` 的 `@success` 直接接 `wait_bridge_end` 时，会在开始
  桥接前设置主叫 leg 的 `park_after_bridge=true`；桥接结束后 FreeSWITCH
  重新 park 主叫，flow 可以继续执行；
- `wait_bridge_end` 在桥接结束时清除该变量，避免影响后续流程；
- 如果 `@success` 没有接 `wait_bridge_end`（直接结束或交接），不会设置该
  变量，主叫仍按原语义随桥接结束；
- `wait_bridge_end` 也兼容从其他路径进入：节点发现仍有桥接时会补设该变量；
- 咨询转接期间客户 leg 会设置 `cc_consult_hold=true`，此时拆桥只进入保持等待，不直接返回
  `@ended`；等待节点会等待客户重新桥接或保持标记解除。咨询完成/取消后桥接关系再次确立时，
  下一次真正拆桥才返回 `@ended`；若保持标记已解除但客户仍无桥接（咨询恢复失败/提前挂断），
  也按 `@ended` 继续流程。`@released` 出边和 `cc_release_requested` 由等待节点消费并清理。

### schedule

```json
{
  "id": "workday_route",
  "runnable": "schedule",
  "arguments": {"calendar": "workday"},
  "transitions": [
    {"result": "@open", "next": "queue_support"},
    {"result": "@closed", "next": "announce_closed"},
    {"result": "@error", "next": "announce_closed"}
  ]
}
```

- `calendar` 引用本 domain 的日历（`GET/POST /api/v1/calendars`）；支持 `${变量}` 模板；
- 日历规则按服务器系统时区求值：`weekly{weekday(1=周一..7=周日),start,end}`（左闭右开，
  `start > end` 跨午夜，`end=24:00` 允许）与 `exceptions`（单日 `date` 或 `start_date/end_date`
  区间，`closed=true` 全天关闭，`closed=false` 且 `ranges` 非空时仅指定时段开放，无 `ranges`
  时回落工作日规则）；禁用日历视为关闭；
- 发布流程时静态日历名不存在返回 `CALENDAR_NOT_FOUND`；运行时日历缺失或求值失败返回 `@error`。

### hangup

`cause` 必须是 FreeSWITCH 定义的 cause 名（`NORMAL_CLEARING`、`USER_BUSY`、
`NO_ANSWER` 等）。挂断命令被 FreeSWITCH 拒绝时最多发 3 次，仍失败则强制关闭
这通电话，由通话管理器完成拆线：主叫不会停在 park 上没有 Actor。

## 运行模型

- 每个运行实例创建一个 `flow_runs` 摘要行并在 channel 上设置 `cc_flow_run_id`；
  节点执行写入 `flow_run_steps`。Actor 在节点边界更新内存中的当前节点并异步
  持久化 `flow_runs` 摘要（status/current_node/结束原因/耗时），同一 run 的摘要
  会合并；步骤事实独立追加，写入失败按退避重试，不阻塞 Actor；
- `flow_runs` 只保留运行摘要：不保存流程变量、`wait_*`/截止时间、子流程帧或
  可恢复检查点；`current_node` 只表示根流程当前节点。运行时子流程调用栈仅存在
  Actor 内存中；
- 每个 Call 一个 Actor，从 `telephony.Manager` 的 `CallEventSink` 接收事件；
- `CHANNEL_PARK` + `cc_flow_id` 启动新 run。Manager 在调用生命周期内记录最近
  一个终态 flow binding 和 flow version；同一通话在 handoff 后重复 park 相同
  binding 不会重启，不同 flow/version marker 会启动新的 run。该去重只在内存，
  不查历史 run，也不作为重启恢复依据；
- 节点通过 `Session` 端口执行播放、收号、挂断和等待事件；每次执行应用前
  `uuid_setvar <leg> cc_flow_exec <token>`，只接受带当前 token 的完成事件；
- `queue`/`transfer`/`wait_bridge_end` 等待状态只存在 Actor 执行流程中，不写
  `flow_runs`；`wait_bridge_end` 监听 `CHANNEL_UNBRIDGE` 并在进入时查询当前桥接；
- 主叫挂断立即结束流程，不再发送挂断命令；即使挂断事件在收件箱满时被
  挤掉，也一样立即结束；
- Actor 收件箱（1024）满时丢弃事件并计数 `ivr_flow_events_dropped_total`。
  事件只是捷径，节点都有自己的看门狗，丢事件不会丢通话；
- 一次执行最多 100 个节点，超过时进入 fallback（reason=`max_steps`），此时
  最多再获得一次同等长度的 fallback 预算；步数计数在整个 run 中单调递增，
  子流程 fallback 不会为外层循环补充预算；
- 结果没有边可走时进入 fallback（reason=`no_route`）；fallback 只进入一次，
  之后再无路可走就挂断；
- 节点执行结果必须属于该 kind 声明的端口（或 input 可接受的值）；违约会记录
  `ivr_flow_contract_violation_total` 并按 `@error` 处理。

## 指标

```text
ivr_flow_node_total{domain,flow_id,flow_version,node_id,runnable,result}
ivr_flow_node_duration_ms_total{domain,flow_id,flow_version,node_id,runnable,result}
ivr_flow_completed_total{domain,flow_id,flow_version,result}
ivr_flow_fallback_total{domain,flow_id,flow_version,reason}
ivr_flow_events_dropped_total{domain}
ivr_flow_hangup_failed_total{domain}
ivr_flow_contract_violation_total{domain,flow_id,node_id,runnable}
ivr_flow_run_store_errors_total{stage}
ivr_flow_run_pending_writes
```

- `ivr_flow_completed_total.result`：`hangup`（流程挂断或主叫已挂断）、
  `handoff`（队列接通或转接成功）、`canceled`（服务关闭）、`no_route`、
  `fallback_failed`、`max_steps`；
- `ivr_flow_fallback_total.reason`：`no_route`、`max_steps`；
- `ivr_flow_node_total.result`：`@` 开头的结果保留原值；主叫输入的值归一为
  `input`，避免按键放大 Prometheus 基数；`flow_run_steps.result` 只对 `input`
  节点的动态值归一为 `input`，`switch` 的固定 case 值仍保留用于审计；收号内容、
  流程变量和导出值都不进入持久化观测记录；
- 耗时是累计毫秒 counter，平均耗时用 `rate(sum)/rate(count)` 计算。

## flow_run_steps

每个节点执行写一行，是流程执行和 CDR 详情共用的唯一节点事实表：

```text
id, run_id, domain, node, call_id, seq, flow_id, flow_version,
node_id, title, runnable, arguments, result, error, started_at, ended_at
```

- `id` 是节点执行 `exec_id`（主键，Writer 重试幂等）；`seq` 是 run 内单调序号；
- `arguments` 是节点配置快照，不是运行时变量值；`input` 节点的动态 `result`
  统一写 `input`，不落库收号结果；`switch` 等节点的固定配置 case 值正常保留；
- `domain` / `call_id` / `node` 索引供 CDR 详情按通话查询；`run_id` / `seq` 索引
  供 `/api/v1/flow-runs/{run_id}` 查询步骤；
- 由 `cdr.FlowWriter` 异步写入并启用磁盘 spool，失败记录跨重启重放；不再写
  `cdr_flows` 表（旧的重复事实表已移除）。

## 表结构

开发库由 `auto_migrate` 创建列和索引。生产库 `auto_migrate=false` 时需要按以下
DDL 建表（开发期允许直接清空重建）：

```sql
CREATE TABLE flow_runs (
  id VARCHAR(36) NOT NULL PRIMARY KEY,
  domain VARCHAR(64) NOT NULL,
  node VARCHAR(64) NOT NULL,
  call_id VARCHAR(64) NOT NULL,
  leg_id VARCHAR(64) NOT NULL,
  flow_id VARCHAR(64) NOT NULL,
  flow_version BIGINT NOT NULL,
  status VARCHAR(32) NOT NULL,
  current_node VARCHAR(64) NOT NULL,
  end_reason VARCHAR(64) NOT NULL DEFAULT '',
  duration_ms BIGINT NOT NULL DEFAULT 0,
  started_at DATETIME(6) NOT NULL,
  updated_at DATETIME(6) NOT NULL,
  ended_at DATETIME(6) NULL,
  KEY idx_flow_runs_domain_started (domain, started_at),
  KEY idx_flow_runs_call (node, call_id),
  KEY idx_flow_runs_domain_flow (domain, flow_id),
  KEY idx_flow_runs_status (status),
  KEY idx_flow_runs_ended_at (ended_at)
);

CREATE TABLE flow_run_steps (
  id VARCHAR(36) NOT NULL PRIMARY KEY,
  run_id VARCHAR(36) NOT NULL,
  domain VARCHAR(64) NOT NULL DEFAULT '',
  node VARCHAR(64) NOT NULL DEFAULT '',
  call_id VARCHAR(64) NOT NULL DEFAULT '',
  seq INT NOT NULL,
  flow_id VARCHAR(64) NOT NULL DEFAULT '',
  flow_version BIGINT NOT NULL DEFAULT 0,
  node_id VARCHAR(64) NOT NULL,
  title VARCHAR(128) NOT NULL,
  runnable VARCHAR(64) NOT NULL,
  arguments TEXT NOT NULL,
  result VARCHAR(128) NOT NULL,
  error VARCHAR(512) NOT NULL,
  started_at DATETIME(6) NOT NULL,
  ended_at DATETIME(6) NOT NULL,
  KEY idx_flow_run_steps_run_seq (run_id, seq),
  KEY idx_flow_run_steps_domain_call (domain, call_id, started_at),
  KEY idx_flow_run_steps_node_call (node, call_id, started_at)
);
```

## 当前限制

- 已有 `expression`、`switch`、`subflow`、`return`、`schedule` 节点；队列等待期间支持
  按 DTMF 退出并走 `@digit` 分支；留言、多级队内菜单、`http` 等运营节点尚未实现；
- flow-runs/flow_run_steps 是观测/审计记录，提供查询和聚合接口，并按
  `cdr.flow_run_retention` 定期清理；FlowRun 不保存流程变量/等待状态/子流程
  调用栈，也不支持恢复或重放执行；进程重启会把遗留活跃 run 标记为
  `interrupted`，不在重启后接管活跃通话媒体（当前部署边界如此）；
- 没有 `http`、`voicemail` 等运营节点；号码名单集合整体进入配置快照，单名单最多 50000 条；
- 流程变量可通过 `exports` 导出到 queue 坐席 leg、device transfer 目标 leg 和
  dialplan 模式的当前 leg；导出变量不会反向读回流程；
- 被打断的应用如果拖过两次等待（各 2 秒）才补出完成事件，这个事件带的是
  下一个应用的 token，会被当成下一个应用的完成事件。实测被打断的 `playback`
  约 20 毫秒补出完成事件，收号在占位按键之后立即补出；
- 按 [节点参数](#节点参数) 写的模板和正则只在 opencc 一侧编译，FreeSWITCH
  用的 PCRE 与 Go 正则在常见写法上一致，但后行断言这类 Go 不支持的语法会被
  拒绝。
