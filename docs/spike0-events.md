# Spike 0：FreeSWITCH 事件语义验证

在 FreeSWITCH 1.10.10（192.168.9.199）上，用 `originate ... loopback/9999 &park()`
进入 `opencc` context，再通过 ESL 执行 `playback` / `play_and_get_digits`，
验证 Flow Engine 需要的事件字段。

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

执行参数示例：

```text
1 1 2 8000 # spec/incoming_welcome.wav silence_stream://250 result [0-9] 5000 ''
```

事件：

```text
PLAYBACK_STOP
  Playback-Status=break
  variable_cc_flow_exec=<token>

CHANNEL_EXECUTE_COMPLETE
  Application=play_and_get_digits
  Application-Response=_none_
  variable_read_result=success
  variable_result=1
  variable_digits_dialed=1
```

结论：按键结果在配置的存储变量（这里是 `variable_result`），不是
`Application-Response`。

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

## 待补充的真机验证

- 真实 SIP 分机上的 playback / DTMF，而不是 loopback；
- 播放中用户挂断；
- 转接/桥接时 A/B leg 的事件顺序；
- ACD 坐席接听/拒绝/超时；
- ESL 断线重连和 FreeSWITCH 重启；
- 50～100 路并发。
