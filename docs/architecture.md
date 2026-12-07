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
| Call 元数据快照 | Call | 读写锁保护只读快照 |
| ESL reader | Node Client | 单读循环 |
| ESL writer | Node Writer Pool | 命令完成后归还 |
| HTTP 请求 | handler | 不直接修改 Call 内部 map |
| 配置 / CDR | MySQL | 后续通过 store 访问 |

原则：**一个可变状态只有一个 goroutine 拥有它。**

Call 状态由 per-leg 状态聚合：

```text
leg: created → ringing → answered → bridged → hangup → destroyed
call: 取所有 leg 的最高状态；primary leg 结束后进入 hangup
```

- 只有 `CHANNEL_CREATE` 可以创建新的 Call；
- 任意 leg 的 `CHANNEL_DESTROY` 只移除该 leg，不直接关闭整个 Call；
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

1. `variable_cc_call_id`
2. `Channel-Call-UUID` / `variable_call_uuid`（注意 B-leg 是独立 UUID）
3. `Unique-ID`
4. B-leg 通过 `variable_originating_leg_uuid` 反查父 Call

事件 header 查找是大小写不敏感的，兼容 `Bridge-A-Unique-ID` 这类 FreeSWITCH
原始 header。

## 失败处理

- ESL reader 断开：进入重连，不立即销毁 Call；
- 命令超时：丢弃并重建 writer 连接；命令 deadline 取调用方 deadline 和
  `freeswitch.command_timeout` 的较小值；
- 只有 `CHANNEL_CREATE` 能创建 Call；迟到事件不会创建僵尸 Call；
- primary leg HANGUP_COMPLETE 后 Call 进入 hangup；所有 leg 结束后关闭，
  30 秒内没有 DESTROY 则兜底关闭；
- 数据库失败：启动失败；后续 CDR writer 会引入重试队列；
- `/fs/xml` 默认关闭，启用时必须配置 provider/来源 CIDR；
- 调试用 `/api/v1/system/esl/api` 默认关闭，仅 `debug.enabled=true` 时注册。

## 后续阶段

- 阶段 2：IVR / ACD / 呼叫控制 API / 最小 `/fs/xml`；
- 阶段 3：CDR 落库与查询；
- 阶段 4：动态配置与完整 directory/dialplan。
