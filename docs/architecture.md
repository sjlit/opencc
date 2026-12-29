# Architecture

> **v2 note:** the runtime model now uses User + Device. Read `extension` as
> `device.number`, `agent` as the read-only ACD view of a user, and
> `cc_call_id`/`cc_device_number` as the old ESL names (`cc_call_id` and
> `cc_device_number` are current). See `docs/glossary.md` and
> `docs/migration-user-device.md`. Some historical sections below are retained
> for the Call/CDR design; field names may lag.
>
> **Deployment boundaries:** production support is defined by
> `docs/deployment-boundaries.md`. In short: one opencc + one FreeSWITCH node
> is the supported production shape, restarts happen in a maintenance window,
> ESL reconnect only does existence reconciliation, and multi-node media is a
> future Kamailio-fronted design.

## 目标

opencc 是一个单进程、模块化单体的 CTI 核心服务：

- 连接 FreeSWITCH ESL；
- 维护通话状态；
- 驱动 IVR / ACD；
- 写入 CDR；
- 暴露 HTTP/JSON API；
- 为 FreeSWITCH 提供最小 `/fs/xml` 配置接口。

不使用 aeus、gRPC、protobuf、NATS。默认单进程使用内存状态；共享 SIP 注册状态提供 memory/Redis 两套后端（`state.backend`）。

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
             Database      FreeSWITCH     FreeSWITCH
```

## 状态所有权

| 状态 | 所有者 | 访问方式 |
|---|---|---|
| Call / Leg | Runtime Manager | 单状态锁内原子提交，对外发布不可变快照 |
| Call 元数据快照 | Call | `atomic.Pointer` 发布的不可变快照 |
| ESL reader | Node Client | 单读循环 |
| ESL writer | Node Writer Pool | 命令完成后归还 |
| HTTP 请求 | handler | 只读快照，不修改 Call 内部状态 |
| 设备/坐席运行时（含分机 ↔ 活跃 Call、SIP 注册） | Runtime Manager | 与 Call/Leg 在同一状态事务内更新占用、预留、坐席状态、assignment 和统计 |
| CDR | cdr.Writer | 非阻塞快照队列 + 批量 upsert |
| 配置 / CDR 存储 | MySQL / PostgreSQL | 通过 GORM store 访问 |

原则：**一个可变状态只有一个写者。** Call 的内部状态由 actor goroutine 独占；
对外只发布不可变 `CallInfo` 快照，HTTP/CDR 读取快照时不需要加锁。

Call 的身份是 `{node, call_uuid}`。`cc_call_id` 是业务字段；内部 CallUUID
由 opencc 生成或取入口 A-leg UUID，不再直接使用业务 ID 作为主键。

`cc_call_id` 在入口 dialplan / originate 中注入，并导出给 B-leg。如果
`CHANNEL_CREATE` 早于 dialplan，Manager 会先以 A-leg Unique-ID 建立 Call，
后续事件仍通过 leg mapping 归入同一个 Call。

## Domain / Node

domain 是业务隔离边界，node 是 FreeSWITCH 运行实例。两者不是一一对应：

- 配置上一个 domain 可以跨多个 node，但当前生产边界是单 node；多 node 直连
  仅用于开发/测试，ACD、监控、转接不承诺跨节点；
- 一个 node 可以服务多个 domain；
- 分机身份是 `{domain, extension}`；
- 一个 Call 只属于一个 node，但同一节点上的 leg 可以属于不同 domain；
- 跨 domain 转接只支持同一 node；跨 node 转接暂不支持。
- `domains` 是数据库实体表；`users`、`devices`、`queues`、`trunks`、
  `inbound_routes`、`outbound_routes`、`flows`、`flow_releases` 通过外键引用它；
  `users.(domain, primary_device_number)` 指向 `devices.(domain, number)`，
  `queue_members.(domain, queue_id/user_id)` 保证成员与队列同域；
  `inbound_routes.(domain, flow_id)` 指向当前 domain 的 `flow_releases`，
  非空 `(domain, flow_id, flow_version)` 指向 `flows` 的具体版本。
- `username` 全局唯一，登录不携带 domain；账号创建后 `domain`/`username` 不可改。

配置：

```yaml
telephony:
  default_domain: a.example.com
  domains:
    - name: a.example.com
      nodes: [fs1, fs2]
    - name: b.example.com
      nodes: [fs2]
```

`telephony.domains` 为空时是单 domain 模式，所有 node 都可用。配置了
domains 后，未知 domain 或 domain 不在目标 node 上会拒绝，不会回退到
“第一个已连接节点”。

Call 状态由 per-leg 状态聚合：

```text
leg: new → ringing → answered → bridged → ended
call: 取所有 leg 的最高状态；primary leg 结束后进入 ending
```

- 只有 `CHANNEL_CREATE` 可以创建新的 Call；
- 任意 leg 的 `CHANNEL_DESTROY` 只结束该 leg，不直接关闭整个 Call；
- 已结束的 leg 不会从 Call 中删除，会保留到 Call 关闭，供 CDR 读取完整明细；
- primary leg 默认取第一个出现的 leg，也支持 dialplan/originate 设置
  `variable_cc_primary_leg_leg=true` 显式指定；
- primary leg 挂断后 Call 进入 `ending`，等所有 leg 结束或 30 秒兜底关闭；
  兜底关闭会把残留 leg 标记为 `ended`/`force_close`，并异步挂断远端 channel；
- Call 进入 `ended` 后保留 2 分钟的 tombstone，迟到事件不会重建 Call；
- `held` / `muted` 是 leg 的布尔属性，不参与 Call/Leg 生命周期状态；Hold 不随
  unbridge 自动清除（它属于被 hold 的 leg 本身），需要对该 leg 显式 unhold 或等该
  leg 结束；分机级 unhold 只作用于当前 bridge peer，peer 变化后使用 Call leg 接口
  清理旧 leg；
- Runtime 根据 `CHANNEL_BRIDGE` / `CHANNEL_UNBRIDGE` 的 A/B leg 维护成对桥接关系
  （`LegInfo.BridgedToLegID`），leg 结束、unbridge 和 Call 关闭时双向清理；只有
  明确成对关系的 leg 才互为 bridge peer，`CHANNEL_BRIDGE` 缺少任一侧 ID 时不猜测；
- FreeSWITCH 的 `CHANNEL_HOLD` 事件在 hold 和 unhold 时都可能触发，不能可靠区分，
  因此不使用真实事件；控制命令成功后通过 Runtime 状态锁更新 leg 的
  `Held` / `Muted` 状态，命令失败不改变状态；
- `Call.close()` 会把仍未结束的 leg 标记为 `ended`，设置 `force_close`，并补齐
  `hangup_at`/`destroyed_at`；`Manager` 随后异步挂断对应 FreeSWITCH channel，
  避免本地状态结束但远端通道残留。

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
Runtime Manager（单状态锁）
  │
  ├─ CHANNEL_CREATE → ringing
  ├─ CHANNEL_ANSWER → answered
  ├─ CHANNEL_BRIDGE → bridged
  ├─ CHANNEL_HANGUP_COMPLETE → ending
  └─ CHANNEL_DESTROY → leg ended; Call ended when all legs end or forced close
```

## 共享状态目录

各状态 projector 在推送 WebSocket 的同时，可把状态变更写入 `internal/directory` 的
`DirectoryStore`（`state.backend=memory|redis`）：

- `call.state.changed`、`monitor.state.changed`、`queue.waiting.changed` 按
  `(kind, domain, key)` 保存不可变快照；
- 本地 agent 目录由 `LocalAgentDirectoryProjector` 发布，只写本实例有运行时
  状态的坐席，不会用全库用户默认值覆盖其他实例的坐席；
- `DirectoryProjector` 实现 `events.StateSink`，只合批入队，由后台 goroutine
  写存储，失败时保留最新待写变更并退避重试，不阻塞 Runtime/projector；
- 该目录目前用于跨实例查询和后续路由基础，运行时 Call/ACD 执行状态仍由节点
  owner 进程持有。

### 节点租约与所有权

`state.ownership` 为每台 FreeSWITCH 节点选出唯一 owner：

- `state.instance_id` 标识实例（留空自动生成，可用 `OPENCC_INSTANCE_ID` 覆盖）；
- 租约默认 TTL 15s、续租间隔 5s，由 `state.node_lease_ttl` /
  `state.node_lease_renew_interval` 配置；
- Redis 后端用每节点 owner key + 单调递增 epoch 实现原子抢占/续租/释放，旧
  epoch 无法续租或释放新 owner 的租约；
- `NodeLeaseManager` 驱动租约生命周期，所有权变化回调会更新
  `telephony.Manager` 和 `nodeRecovery`：
  - 非 owner 实例不处理该节点的 ESL 事件；
  - 非 owner 不执行节点 recovery，也不会挂断该节点通道；
  - 非 owner 节点状态为 `unowned`，不阻塞本实例 `/readyz`；
  - 获得租约后节点进入 normal recovery 再开放，丢失租约时立即停止事件处理和清理；
- 命令转发、跨实例 API 路由和监控故障清理仍是后续阶段。

## 实时事件推送

`internal/events` 定义事件信封、payload、过滤器、状态批次契约和离散事件
`Publisher` 接口。push Hub 直接持有按 `(domain, eventType)` 分组的版本化状态集合；
状态 owner 在真正发生变化时主动推送批次，不再通过轮询 watcher 或会静默丢弃事件的
中间队列生成状态。

数据流：

```text
CallSink ─────────► CallStateProjector ────────┐
Runtime/用户目录 ──► AgentStateProjector ─────┤
ACD 等待队列 ──► QueueWaitingProjector ───────┤──► push.Hub (ApplyState)
MonitorManager ──► MonitorStateProjector ─────┘          │
                                                         ▼
                                         版本化集合 + 过滤/节流/快照
                                                         │
                                                         ▼
                                        WebSocket (coder/websocket)

ACD offer 成功 ──► CallAssignedSink ──┐
CallInfo 快照 ──► CallEventSink ──────┴──► Hub.Publish (call.* 离散事件)
```

- 状态 owner 显式通知：Call 状态来自 `CallSink`；设备/坐席状态来自 runtime
  Manager/DeviceAPI 的变更通知，用户目录变化由 HTTP 用户管理通知；ACD actor 在
  waiting 变化点通知；MonitorManager 在状态迁移点通知。Agent 的 wrap-up 到期等
  时间派生状态由最近 deadline 的 timer 触发刷新，不轮询全部实体。
- Hub 的 `ApplyState` 将一个批次的变更原子地应用到集合，批次只推进一次
  revision，并对每个匹配订阅只发一帧 delta；订阅快照与 revision 在同一把锁内
  获取。过滤按变更前后状态判断成员关系，状态从“匹配”变为“不匹配”时会发送
  remove。
- HTTP 端点：`POST /api/v1/events/tickets` 用 Bearer JWT 换取 30 秒一次性 ticket；
  `GET /api/v1/events/ws?ticket=...` 升级 WebSocket。订阅按角色授权：admin/
  supervisor 可订阅全部状态和 call.*；agent 只能订阅自己或绑定设备范围内的
  `device.state.changed`。连接绑定 auth session，logout、禁用、角色变更、改密或
  周期 session 校验失败时会关闭连接。
- 事件无持久化、无回放；慢客户端（每连接 256 帧有界队列溢出）直接断开，不阻塞
  Runtime/ACD Actor。断线或服务重启后客户端重新订阅并获取快照；快照到达前前端
  不把上一次连接的集合当作 live 数据。
- 推送模块是单实例内存实现，不改变 `docs/deployment-boundaries.md` 的单 opencc
  部署边界；多实例共享推送状态不在当前支持范围内。

## Call ID

阶段 1 的验证结果（FreeSWITCH 1.10.10）：

- `variable_cc_call_id` 是 opencc 内部 Call 主键，入口 dialplan / originate
  设置并导出；业务上的 `cc_call_id` 不再作为主键；
- B-leg 的 `Channel-Call-UUID` 是它**自己的** UUID，不是父 Call 的 UUID；
  不能只依赖 `Channel-Call-UUID` 合并 A/B leg；
- 入呼 dialplan 应在最早的 dialplan 位置设置 `cc_call_id=${call_uuid}`；
  需要传给 B-leg 时使用 `export_vars=cc_call_id,cc_domain` 或显式赋值导出；
  如果 CHANNEL_CREATE 事件早于 dialplan，Manager 会先以 A-leg Unique-ID 建立 Call，
  后续事件仍通过 leg mapping 归入同一个 Call。
- `variable_cc_domain` 记录业务 domain，入口和 originate 都必须设置，并导出给 B-leg。

事件路由优先级：

1. 已建立的 leg → Call 映射（保证 B-leg / bridge 事件归入已有 Call）
2. `variable_cc_call_id`
3. `variable_cc_call_id`
4. `Channel-Call-UUID` / `variable_call_uuid`（注意 B-leg 是独立 UUID）
5. `Unique-ID`
6. B-leg 通过 `variable_originating_leg_uuid` 反查父 Call

Manager 内部使用 `{node, call_uuid}` 作为 Call key，leg 映射使用
`{node, leg_uuid}`。`cc_call_id` 只保留为业务字段。

事件 header 查找是大小写不敏感的，兼容 `Bridge-A-Unique-ID` 这类 FreeSWITCH
原始 header。

`CHANNEL_BRIDGE` 事件只把触发 leg 的 `cc_device_number` / `cc_leg_role` /
`cc_domain` 应用到该 leg；对端 leg 必须等自己的事件再填充元数据，避免把主叫
分机信息复制到被叫 leg。

## 分机控制

业务控制以 `{domain, extension}` 为主键，Call ID 只作为响应和日志字段。约束是：
**同一个 domain 内的分机同一时间最多一个活跃 Call**，振铃、通话、保持都算 busy。
同一分机号可以在不同 domain 下同时存在。

- `sofia::register` / `sofia::unregister` / `sofia::expire` 在 `Manager` 里先于
  call-id 路由处理，写入 Runtime 状态；分机查询接口返回 `registration`
  快照，过期注册由周期 sweep 清理；
- 注册状态通过 `RegistrationStore` 抽象：默认 `MemoryRegistrationStore`；
  `state.backend=redis` 时使用 `RedisRegistrationStore` 跨实例共享，记录带
  `source`（`fs`/`edge`）、`scope`、`node` 和 SIP 事件身份字段，旧事件不会
  覆盖较新的注册/注销；
- ESL 重连后 `App` 会重新执行一次该节点的 `show registrations as json`，补齐
  丢失的注册并按查询结果清理陈旧条目；查询失败时不做任何清理，按
  1s→30s 退避重试，查询期间新到的注册/注销事件也不会被旧查询数据覆盖；
  重连通知按节点合并，避免抖动节点挤掉其他节点的对账事件；
- `LegInfo.Extension` / `LegInfo.Role` / `LegInfo.Domain` 来自
  `variable_cc_device_number` / `variable_cc_leg_role` / `variable_cc_domain`；
- Call 级 `direction` 优先取 `variable_cc_direction`（opencc 入口 dialplan 设
  `inbound`、外呼 dialplan 设 `outbound`），缺省才回退 FreeSWITCH 的
  `Call-Direction`；leg 级方向仍保留 FreeSWITCH 原始方向；
- 动态 directory 为 devices 注入 `cc_device_number`，remote-register trunk
  不注入，避免把网关当成受管分机；
- Runtime 保存 `{domain, extension} -> {call_key, leg_ids, anchor_leg_id}`，
  由 Manager 在 `CHANNEL_CREATE/ANSWER/BRIDGE/HANGUP/DESTROY` 时更新；leg
  映射使用 `{node, leg_uuid}`，避免不同节点的同名 UUID 冲突；
- `Call` 关闭时按 `CallKey` 兜底释放所有分机绑定；
- 控制命令先按 `{domain, extension}` 解析到 `{call_key, leg_id}`，再复用底层 ESL 命令；
- 同一个 Call 的 API 控制命令统一通过 `Call.Command` 串行化；入口内部获取命令锁、
  重新读取 snapshot 后才执行回调，避免并发 transfer/hangup 交错；事件驱动的
  `uuid_bridge` 和监控命令不持有该锁，避免阻塞 Call actor，失败由事件/快照
  状态兜底；
- `hangup` 默认挂断整个 Call；分机级 `hold/unhold` 操作分机活跃 leg 的 bridge
  peer（无 peer 返回 `CALL_NOT_BRIDGED`），`mute/unmute` 操作分机自己的 leg；
  Call 级 hold/unhold/mute/unmute 必须显式指定 `leg_id`，不再按 primary/alternate
  猜测；
- 设备状态由 Runtime 在同一状态锁下计算：`active_leg` 由绑定 leg 集合与 Call 快照
  的确定性规则得到；设备 `held` 表示活跃 leg 自身被 hold 或其 bridge peer 被 hold；
- 新呼叫/ACD 分配前用 `TryReserve(domain, extension, callID, node)` 原子占用分机，
  `CHANNEL_CREATE` 后由 `Bind` 替换 reservation；命令失败时释放，未建立呼叫的
  reservation 60 秒过期；
- reservation 绑定了目标 node，CHANNEL_CREATE 出现在其他 node 时拒绝；
- `transfer` 的 `target_domain` 默认当前 domain；跨 domain 返回
  `CROSS_DOMAIN_FORBIDDEN`，目标 domain 不在当前 Call 的 node 上时返回
  `CROSS_NODE_TRANSFER_UNSUPPORTED`；
- `transfer_mode` 必填：`device` 由 `ConnectManager` originate 目标分机并
  `uuid_bridge`（有 bridge peer 时以 peer 为 anchor、以 source leg 为 replace；
  无 peer 时以 source leg 为 anchor），不依赖 `default` context、`router.lua`
  或其他外部 dialplan；`dialplan` 对显式 `source_leg_id`（分机接口取设备活跃 leg
  的 peer，无 peer 时取活跃 leg）执行 `uuid_transfer`；
- Call 级转接必须显式传 `source_leg_id`：`device` 模式以该 leg 为被替换侧，
  `dialplan` 模式精确对该 leg 执行 `uuid_transfer`，不再支持 `leg_preference=a/b/both`。

## 分机 Connect

`internal/telephony/connect.go` 负责 opencc 自己的 originate + bridge：

```text
分机转接 / ACD 分配
  └─ ConnectManager
       ├─ TryReserveExtension
       ├─ originate user/<ext>@<domain> &park()
       ├─ 等待目标 CHANNEL_ANSWER
       ├─ uuid_bridge <source> <target>
       ├─ CHANNEL_BRIDGE 确认
       └─ 超时/挂断释放 reservation 并挂断目标 leg
```

目标 leg 注入 `cc_call_id`、`cc_call_id`、`cc_domain`、`cc_device_number`、
`cc_connect_id`。`ConnectManager`、`ivr.Manager` 和 ACD Manager 都作为
`CallEventSink` 挂在 `telephony.Manager` 上；事件按注册顺序分发，sink 内部
必须非阻塞。

## telephony 包结构

`internal/telephony` 现在是稳定的 facade，根包只保留 type/error/function 别名，
实际实现位于子包：

- `internal/telephony/types`：`CallKey` / `CallInfo` / `LegInfo` / 状态、公共错误
  和 SIP 校验规则；
- `internal/telephony/domain`：`DomainRouter`、domain 归一化和事件 domain 解析；
- `internal/telephony/runtime`：`Manager` 单状态所有者，统一持有 Call/Leg、设备绑定/预留、坐席状态、assignment 和 SIP 注册；
- `internal/telephony/registry`：Runtime 内部使用的设备/坐席状态实现，不再对外暴露写入口；
- `internal/telephony/control`：`Service`、`ExtensionService`、`ConnectManager`；
- `internal/telephony/monitor`：监控会话、DTMF 模式和 supervisor 生命周期；
- `internal/telephony/recording`：坐席 bridge 录音、`uuid_record` 生命周期和
  recording id 回写；
- `internal/telephony/media`：队列 MOH/TTS 的 ESL 命令封装。

依赖方向固定为 `facade -> call/control/monitor/recording -> types/registry/domain -> esl`，
子包之间没有反向依赖。外部包（`acd`、`ivr`、`httpapi`、`app`）仍然只导入
`internal/telephony`，不需要跟随内部拆分调整 import。

## ACD

设备运行时状态只有一个 owner：`telephony.Manager` 的 Runtime 状态（内部使用 registry 状态实现）。ACD 不再保存第二份坐席状态：

- Runtime 同时维护呼叫占用/预留、坐席登录/暂停、当前队列分配、
  话后处理截止时间和坐席统计；
- 呼叫状态由 telephony 事件路径写入，ACD 只读；
- 坐席登录/暂停由 telephony 的坐席接口写入，呼叫路径只读；
- `TryAcquireForACD` 在一次加锁中同时检查 `agent=available`、无呼叫占用、
  无话后、无冷却，并写入 reservation + assignment；
- `ConnectManager` 接受 `PreReserved`，不再对同一个分机做第二次预留；
- 分配后由 `ConnectManager` originate + `uuid_bridge`，成功回调 ACD；
- 无应答/忙/超时释放 assignment 并设置冷却；caller 挂断/取消时释放 assignment；
- `CallClosed` 时由 registry 计算话后处理截止时间和通话统计；
- ACD 核心是单一 actor goroutine 独占全部队列/waiter 状态（无锁）：调用方通过
  无界信箱投递消息（请求-应答），全局事件循环的 sink 只投递不处理；
  `Connect` 在固定 offer 工作池中执行，媒体命令在按 CallKey 哈希的媒体池中
  执行（同一 call 保序、不同 call 并行）；flow `OnDone` 回调与队列 attempt
  sink 在 actor 外的独立执行器中运行，回调阻塞或 panic 不会卡住调度；
- waiter 收尾只有一个入口 `finish`：先记录结果（`answered`/`abandoned`/
  `canceled`/`timeout`/`unavailable`/`node_restart`/`overflow`），等停媒体
  （`uuid_break`）结果确认后才回调 flow。offer 失败按归因计账：坐席未接记
  missed 并冷却一个 `retry_delay`，主叫离开不罚，等待到期/flow 结束/平台
  故障只冷却不计 missed；`longest_idle_agent` 按坐席 `idleSince`（可再次
  接单时刻）排序，`round_robin` 游标索引固定成员表；`fewest_calls` 按进程内
  `stats.answered` 升序、`least_talk_time` 按 `stats.talk_seconds` 升序、
  `random` 在最低 penalty 组内随机，三者平局依次以 `idleSince`、成员顺序兜底；
  `AvailableIdle` 同时返回坐席 `idleSince/answered/talk_seconds`；
- 每个队列内部按优先级（`priority=true` 在前）再按全局到达序号排序；并发 offer
  失败重排时保留原优先级和到达序号，不会因为重试而插队。多个队列共享空闲坐席
  时按各队首 caller 的 `(priority, 全局到达序号)` 仲裁：高优先级且最早等待的
  可服务队首先分配，避免 map 遍历顺序决定归属；
- 队列定义和成员存数据库 `queues`/`queue_members`，按 `{domain, name}` 严格隔离，
  成员关系有同域复合外键并在删除用户时级联清理；
  flow 节点只引用队列名，修改成员不需要改 flow；ACD 内存中的定义是调度依据，
  但只由 ConfigController 通过 `ReloadAll` 用完整队列集合和快照代次替换
  （旧视图不会复活已删队列），`Enqueue` 不读库；等待中的 caller 保留原 deadline；
  队列删除/禁用会释放等待者并记 `unavailable`，flow 走 `@error`（只有队列满才是 `@overflow`）；
- `GET /api/v1/queues/{name}/state` 返回实时快照：waiting、最长
  等待、assigned、坐席状态计数和 offered/answered/abandoned/timeout/overflow/unavailable
  计数；计数是进程内累计，重启后归零；
- 等待音乐已接入：默认 `local_stream://default`，每队列可配 `moh`，`none` 关闭；
- TTS 排位播报已接入：`announce_interval`、`tts_engine/tts_voice`、
  `announce_template`；播报前暂停 MOH，播报结束（`PLAYBACK_STOP` 或时长兜底）恢复；统计中
  `abandoned` 只表示 caller 挂断或呼叫结束，flow 取消/平台关闭计入 `canceled`；
- 坐席应答/取消时会取消 TTS 定时器并发送无条件停止媒体命令，避免 TTS 进入 bridge；
- 当前按单 FS/数据库 directory 设计，坐席 endpoint 为 `user/<ext>@<domain>`；
  设备注册在 Kamailio 时的 endpoint 路由后续扩展；多节点不属于当前生产边界
  （见 `docs/deployment-boundaries.md`）；
- 队列实时统计已接入（waiting/assigned/坐席计数和 offered/answered/abandoned/canceled/timeout/overflow/unavailable/node_restart）；阶段 4 起基于 CDR 与 `agent_state_intervals` 提供实时聚合报表（话务/队列/坐席）；队列/坐席运行态仍在单进程内，仅 SIP 注册状态支持可选 Redis 共享；
- 策略统计（answered/talk_seconds）是进程内累计，重启归零；需要长期口径时以 CDR/报表为准。

坐席状态与呼叫状态是正交的：`internal/telephony/devices.go` 里
`AgentState` 只表达 `logged_out/available/paused`，`wrap_up` 由
`WrapUpUntil` 派生；对外查询可以同时看到 `state`（呼叫状态）和
`agent.state`（坐席状态），不要把它们压成一个枚举。

`devices` 表只保存设备配置（domain、extension、display_name、enabled 等），
不再保存运行时 `status`；运行时状态只存在 Runtime Manager。如果以后需要
重启恢复坐席登录状态，应新增 session/audit 表，并以 registry 为实时权威，
不能反过来让 DB 状态参与路由。

## 咨询转接与释放坐席

- `ConnectManager` 支持 `ConnectRequest.TargetLegID`：目标 leg 已存在时跳过设备预留和
  originate，直接把 `SourceLegID` 与既有 leg 桥接，复用桥接确认/重试和 `ReleaseLegID`
  释放逻辑；失败清理不释放或挂断外部既有 leg；
- `ConsultManager`（`internal/telephony/control/consult.go`）实现 `CallEventSink`，
  每次 Call 最多一个咨询会话，状态为 `ringing/talking/completing/canceling`；
- 开始咨询：在客户 leg 设置 `cc_consult_hold=true` 后用 Connect 呼起目标，目标应答并
  确认桥接后向客户 leg 播放默认 `local_stream://default` 等待音乐；`wait_bridge_end`
  在 `cc_consult_hold=true` 时忽略拆桥，避免把咨询保持误判为通话结束；
- 完成咨询：停止音乐，以 `TargetLegID` 将客户↔目标纯桥接并释放坐席 leg，确认后清除
  `cc_consult_hold`；取消：目标未应答时取消 pending connect 并清空保持标记，已应答时
  客户↔坐席重桥并释放目标 leg；取消与目标桥接确认竞态时，以取消意图恢复客户↔坐席并释放目标；
  纯桥接缺少 `CHANNEL_BRIDGE` 确认时由 `answerBridgeTimeout` 兜底清理；
- 事件兜底：客户挂断取消咨询并挂断目标；坐席挂断时目标已应答则自动完成，否则取消；
  目标挂断时自动取消并恢复客户↔坐席；客户处于保持后若恢复失败/保持解除且无桥接，
  `wait_bridge_end` 按 `@ended` 继续流程；`ReleaseDevice` 挂断失败时回滚释放计数/请求标记；
- 释放回队：`wait_bridge_end` 路由 `@released` 时在客户 leg 设置
  `cc_release_supported=true`；`control.Service.ReleaseDevice` 校验支持与
  `cc_release_count < 3`，设置 `cc_release_requested=true` 后只挂断坐席 leg，客户 leg
  依靠 `park_after_bridge` 驻留，等待节点见 `@released` 继续流程（可回队列且 `priority=true`
  排到队首）。

## 日历与号码名单

- `calendars` 存 domain 级工作日/例外规则 JSON；`store.EvaluateCalendar` 按
  `internal/timebase`（系统时区）求值，`ConfigSnapshot` 在同一次只读事务内加载日历，
  `schedule` 节点通过注入的 `CalendarResolver` 读取当前快照，发布校验 `CALENDAR_NOT_FOUND`；
- `caller_lists`/`caller_entries` 存号码名单（`(list_id, number)` 唯一）；快照加载
  名单元数据与成员集合，表达式 `in_list("名单名")` 通过 `CallerListResolver` 按
  `call.caller_number` 查询；发布校验 `CALLER_LIST_NOT_FOUND`，运行时名单缺失返回
  `@error`；CSV 导入导出和单名单 50000 条上限由存储层校验。

## SIP Edge / Kamailio

默认模式下设备直接注册到 FreeSWITCH，`ConnectManager` / 监控使用
`user/<ext>@<domain>`。当 `telephony.edge` 配置了 gateway 或 address 后，进入
外部 SIP edge 模式：

- 设备注册到 Kamailio 等 edge，不再出现在 FS 的 `show registrations`；
- Kamailio 在 `REGISTER` 成功后调用 opencc 的内部接口
  `POST /internal/sip/registrations` 推送注册/注销；
- 注册写为 `source=edge`、`scope=<registrar 或 edge>`、`node=""`，不再把
  edge 的 `registrar` 当成 FS 节点名；旧 dialog/contact 或较小 CSeq 的 push
  会被忽略；
- opencc 按 `expires` 过期注册；不执行周期性全量同步。内存后端重启后需要等待
  分机下一次 REGISTER，Redis 后端在 `expires_at` 前可跨实例/重启保留；
- 任意 opencc 实例收到 push 都会写共享 `RegistrationStore`，其他实例的 ACD、
  设备查询和监控读取同一份注册状态；
- `ConnectManager`、监控和转接通过 `sofia/gateway/<edge>/<ext>` 或
  `sofia/internal/sip:<ext>@<edge>` 叫醒分机；
- 监控不再要求“班长注册在 target 所在 FS”。只要班长 leg 在 target 的 FS 上
  创建、且该 FS 能到 edge，`eavesdrop` 就是同节点媒体操作；
- `AgentAvailable` 在 edge 模式下只要求存在未过期注册，不再比较 registrar 与
  FS node；未注册坐席在队列状态中计入 `not_ready`。

这个模式把“坐席属于哪个 FS”变成“坐席属于哪个 edge”，ACD 仍然是单实例全局
调度，不需要给队列成员增加节点亲和。

注意：edge 注册推送 + ACD 当前属于**联调能力**，不是生产承诺
（见 `docs/deployment-boundaries.md`）：

- memory 后端下 opencc 重启后注册状态需要等待分机下一次 REGISTER；Redis
  后端可保留到过期时间；
- FS 节点恢复清理只会清理 `source=fs` 的本节点注册，不会清掉 edge 注册；
- 多节点方案的正式方向仍是 Kamailio 前置负责注册与节点选择，opencc 仍只做
  单节点媒体控制；当前只完成了注册状态存储/来源抽象，完整多实例调度未开启。

## 监听 / 耳语 / 强插

监控是“一次额外的 supervisor 呼叫 + FreeSWITCH eavesdrop 媒体 bug”，不是修改
被监听 Call 的 bridge：

- `telephony.MonitorManager` 是监控会话的唯一内存 owner；状态机为
  `starting -> originating -> active -> ending -> ended/failed`；
- supervisor 分机通过 `TryReserveExtension` 预留，避免和 ACD/外呼/其他监控并发；
- 目标从 `target_call_id` 或 `target_extension` 解析，默认选择 bridged 的
  agent leg（否则选非 primary leg）；
- originate 使用 `origination_uuid = monitor_id`，并设置 `cc_leg_role=supervisor`、
  `cc_monitor_call/leg/mode`，因此监控呼叫在 `/calls` 和 ESL 中可识别；
- FreeSWITCH `eavesdrop` 的模式由 channel variables 控制：
  `eavesdrop_whisper_aleg/bleg`、`eavesdrop_bridge_aleg/bleg`、
  `eavesdrop_enable_dtmf`；
- 监听：bridge 两个方向，不注入 supervisor 音频；
- 耳语 target：`whisper_bleg=true`，只有被监听 leg 听到班长；
- 耳语 peer：`whisper_aleg=true`，只有对端听到班长；
- 强插：两个 whisper 都打开，双方都听到班长；
- DTMF `0/1/2/3/*` 由 FreeSWITCH 消费；`MonitorManager` 通过 `DTMF` ESL 事件
  更新模式，API 切换模式则通过 `uuid_recv_dtmf` 注入；
- 目标 leg 挂断/销毁/unbridge 时主动 `uuid_kill` supervisor；supervisor 挂断
  只结束监控，不影响目标通话；
- 监控会话不落独立表；结束后在内存保留 10 分钟供 API 查询，进程重启后状态丢失；
- 只支持同一 FS 节点；跨节点需要媒体中继，不属于当前范围
  （见 `docs/deployment-boundaries.md`）。

## CDR

Runtime 每次提交 Call 状态后通过 `CallSink` 非阻塞投递一份 `CallInfo`。`cdr.Writer`
按 `{node, call_uuid}` 合并同一通话的最新快照，批量 upsert `cdr_calls` 和
`cdr_legs`；写失败时保留未成功的记录并退避重试，不阻塞 Call 关闭。
`cdr.writer` 可调整队列长度、批量大小、flush 间隔、写超时、待写上限和单次
flush 记录数；省略时使用内置默认值。ACD 的排队生命周期由独立的
`cdr.QueueAttemptWriter` 异步写入 `cdr_queue_attempts`，final 记录走独立入口，
避免被中间状态挤掉。

关闭顺序固定为：

```text
停止事件接入
  → 关闭 Monitor / Recording / Flow / ACD / Connect
  → 关闭 Runtime 中所有 Call（此时 ESL 节点仍然连接，forceHangup 才能生效）
  → 关闭 ESL 节点
  → 刷新 CDR
  → 排空审计队列（带超时）
  → 关闭数据库
```

关闭过程中的等待都有上限：后台循环 5s、Runtime 与 forceHangup 10s、
审计排空 5s。超时只记录告警，不阻塞进程退出。

注意：这是进程退出的清理顺序，不是优雅下线。Runtime 关闭时仍活跃的 leg 会
被标记 `force_close` 并挂断，因此重启会中断正在进行的通话；启动时也不会接管
FreeSWITCH 上已有的通话。当前只支持维护窗口重启，详见
`docs/deployment-boundaries.md`。

`cdr_calls` / `cdr_legs` 的唯一键包含 `node`，并且记录 owner domain 和
leg 的 domain；跨 domain 同节点转接不会把两个 domain 计费混在一起。
流程节点执行事实统一记录在 `flow_run_steps`（`domain`、`node`、`call_id`、
`run_id`、`flow_id`、`flow_version`、`exec_id`、`seq`）；唯一键 `exec_id` 保证
Writer 重试不会重复插入，同一节点在流程中循环执行仍会保留多条记录。CDR 详情的
`flows` 直接读取该表，不再维护独立的 `cdr_flows` 副本。进行中的通话在开始/状态
更新阶段就会落库，进程重启后至少保留已写入的部分。

`cdr_queue_attempts` 记录每次排队：ACD 在入队时生成 `queue_attempt_id`，
通过 `cc_queue_attempt_id` 注入 agent leg；同一 attempt 内 A 未接、B 接听
仍是一条排队记录，`answered_leg_uuid` 指向最终接听的 agent leg。重新入队是
新的 attempt。`queue_wait_seconds` 由 final attempt 汇总回 `cdr_calls`，
详情查询也会按 attempt 重新计算，避免 summary 与明细不一致。

`cdr_legs` 增加 `role`、`trunk`、`gateway`、`queue_attempt_id`、`queue`、
`recording_id`、`bridged_at` 和按 leg 的 `bill_seconds`。`answered_at` 仍是系统/运营商
应答时间；`first_agent_answered_at` 才是首次坐席应答。`agent_talk_seconds`
按 agent leg 的 `bridged_at` 到挂断累计，`transfer_count` 是已接听 agent leg
数减一，主单同时冗余 `last_agent/last_queue`。

录音只覆盖 opencc `ConnectManager` 建立的 agent bridge：`RecordingManager`
监听 `CHANNEL_BRIDGE`，在 caller leg 上执行 `uuid_record start`，把
`recording_id` 通过 `CC_SET_RECORDING` 写回 agent leg；`CHANNEL_UNBRIDGE`、
转接或挂断时执行 stop。录音元数据由 `recordings` 表保存（异步写入，重启把
遗留 recording 标记 interrupted），文件路径为
`{root}/{domain}/{node}/{date}/{call_uuid}/{recording_id}.wav`；阶段 4 提供
短期票据的 Range 流播放/下载与按保留策略的清理。

查询通过 `GET /api/v1/cdr/calls`、`/cdr/calls/{call_uuid}` 和
`GET /api/v1/cdr/queue-attempts` 提供，支持时间、号码、设备、队列、
状态过滤和分页；`device` 保留首个坐席 leg，`last_agent` 表示最后接听坐席。

`cdr.Janitor` 定期扫描超过 `cdr.stale_after` 的未结束记录（`initiated`、`ringing`、
`answered`、`bridged`、`ending`）。标记前
先用 ESL `show channels` 核对 `call_uuid` 是否仍真实存在；节点不可用或查询
失败时整轮跳过，不把失败的查询当成空通道列表。确认不存在后才标记
`interrupted` / `stale_cleanup`，不删除记录。超过阈值的未 final
`cdr_queue_attempts` 会标记为 `interrupted`，避免重启后留下永久进行中。

`store.Open` 在 MySQL 下强制 `loc=Local` 与 `parseTime=true`，不固定 session 偏移；
所有业务时间使用操作系统系统时区（`internal/timebase`），不使用 UTC 作为默认业务时区。

## FreeSWITCH 入口

`/fs/xml` 提供 `opencc` context 的 entry dialplan 和数据库-backed directory，
不承载业务流程：

```text
/fs/xml (dialplan + directory binding)
  ├─ section=directory
  │    └─ devices 表 -> 分机 XML
  └─ Hunt-Context=opencc
       set cc_call_id=${call_uuid}
       set cc_call_id=${call_uuid}
       set cc_domain=<业务 domain>
       set cc_primary_leg=true
       set cc_leg_role=caller
       set cc_flow_id=<inbound route flow_id，fallback default>
       set cc_flow_version=<inbound route version，fallback 0>
       export cc_call_id=${call_uuid}
       export cc_domain=<业务 domain>
       answer
       park
```

- directory 从数据库 `devices` 生成 XML；`/api/v1/devices` 管理
  配置，设备不存在/禁用返回 `user not found`；
- 其他 dialplan context 返回空文档，由 FreeSWITCH 回退到本地静态 dialplan；
- `cc_call_id` 是内部主键，`cc_call_id` 保留业务字段；不要在 XML 里裸
  `export cc_call_id`；实测 FreeSWITCH 会把裸 export 解释为导出变量并置为
  `UNDEF`，显式赋值 export 才安全；
- `/fs/xml` 按 `domain + Caller-Destination-Number` 查询 `inbound_routes`；
  命中时选择对应 flow/version，未命中回退当前 domain 的 `default` flow；
  未在 `domains` 中配置的 domain 不返回可路由 dialplan（明确 hangup）或 directory 用户；
- 真实的流程节点由 Go Flow Actor 执行，`/fs/xml` 不生成 IVR 图。

## Flow Actor

阶段 2 的 IVR 由 `internal/ivr` 的 FlowActor 执行：

```text
Manager
  ├─ Runtime Manager  通话状态
  └─ CallEventSink group
       ├─ ivr.Manager ──▶ FlowActor（每个 Call 一个）
       └─ ConnectManager（originate + bridge）
```

- `CHANNEL_PARK` 且 `cc_flow_id` 非空时创建 FlowActor；每次执行有一个持久化
  FlowRun，channel 带 `cc_flow_run_id`，run 已 handoff/结束时再次 park 不会重启；
- 节点通过 `Session` 端口执行播放、收号、挂断和等待通话事件，FreeSWITCH 应用
  细节集中在 ESL adapter；`queue`/`transfer` 成功可以继续连线（例如
  `wait_bridge_end` 后做满意度），没有出边则以 `handed_off` 结束 run；
- FlowActor 独立于 Runtime Manager，Runtime 不执行媒介应用；
- 节点类型在 `internal/ivr` 里各自注册（`kind_*.go`）：参数、结果和执行放在
  一起，编译和运行都从注册表取；
- 发布和加载共用 `Compile`：解码每个节点的参数，按节点能产生的结果检查每条
  边，有 error 的流程不能发布，加载时也视为不可用；
- 节点执行前设置 `cc_flow_exec=<uuid>`，再发送 ESL 命令；只接受带当前
  `cc_flow_exec` 的完成事件，上一个应用迟到的完成事件不会被当成本次的；
- 每个媒体节点都有看门狗，到点先打断 FreeSWITCH 上的应用、等它的完成事件，
  再返回结果；
- 主叫挂断、FlowManager 关闭都会取消当前节点；收件箱满时丢事件并计数，
  挂断事件除外，不停止 FlowActor；
- 流程定义 revision 存储在 `flows`，`flow_releases` 保存每个 flow 的 active
  version；`/fs/xml` 在 `ConfigSnapshot` 中把 route/active 解析成具体版本，
  `ivr.Manager` 按不可变具体版本缓存，无需手工失效；启动 seed 写入
  每个配置 domain 自己的 `default` v1；
- 每次运行写入 `flow_runs` 摘要、每个节点执行写入 `flow_run_steps` 事实，并可
  通过 `/api/v1/flow-runs` 查询；FlowRun 只是观测/审计记录，不保存变量、子流程
  调用栈或等待数据，也不用于恢复执行；进程重启会把遗留活跃 run 标为
  `interrupted`；
- 节点为 playback/input/condition/expression/switch/assignment/sleep/queue/
  transfer/wait_bridge_end/subflow/return/hangup，均在 FreeSWITCH 1.10.10 上
  用真实 SIP 或 loopback 通话验证过；
- 流程、默认 flow 和 flow release 严格按 domain 隔离；每个已配置 domain 启动时
  都会 seed 自己的 `default/default` v1，不做跨 domain 回退；
- `POST /flows/{id}/validate` 是发布前 dry-run，支持 flow 级 fallback；
- 每个节点结果通过 `cdr.FlowWriter` 异步写入 `flow_run_steps`（带磁盘 spool
  重放），记录 domain、node、flow_id/version 和执行序号；输入类节点的动态结果
  统一归一为 `input`，不把收号内容写入持久化记录；节点执行计数、耗时和
  fallback 次数通过 `/metrics` 暴露。

定义格式、结果路由、编译规则和各节点的行为见 `docs/flows.md`。

## 动态配置与 trunk

- 可变配置（devices、queues、inbound_routes、trunks、outbound_routes）带
  `version`，更新使用乐观锁；冲突返回 `409 CONFIG_VERSION_CONFLICT`；
- 配置写入只提交数据库并通知 `ConfigController`；controller 在单个只读
  `REPEATABLE READ` 事务中加载所有配置表，原子替换路由快照（`/fs/xml`、
  IVR active release 使用），然后用同一 snapshot generation 调用 ACD
  `ReloadAll`，并把 desired gateway 集合交给 `GatewayReloader`；
- 路由快照、ACD 队列和 gateway 由同一个 controller 驱动并分别记录
  `routing_generation` / `queues_applied_generation` /
  `gateways_applied_generation`；失败时同一 controller 按 1s→30s 退避重试，
  不再维护独立的 recovery base、dirty queue 或 handler 级 reload；
- `/api/v1/system/config/status` 暴露 `generation`、`pending`、`last_error`、
  `consecutive_failures` 和各 consumer 的 applied generation；
- trunk 三种模式：`peer`（IP 白名单）、`register`（FS 注册到线路）、
  `remote-register`（外部网关注册到 FS）；
- peer/register trunk 生成 sofia gateway；remote-register trunk 合并进
  directory，外呼使用 `user/<register_user>@<domain>`；
- 启用 `configuration` binding 后 opencc 接管 `sofia.conf`；gateway 集合变化
  由 `GatewayReloader` 统一执行 `reloadxml` + `killgw` +
  `sofia profile <profile> rescan`；按节点记录 applied generation，节点恢复 ready
  时强制全量对账并清理 FreeSWITCH 上已不在 desired 集合中的 stale gateway；
- 静态 `sip_profiles/gateways/*.xml` 不再生效，切换前必须把现有 gateway 导入
  `trunks`；
- 写接口提交成功即返回成功；客户端通过 `system/config/status` 的 `pending` 观察后台收敛。

## 失败处理

- ESL reader 断开：进入重连；节点进入 `recovering`，不继续使用旧状态；
- ESL 心跳超时：主动断开 reader 并重连，避免半开 TCP 连接长期假死；
  `freeswitch.heartbeat_timeout` 控制超时，设为 0 关闭 watchdog；
- 命令超时：丢弃并重建 writer 连接；命令 deadline 取调用方 deadline 和
  `freeswitch.command_timeout` 的较小值；
- 事件提交：Runtime Manager 在单状态锁内原子提交 Call/Leg、设备绑定和坐席 assignment，再通知 sink；不再有每 Call Actor inbox 和事件丢弃路径。提交失败或设备绑定冲突会触发节点恢复；
- 只有 `CHANNEL_CREATE` 能创建 Call；迟到事件不会创建僵尸 Call；
- 节点恢复采用 clean-slate 策略：启动、ESL 重连、事件入口异常或节点断开时，
  节点进入 `recovering`，关闭本地 Call、释放设备/ACD 状态，挂断该节点上的
  所有 channel，等待连续静默窗口为空并重新同步 SIP 注册后才切回 `ready`；
- 恢复期间 `/readyz` 返回 `503 NODE_RECOVERING`，`/fs/xml` 管理的 dialplan
  返回挂断，控制命令和 ACD 分配被拒绝；
- 不重建断线期间的 `CHANNEL_ANSWER` / `CHANNEL_BRIDGE` / `CHANNEL_UNBRIDGE` /
  hold 状态；无法证明状态连续的通话直接挂断；
- 启动不接管存量通话：启动阶段先挂断存量通道，再把遗留未完成 CDR/queue
  attempt 标记为 `interrupted`；
- primary leg HANGUP_COMPLETE 后 Call 进入 ending；所有 leg 结束后关闭，
  `telephony.primary_hangup_grace` 内没有 DESTROY 则兜底关闭；
- 通话超过 `telephony.max_call_duration` 后强制关闭，end reason 为
  `max_duration`；
- 数据库失败：启动失败；运行期 CDR 写失败进入内存重试，不阻塞 Call；
  `pending` 有上限并优先保留 final 快照，恢复后连续排空；
- 配置协调失败：写操作已提交，controller 记录 pending/last_error 并按退避
  重试；`/fs/xml` 在成功读取快照后立即切换，队列/gateway 未完成前 status 显示
  pending，不会静默假装全部生效；
- 配置快照在一个只读 `REPEATABLE READ` 事务中读取配置表（设备/路由/队列/流程发布/
  日历/号码名单），避免并发写产生“新旧混合”的快照；gateway diff 基于上一次已应用
  集合，失败后重试同一 desired snapshot；
- 登录/刷新限流和 `/metrics` CIDR 使用同一个客户端 IP 解析：默认只看 TCP
  对端地址；配置 `http.trusted_proxies` 后，仅当直接来源是可信代理时才解析
  `X-Forwarded-For`，并从右向左取第一个不可信地址；
- `/fs/xml` 默认关闭，启用时必须配置 provider/来源 CIDR；当前同时绑定
  dialplan、directory 和 configuration，directory 依赖数据库 `devices`，sofia.conf
  依赖 `trunks`；
- 调试用 `/api/v1/system/esl/api` 默认关闭，仅 `debug.enabled=true` 时注册。

## 可观测性

`GET /metrics` 以 Prometheus 文本格式暴露进程内指标，不引入外部依赖。
默认关闭；`metrics.enabled=true` 时必须配置 `metrics.allowed_cidrs`（或显式
`metrics.allow_all=true`，仅限内网），否则启动失败：

- ESL：每节点事件队列深度、连接状态、writer 数量、重连次数；
- Call：inbox 丢弃计数、强制关闭计数（按 reason）；
- CDR：pending 条数、入队/写入/丢弃/失败计数；
- Auth：`auth_rate_limited_total{dimension}`；
- 配置：`config_reconcile_failures_total`、`config_reconcile_total{result}`；
- Gateway：`gateway_reload_total{profile,result}`、`gateway_reload_retries_total{profile}`。

指标是进程内累计值，重启后归零；需要持久化报表时再落库。

## 阶段 4：录音闭环、报表、保留策略与实时增强

- 录音：`recording.Manager` 通过 `OnStart`/`OnStop` 回调上报生命周期元数据，
  app 内的 `recordingMetaWriter` 有界队列异步写入 `recordings` 表（失败重试、
  重启时把遗留 `recording` 标记 `interrupted`）；HTTP 层提供元数据、短期票据、
  `http.ServeContent` 流（Range/下载）和审计，路径限制在 `recording.root` 内；
- 报表：`source.AgentStateProjector` 在运行时状态变更和到期定时器触发时产出状态
  变化，`reports.StateRecorder` 消费这些变化写入 `agent_state_intervals` 并关闭遗留
  open 行（不再按秒采样 Runtime 列表）；报表定义为已结束整点小时的结算口径，
  当前小时不预构建；`report_buckets` 按 `(kind,domain,bucket)` 维护 revision/built_revision，
  CDR/queue attempt/agent interval 的写事务在 final/状态边界同步标 dirty，
  RollupWorker 以租约领取 closed bucket 重建 `report_*_rollups` 并推进连续
  `data_until`；报表查询只读 rollup，按 `data_until` 裁剪，历史桶重算中返回 409，
  不再扫描原始事实表或回退 raw；坐席 `answered_calls` 通过 `report_answered_calls`
  归因避免跨桶重复；时间桶和 API 输出统一使用系统时区（非 UTC），支持 CSV 导出；
- 保留策略：`internal/retention.Manager` 为 CDR 表、录音文件+元数据、坐席历史
  提供按批清理任务，retention 为 0 时禁用；CDR 以 `(node, call_id)` 为一个事务
  整体删除 flows、queue_attempts、legs 和 call；状态通过
  `GET /api/v1/system/retention/status` 暴露，指标为 `retention_*`；录音清理会解析
  真实路径并校验必须位于 recording.root 内；
- 实时：`source.CallStateProjector` 从 `CallSink` 直接发布 `call.state.changed`
  （key=`node:call_id`）；`source.MonitorStateProjector` 从 MonitorManager 变更通知
  发布 `monitor.state.changed`；`call.*` 通配保持离散事件语义，call 状态需显式
  订阅；前端新增 `calls-live`/`monitors-live` 频道和值班大屏；
- 安全：控制台新增 `/api/v1/auth/console/*` Cookie 会话端点（HttpOnly、
  SameSite=Strict、同源 Origin 校验、可配 Secure），`/console/` 增加 CSP 与
  Permissions-Policy 安全头；
- 可观测性：新增 `agent_history_*`、`recording_metadata_*`、`retention_*` 指标。

## 阶段 5：测试、发布与交付收口

- 控制台 E2E：`web/e2e/` 使用 Playwright 覆盖认证/会话、角色权限、实时快照与
  增量/重连、配置冲突与配置 pending、流程画布/校验、CDR/报表/大屏等关键路径；
  `page.routeWebSocket` 用于模拟实时协议；真实环境浏览器冒烟为显式 opt-in；
- 发布：CI 在 `web` job 中执行 lint/type-check/Vitest/构建体积预算、内嵌构建和
  Playwright E2E，并产出带校验和的单二进制 artifact；推送 `v*` tag 触发
  `release.yml` 创建 GitHub Release；
- 交付物：`scripts/run-console-smoke.sh` 只读冒烟、`deploy/` 下 Nginx/systemd/
  Dockerfile 示例、`docs/operations.md` 部署升级回滚备份排障手册、
  `docs/console-acceptance.md` 验收矩阵；
- 安全加固：报表 CSV 文本单元格中和表格公式注入（`= + - @` 前缀加 `'`）。

## 架构边界与依赖守卫

Phase A/B 及后续解耦完成后，进程内的主要依赖方向如下：

- **纯模型/端口**：`internal/cdr`、`internal/cdr/query`、`internal/flow`、`internal/telephony/types`、
  `internal/telephony/registry`、`internal/telephony/api`、`internal/telephony/domain`、
  `internal/acd/model`、`internal/realtime/schema`、`internal/tenant`。这些包不依赖
  store、runtime、transport。
- **应用服务**：`flowservice`、`queueservice`、`dispositionservice`、`monitorservice`、
  `confignotify`、`internal/cdr/workflow`。它们依赖纯模型与窄端口，不直接依赖 `store`、
  `httpapi` 或具体 telephony Manager。
- **传输层**：`internal/httpapi` 只依赖 `CallQuery`、`AgentDirectory`、`RegistrationWriter`、
  `CallService`/`DeviceService` 等端口和纯模型，不依赖 `internal/store`、`internal/ivr`、
  具体 `*telephony.Manager` 或 telephony runtime/control/monitor 子包。
- **控制面**：`internal/store` 只保存配置、权限、检查点与报表控制状态；CDR 事实通过
  `sqlstore`/`chstore` 适配器注入。`reportstate` 负责 dirty marker 协议。
- **CDR 适配器**：`cdr/sqlstore`、`cdr/chstore` 只依赖 CDR 模型与存储驱动；
  `cdr/pipeline` 负责 spool/batch/retry；`cdr/ingest` 是 ACD 到 CDR 的转换适配器。
- **组合根与生命周期**：`internal/app` 负责 wiring；`internal/app/builder.go` 通过
  cleanup stack 逆序 unwind 初始化失败；`internal/app/lifecycle.go` 显式编排启动/关闭顺序；
  `internal/lifecycle` 提供步骤执行器、清理栈和 loop 组。
- **实时事件**：`internal/events` 只保留通用 envelope、selector、broker；业务 payload/filter/state
  在 `internal/realtime/schema`，projector 在 `internal/realtime/projector`。
- **状态与基础设施**：lease 在 `internal/lease`，目录与投影在 `internal/directory`；
  `internal/logger` 和 `internal/clickhouse` 接收独立的 `Options`，不依赖 `internal/config`。

依赖边界由 `internal/archtest` 守卫；新增包或调整依赖后应同步补充守卫规则。

## 后续阶段

- 阶段 3：CDR 查询、录音/清理、场景测试与对账；
- 阶段 4：已完成录音闭环、报表、保留清理、实时增强与控制台安全加固；
- 阶段 5：已完成 E2E、发布流水线、部署/验收文档与交付收口；
- 后续：报表日汇总表、录音对象存储/加密/法律保留、坐席软电话与 WebRTC。

以下能力不在当前版本范围内，需要单独设计（见 `docs/deployment-boundaries.md`）：

- 优雅下线 / drain 与启动接管存量通话；
- ESL 事件回放或精确状态重建；
- 跨节点 ACD、监控、转接与媒体中继（后续 Kamailio 前置方案）；
- 多 opencc 实例 active-active。
