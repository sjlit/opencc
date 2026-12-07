# Architecture

## 目标

opencc 是一个单进程、模块化单体的 CTI 核心服务：

- 连接 FreeSWITCH ESL；
- 维护通话状态；
- 驱动 IVR / ACD；
- 写入 CDR；
- 暴露 HTTP/JSON API；
- 为 FreeSWITCH 提供最小 `/fs/xml` 配置接口。

不使用 aeus、gRPC、protobuf、NATS、Redis（MVP）。

## 进程模型

```text
                  HTTP/JSON
客户端 ─────────────────────────┐
                                ▼
                      ┌──────────────────┐
                      │      opencc      │
                      │                  │
                      │  httpapi         │
                      │  telephony       │
                      │  esl reader      │
                      │  esl writer pool │
                      │  ivr / acd / cdr │
                      │  fsxml           │
                      └───────┬──────────┘
                              │
                ┌─────────────┼─────────────┐
                ▼             ▼             ▼
             MySQL         FreeSWITCH     FreeSWITCH
```

## 状态所有权

| 状态 | 所有者 | 访问方式 |
|---|---|---|
| Call / Leg | Call Actor | 只通过事件/命令消息 |
| Call 元数据快照 | Call | `atomic.Pointer` 发布的不可变快照 |
| ESL reader | Node Client | 单读循环 |
| ESL writer | Node Writer Pool | 命令完成后归还 |
| HTTP 请求 | handler | 只读快照，不修改 Call 内部状态 |
| CDR | cdr.Writer | 非阻塞快照队列 + 批量 upsert |
| 配置 / CDR 存储 | MySQL | 通过 store 访问 |

原则：**一个可变状态只有一个写者。** Call 的内部状态由 actor goroutine 独占；
对外只发布不可变 `CallInfo` 快照，HTTP/CDR 读取快照时不需要加锁。

Call 的身份是 `{node, call_id}`。`cc_call_id` 可能由业务提供，不能假设跨节点唯一；
同一 `call_id` 出现在不同 FreeSWITCH 节点时是两个独立 Call。

Call 状态由 per-leg 状态聚合：

```text
leg: created → ringing → answered → bridged → hangup → destroyed
call: 取所有 leg 的最高状态；primary leg 结束后进入 hangup
```

- 只有 `CHANNEL_CREATE` 可以创建新的 Call；
- 任意 leg 的 `CHANNEL_DESTROY` 只结束该 leg，不直接关闭整个 Call；
- 已结束的 leg 不会从 Call 中删除，会保留到 Call 关闭，供 CDR 读取完整明细；
- primary leg 默认取第一个出现的 leg，也支持 dialplan/originate 设置
  `variable_cc_primary=true` 显式指定；
- primary leg 挂断后 Call 进入 `hangup`，等所有 leg 结束或 30 秒兜底关闭；
- Call 关闭后保留 2 分钟的 closed-call tombstone，迟到事件不会重建 Call。

## 事件流

```text
FreeSWITCH
  │ ESL event plain
  ▼
Reader
  │ parse Event
  ▼
NodeManager (fan-in)
  ▼
telephony.Manager
  │ resolve call_id
  ▼
Call Actor mailbox
  │
  ├─ CHANNEL_CREATE → ringing
  ├─ CHANNEL_ANSWER → answered
  ├─ CHANNEL_BRIDGE → bridged
  ├─ CHANNEL_HANGUP_COMPLETE → hangup
  └─ CHANNEL_DESTROY → close
```

## Call ID

阶段 1 的验证结果（FreeSWITCH 1.10.10）：

- `variable_cc_call_id` 可以显式传播到 A/B leg，推荐作为业务 Call ID；
- B-leg 的 `Channel-Call-UUID` 是它**自己的** UUID，不是父 Call 的 UUID；
  不能只依赖 `Channel-Call-UUID` 合并 A/B leg；
- 已通过 `originate {cc_call_id=test-123,...}` 验证 A/B leg 能归入同一个 Call；
- 入呼 dialplan 应在最早的 dialplan 位置设置 `cc_call_id=${uuid}` 并 `export cc_call_id`；
  如果 CHANNEL_CREATE 事件早于 dialplan，Manager 会先以 A-leg Unique-ID 建立 Call，
  后续事件仍通过 leg mapping 归入同一个 Call。

事件路由优先级：

1. 已建立的 leg → Call 映射（保证 B-leg / bridge 事件归入已有 Call）
2. `variable_cc_call_id`
3. `Channel-Call-UUID` / `variable_call_uuid`（注意 B-leg 是独立 UUID）
4. `Unique-ID`
5. B-leg 通过 `variable_originating_leg_uuid` 反查父 Call

Manager 内部使用 `{node, call_id}` 作为 Call key。`variable_cc_call_id` 由业务
设置，可能在不同节点重复，因此不能只用它作为全局唯一标识。

事件 header 查找是大小写不敏感的，兼容 `Bridge-A-Unique-ID` 这类 FreeSWITCH
原始 header。

## CDR

Call Actor 每次发布快照时通过 `CallSink` 非阻塞投递一份 `CallInfo`。`cdr.Writer`
按 `{node, call_uuid}` 合并同一通话的最新快照，批量 upsert `cdr_calls` 和
`cdr_legs`；写失败时保留未成功的记录并退避重试，不阻塞 Call 关闭。

关闭顺序固定为：

```text
停止事件接入 → 关闭所有 Call Actor → 刷新 CDR → 关闭 MySQL
```

`cdr_calls` / `cdr_legs` 的唯一键包含 `node`，因此不同节点上的同名
`cc_call_id` 不会互相覆盖。进行中的通话在开始/状态更新阶段就会落库，
进程重启后至少保留已写入的部分。

## 失败处理

- ESL reader 断开：进入重连，不立即销毁 Call；
- ESL 心跳超时：主动断开 reader 并重连，避免半开 TCP 连接长期假死；
  `freeswitch.heartbeat_timeout` 控制超时，设为 0 关闭 watchdog；
- 命令超时：丢弃并重建 writer 连接；命令 deadline 取调用方 deadline 和
  `freeswitch.command_timeout` 的较小值；
- 只有 `CHANNEL_CREATE` 能创建 Call；迟到事件不会创建僵尸 Call；
- 周期对账：每 `telephony.reconcile_interval` 查询一次节点上的
  `show channels`，本地存在但远端已不存在的 leg 会被合成 DESTROY；
  查询失败或解析失败时不做任何清理；
- primary leg HANGUP_COMPLETE 后 Call 进入 hangup；所有 leg 结束后关闭，
  `telephony.primary_hangup_grace` 内没有 DESTROY 则兜底关闭；
- 通话超过 `telephony.max_call_duration` 后强制关闭，close reason 为
  `max_lifetime`；
- 数据库失败：启动失败；运行期 CDR 写失败进入内存重试，不阻塞 Call；
  缓冲队列满时记录告警并丢弃新到达的快照；
- `/fs/xml` 默认关闭，启用时必须配置 provider/来源 CIDR；
- 调试用 `/api/v1/system/esl/api` 默认关闭，仅 `debug.enabled=true` 时注册。

## 后续阶段

- 阶段 2：IVR / ACD / 呼叫控制 API / 最小 `/fs/xml`；
- 阶段 3：CDR 落库与查询；
- 阶段 4：动态配置与完整 directory/dialplan。
