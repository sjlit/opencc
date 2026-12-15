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

每次流程执行创建一个 `flow_runs` 实例，channel 上带 `cc_flow_run_id`；
节点执行追加到 `flow_run_steps`。运行中的通话固定使用启动时解析出的具体版本。

`auto_migrate` 开启时，`store.Migrate` 在还没有 `default` 流程时用
`ivr.DefaultFlow()` 写入 `default/default` v1 并建立 active release。

`/fs/xml` entry dialplan 根据 inbound route 和 flow release 设置具体版本：

```text
cc_flow_id=<route flow_id，fallback default>
cc_flow_version=<具体版本号>
```

`InboundRouteProvider` 按 `domain + destination_number` 查 `inbound_routes`；
没有命中或路由禁用时回退到 `default` flow。route 的 `flow_version=0` 表示跟随
active release，由 `ConfigSnapshot` 在生成 dialplan 时解析成具体版本。route
显式指定版本时固定使用该版本。

`ivr.Manager` 按 `domain + flow_id + 具体 version` 加载、编译并缓存；revision
不可变，缓存不需要手工失效。发布或回滚后，新通话立即使用新指针解析的版本。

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
  编译错误 `UNKNOWN_VARIABLE`；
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

共享的 `default` flow 存放在 `default` domain；修改并发布它会影响所有回退到
默认 flow 的 domain。

## 节点

| 节点 | 结果 | 结束流程 | 说明 |
|---|---|---|---|
| `playback` | `@success` `@timeout` `@error` | | 播放一个声音 |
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
| `wait_bridge_end` | `@ended` `@timeout` | 否 | 等待当前桥接结束 |
| `hangup` | `@hangup` | 是 | 挂断并结束 |

“可以交接通话”的节点（`queue`、`transfer`）成功结果 `@success` 如果有出边就
继续执行；没有出边就以 `handed_off` 结束 run，通话继续由坐席/队列/dialplan
接管。`hangup` 结束通话并直接把 run 记为 `completed`。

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
| `expression` | `expression` | 是 | 无副作用表达式：`and` / `or` / `not`、`== != < <= > >=`、`matches`、`in [..]`，以及 `empty` / `exists` / `len` / `starts_with` / `ends_with` / `contains` |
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

### expression

`expression` 用纯声明式表达式做复合条件判断，不执行任意脚本。表达式里的变量
必须在 flow 中声明或被节点写入，`call.*` 可直接引用；运行期求值失败返回
`@error`。字符串字面量支持 `\n`、`\t`、`\r`、`\\`、`\"`；其他反斜杠转义
（如 `\d`）会保留反斜杠，便于写 `matches` 正则。两个字符串值按原文比较，
只有至少一侧是 number 类型（或数字字面量）时才做数值比较。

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
  执行（典型是接 `wait_bridge_end` 做桥接结束后的满意度）；
- 排队超时返回 `@timeout`；队列满返回 `@overflow`；队列不存在、不可用，或
  等待被取消，返回 `@error`。只有“满”才是 `@overflow`，配置错误不该让主叫
  走“坐席全忙”的分支；
- caller 挂断时流程结束，并取消排队；
- `dtmf=true` 时等待期间收到主叫 `DTMF` 事件会取消排队，把按键存入
  `dtmf_variable` 并返回 `@digit`，可再接 `switch` 节点分支（例如按键 1 退队
  转满意度/留言，按键 2 继续等待需要流程自行重新入队）。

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
- 嵌套深度上限 16（深度检查在加载子流程之前）；父流程和子流程共享一次运行
  100 个节点的步数上限；`flow_runs.frames` 记录调用栈（用于观测，进程重启仍按
  `interrupted` 处理）；
- 子流程 `version: 0` 在一次通话内固定为首次解析出的具体版本，不会中途跟随
  active 变化；
- 子流程内失败的 fallback/no_route 返回 `@error` 给调用方；
- `return` 只在子流程中有意义，且不允许配置出边；根流程误用 `return` 会按
  `no_route` 处理并挂断，不会把主叫留在 park 状态。

### wait_bridge_end

等待当前桥接结束，返回 `@ended`；超过 `timeout_seconds` 返回 `@timeout`；
主叫挂断直接结束流程。典型用法是接在 `queue`/`transfer` 的 `@success` 后面，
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

### hangup

`cause` 必须是 FreeSWITCH 定义的 cause 名（`NORMAL_CLEARING`、`USER_BUSY`、
`NO_ANSWER` 等）。挂断命令被 FreeSWITCH 拒绝时最多发 3 次，仍失败则强制关闭
这通电话，由通话管理器完成拆线：主叫不会停在 park 上没有 Actor。

## 运行模型

- 每个运行实例创建一个 `flow_runs` 行并在 channel 上设置
  `cc_flow_run_id`；节点执行写入 `flow_run_steps`。Actor 在节点边界、进入等待
  和结束时 checkpoint `status/current_node/variables/wait_kind/deadline_at`；
- 每个 Call 一个 Actor，从 `telephony.Manager` 的 `CallEventSink` 接收事件；
- `CHANNEL_PARK` + `cc_flow_id` 启动。带 `cc_flow_run_id` 或同一通话最新 run
  已经是终态（例如 `handed_off`/`completed`）时不会重启；不同 flow marker 是
  新的流程调用；
- 节点通过 `Session` 端口执行播放、收号、挂断和等待事件；每次执行应用前
  `uuid_setvar <leg> cc_flow_exec <token>`，只接受带当前 token 的完成事件；
- `queue`/`transfer` 等待时记录 `wait_kind=queue_wait/connect_wait` 和截止时间；
  `wait_bridge_end` 记录 `wait_kind=bridge_end` 并监听 `CHANNEL_UNBRIDGE`；
- 主叫挂断立即结束流程，不再发送挂断命令；即使挂断事件在收件箱满时被
  挤掉，也一样立即结束；
- Actor 收件箱（1024）满时丢弃事件并计数 `ivr_flow_events_dropped_total`。
  事件只是捷径，节点都有自己的看门狗，丢事件不会丢通话；
- 一次执行最多 100 个节点，超过时进入 fallback（reason=`max_steps`）；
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
  `input`，避免按键放大 Prometheus 基数，原始值仍写 `cdr_flows.result`；
- 耗时是累计毫秒 counter，平均耗时用 `rate(sum)/rate(count)` 计算。

## cdr_flows

每个节点执行写一行：

```text
domain, node, call_id, run_id, exec_id, flow_id, flow_version, flow_node_id, title,
runnable, arguments, result, error, started_epoch, ended_epoch
```

- `arguments` 是节点配置快照，不是运行时变量；
- `flow_id` / `flow_version` 用于按流程聚合；`run_id` 可关联
  `/api/v1/flow-runs/{run_id}`；
- 由 `cdr.FlowWriter` 异步批量写入，不阻塞 Actor；队列满时记录告警并丢弃。

开发库由 `auto_migrate` 创建列和索引。生产库 `auto_migrate=false` 时需要执行
以下 DDL（升级旧库时需在删除 `flows.enabled` 前为现有流程补 `flow_releases`，
或按当前开发约定清空重建）：

```sql
CREATE TABLE flow_releases (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  domain VARCHAR(64) NOT NULL,
  flow_id VARCHAR(64) NOT NULL,
  active_version BIGINT NOT NULL,
  revision BIGINT UNSIGNED NOT NULL,
  updated_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_flow_releases_domain_flow (domain, flow_id)
);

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
  wait_kind VARCHAR(32) NOT NULL DEFAULT '',
  wait_data TEXT NOT NULL,
  deadline_at DATETIME(3) NULL,
  variables TEXT NOT NULL,
  frames TEXT NULL,
  end_reason VARCHAR(64) NOT NULL DEFAULT '',
  duration_ms BIGINT NOT NULL DEFAULT 0,
  started_at DATETIME(3) NOT NULL,
  updated_at DATETIME(3) NOT NULL,
  ended_at DATETIME(3) NULL,
  KEY idx_flow_runs_domain_started (domain, started_at),
  KEY idx_flow_runs_call (node, call_id),
  KEY idx_flow_runs_domain_flow (domain, flow_id),
  KEY idx_flow_runs_status (status),
  KEY idx_flow_runs_ended_at (ended_at)
);

CREATE TABLE flow_run_steps (
  id VARCHAR(36) NOT NULL PRIMARY KEY,
  run_id VARCHAR(36) NOT NULL,
  seq INT NOT NULL,
  node_id VARCHAR(64) NOT NULL,
  title VARCHAR(128) NOT NULL,
  runnable VARCHAR(64) NOT NULL,
  arguments TEXT NOT NULL,
  result VARCHAR(128) NOT NULL,
  error VARCHAR(512) NOT NULL,
  started_at DATETIME(3) NOT NULL,
  ended_at DATETIME(3) NOT NULL,
  KEY idx_flow_run_steps_run_seq (run_id, seq)
);

-- 仅旧库存在 flows.enabled 时执行；全新库不需要。
ALTER TABLE flows DROP COLUMN enabled;

ALTER TABLE cdr_flows
  ADD COLUMN run_id VARCHAR(36) NOT NULL DEFAULT '' AFTER call_id,
  ADD COLUMN flow_id VARCHAR(64) NOT NULL DEFAULT '' AFTER exec_id,
  ADD COLUMN flow_version BIGINT NOT NULL DEFAULT 0 AFTER flow_id;

CREATE INDEX idx_cdr_flows_run_id
  ON cdr_flows (run_id);
CREATE INDEX idx_cdr_flows_domain_flow_started
  ON cdr_flows (domain, flow_id, started_epoch);
```

## 当前限制

- 已有 `expression`、`switch`、`subflow` 和 `return` 节点；队列等待期间支持
  按 DTMF 退出并走 `@digit` 分支；留言、多级队内菜单尚未实现；
- flow-runs/flow_run_steps 已持久化，提供查询和聚合接口，并按
  `cdr.flow_run_retention` 定期清理；进程重启仍会把遗留活跃 run 标记为
  `interrupted`，不在重启后接管活跃通话媒体（当前部署边界如此）；
- 没有 `schedule`、`http`、`voicemail` 等运营节点；
- 流程变量可通过 `exports` 导出到 queue 坐席 leg、device transfer 目标 leg 和
  dialplan 模式的当前 leg；导出变量不会反向读回流程；
- 被打断的应用如果拖过两次等待（各 2 秒）才补出完成事件，这个事件带的是
  下一个应用的 token，会被当成下一个应用的完成事件。实测被打断的 `playback`
  约 20 毫秒补出完成事件，收号在占位按键之后立即补出；
- 按 [节点参数](#节点参数) 写的模板和正则只在 opencc 一侧编译，FreeSWITCH
  用的 PCRE 与 Go 正则在常见写法上一致，但后行断言这类 Go 不支持的语法会被
  拒绝。
