# Spike 0：FreeSWITCH 事件语义验证

在 FreeSWITCH 1.10.10（192.168.9.199）上，用 `originate ... loopback/9999 &park()`
进入 `opencc` context，再通过 ESL 执行 `playback` / `play_and_get_digits`，
验证 Flow Engine 需要的事件字段。流程内核重做时用 `originate null/ &park()`
逐项复核，并补测了 `uuid_break`、占位按键、正则和取消通道变量；结论已经
落进 `internal/ivr`，`internal/ivr/harness_test.go` 里的假 FreeSWITCH 按
这里的行为应答。

## 已验证

### 节点执行 token

在发送应用前执行：

```text
uuid_setvar <leg> cc_flow_exec <token>
```

`PLAYBACK_STOP` 和 `CHANNEL_EXECUTE_COMPLETE` 会带回：

```text
variable_cc_flow_exec=<token>
```

因此 Flow Actor 可以按 token 丢弃迟到/重复事件。

### playback

关键事件：

```text
PLAYBACK_STOP
  Unique-ID
  variable_cc_flow_exec
  Playback-Status=done|break
  variable_playback_seconds
  variable_playback_samples

CHANNEL_EXECUTE_COMPLETE
  Application=playback
  Application-Response=FILE PLAYED|PLAYBACK ERROR
```

注意：在 loopback 测试中，实际有播放数据时 `Application-Response` 仍可能是
`PLAYBACK ERROR`。不要只根据这个字段判断成功，至少要结合
`Playback-Status`、`variable_playback_seconds` 或真实 SIP 分机验证。

### play_and_get_digits

位置参数：

```text
<min> <max> <tries> <timeout_ms> <terminator> <prompt> <invalid_sound> <variable> <regexp> <digit_timeout_ms>
```

完成事件：

```text
CHANNEL_EXECUTE_COMPLETE
  Application=play_and_get_digits
  Application-Response=_none_
  variable_read_result=success|failure
  variable_<variable>=<收到的值>            # 仅在正则通过时
  variable_<variable>_invalid=<被拒绝的值>   # 仅在正则不通过时
```

`read_result` 的含义（逐项验证）：

| 情况 | read_result | `<variable>` | `<variable>_invalid` |
|---|---|---|---|
| 收到合法值 | success | 值 | — |
| 值不匹配正则 | success | 空，变量被清除 | 被拒绝的值 |
| 重试后成功 | success | 值 | 仍是上一次被拒绝的值 |
| 超时，一个键都没收到 | failure | 空 | — |
| 收到部分按键后 digit timeout | failure | **部分按键** | — |

结论：

- 按键结果在存储变量里，不在 `Application-Response`；
- 判定顺序必须是：`read_result != success` → 超时；`variable_<variable>` 为空 →
  无效；否则取值；
- 不能用 `<variable>_invalid` 是否存在来判断，它不会被后续的成功清除；
- `read_result=failure` 时变量里可能是部分按键，不能当作输入。

正则**不是整串匹配**：FreeSWITCH 只在值里搜索。默认 `\d+` 下输入 `1*`，
`variable_result=1*`。把正则包成 `^(?:...)$` 之后，真机上 `1*` 被拒绝、`12`
通过、`12345` 不通过 `^(?:\d{4})$`。当前引擎不再把流程正则交给 FreeSWITCH，
而是传宽松按键正则并自己校验/重试，这样看门狗注入的占位按键不会被严格正则
拒绝。

### uuid_break 能打断什么

| 正在执行的应用 | `uuid_break <leg> all` 的效果 |
|---|---|
| `playback` | 立即停止：先收到 `PLAYBACK_STOP`（`Playback-Status=break`），约 20ms 后收到 `CHANNEL_EXECUTE_COMPLETE`。被打破时 `Application-Response` 仍然是 `FILE PLAYED` |
| `play_and_get_digits` | 只停提示音，**不结束等按键**，5 秒内没有完成事件 |

要结束等按键，在 `uuid_break` 之后注入占位按键：

```text
uuid_recv_dtmf <leg> <min 个 0><终止键>
```

真机测量（`min=2 max=4 timeout_ms=5000 terminator=#`，提示音 5.5 秒，2 秒时打断）：

| 注入 | 完成事件 | read_result |
|---|---|---|
| 不注入 | 打断后约 5 秒 | `failure` |
| `00`，只凑够 min | 打断后约 4.9 秒 | `timeout`，值 `00` |
| `0000`，凑满 max | 立即 | `success` |
| `00#`，min 加终止键 | 立即 | `success` |

配置了终止键时，凑够 min **不会**结束收号：FreeSWITCH 继续等终止键、凑满 max
或超时。只注入 min 个占位按键的打断不及时，完成事件会拖到 `timeout_ms` 之后，
落在下一个应用运行期间。所以引擎注入的占位按键以终止键结尾。

引擎先记下这次执行，消费掉这个完成事件之后才返回 `@timeout`，占位按键不会
进入流程变量。完成事件没到时，下一个应用启动前会重新发一遍打断。

### 同一个通道上先后执行的应用

应用 A 还在运行时对同一通道执行应用 B：两个应用并发运行。A 迟到的
`CHANNEL_EXECUTE_COMPLETE` 带的是**发出事件时**通道变量 `cc_flow_exec` 的值，
也就是 B 的 token，会被当成 B 的完成事件。

所以下一个应用启动之前必须先了结上一个：

1. 打断之后带着旧 token 等完成事件，最多 2 秒；
2. 没等到就记为未了结，下一个应用启动前再打断一次、再等 2 秒；
3. 实测被打断的 `playback` 约 20ms 就补出完成事件，要拖过 4 秒才会撞上这个竞争。

### 取消通道变量

| 命令 | 结果 |
|---|---|
| `uuid_setvar <leg> name _undef_` | 存入字面量 `_undef_` |
| `uuid_setvar <leg> name ""` | 存入字面量 `""` |
| `uuid_setvar <leg> name`（不带值） | 取消变量，`uuid_getvar` 返回 `_undef_` |

### DTMF

通过：

```text
uuid_recv_dtmf <leg> 1
```

收到：

```text
DTMF
  DTMF-Digit=1
  Unique-ID=<leg>
```

DTMF 事件先于 `CHANNEL_EXECUTE_COMPLETE` 到达。Flow Actor 必须能同时处理
DTMF 和 execute complete，不能假设只有一个终止事件。

### answer + park

`opencc` entry dialplan 执行 `answer` 后 `park`，可收到：

```text
CHANNEL_ANSWER
CHANNEL_PARK
CHANNEL_UNPARK
CHANNEL_EXECUTE_COMPLETE (Application=park)
```

`cc_call_id` 使用 `${call_uuid}` 设置成功；不要使用裸
`<action application="export" data="cc_call_id"/>`，实测会把它置为 `UNDEF`。

### 挂断

`uuid_kill` 后事件顺序（本次测试）：

```text
CHANNEL_UNPARK
CHANNEL_EXECUTE_COMPLETE (park)
CHANNEL_HANGUP_COMPLETE
CHANNEL_DESTROY
```

Flow Actor 收到 hangup 后必须取消当前节点超时、停止发命令，并忽略后续迟到事件。

## 流程引擎的真机验证

以下各项由引擎本身在 FreeSWITCH 1.10.10 上跑通（pjsua 真实 SIP，或
`POST /api/v1/calls` 发起的 loopback 通话），不是裸 ESL 脚本：

| 场景 | 结果 |
|---|---|
| `playback` 看门狗 2 秒打断 5.5 秒的提示音，下一段 3.7 秒的提示音 | 第一个节点 2 秒返回 `@timeout`，第二个节点 4 秒、`@success` |
| `input` 按 `1`、按 `2`、不输入、每次都按 `0` | 依次为按键结果、`@success`、`@timeout`、`@invalid` |
| `input` 看门狗 2 秒打断，随后播放提示音 | 收号节点 2 秒返回 `@timeout`，占位按键没有进入变量，下一段提示音 4 秒播完 |
| `transfer` 到未注册分机 | `@no_answer`，播放致歉音后挂断 |
| `transfer` 到已注册的 pjsua 并被接听 | `@success`，两路桥接，流程交接 |
| `transfer` 到会 park 的 dialplan 扩展 | 日志只有一条 `flow started` |
| `condition`、`assignment`、模板 | 结果与定义一致 |
| SIPp 50 路并发信令 | 50 成功、0 失败 |
| SIPp 呼入排队，50 坐席、100 路主叫 | 100 条 `queue=@success`，100 条 answered，结束后通道数为 0 |

## 待补充的真机验证

- 播放中用户挂断时的事件顺序；
- 转接/桥接时 A/B leg 事件的完整顺序（阶段 B 的前置）；
- ESL 断线重连和 FreeSWITCH 重启期间的流程。
