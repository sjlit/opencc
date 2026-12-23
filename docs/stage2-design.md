> **Historical document.** It predates the v2 user/device model; API paths and ESL names are retained for design history only. See `docs/glossary.md`.
# Stage 2 Design

本文档定义阶段 2（IVR / ACD / 呼叫控制）在现有模块化单体中的边界。原则是：
**不引入新中间件，先保证单进程内的事件顺序、状态归属和失败可见。**

## 数据流

```text
FreeSWITCH
   │ ESL event
   ▼
NodeManager ──▶ telephony.Manager ──▶ Call Actor (内存状态机)
                                        │
                                        └── 不可变 CallInfo 快照

HTTP / IVR / ACD
   │ 命令
   ▼
telephony.Service ──▶ Node Client (writer pool) ──▶ FreeSWITCH
```

- 所有通话状态变更只发生在 Call Actor 的 goroutine 内。
- HTTP/IVR/ACD 读取 `CallInfo` 快照，不直接修改 Call。
- 控制命令由 `Service` 发出；命令是否成功以 FreeSWITCH 后续事件为准。
- **Call Actor 内禁止同步 ESL / DB 调用。** 需要 I/O 的逻辑放到 Service、
  IVR Controller 或后台 writer 中。

## 命令路径

阶段 2 的控制 API 遵循以下顺序：

1. HTTP handler 解析 `{domain, node, call_uuid}`；
2. `Service` 读取 Call 快照并校验状态；
3. 通过节点 writer pool 发送 ESL 命令；
4. 返回“命令已提交”，真实状态由后续事件更新。

当前已实现 `Originate / Hangup / Transfer / Hold / Unhold / Mute / Unmute`。
命令由 `telephony.Service` 做参数校验后直接发给节点 writer pool；不新增
per-call 命令 goroutine。如果出现必须与事件严格排序的复合操作（例如 IVR
播放完成后立即转接），再在 Call Actor 内增加“意图”消息，并把 I/O 交给
独立的 command executor。

业务调用方优先使用分机接口：

```text
GET  /api/v1/extensions/{ext}
POST /api/v1/extensions/{ext}/answer
POST /api/v1/extensions/{ext}/hangup
POST /api/v1/extensions/{ext}/transfer
POST /api/v1/extensions/{ext}/hold
POST /api/v1/extensions/{ext}/unhold
POST /api/v1/extensions/{ext}/mute
POST /api/v1/extensions/{ext}/unmute
```

分机同一时间只允许一个活跃 Call（按 domain 隔离）。`ExtensionRegistry` 保存
`{domain, extension} -> {call_key, leg_id}`；`TryReserve` 在呼出/ACD 分配前
原子占用，并绑定目标 node；60 秒未建呼自动过期。Call ID 只作为响应和内部
跟踪字段。

domain 可以跨多个 FreeSWITCH 节点，但一个 Call 只属于一个节点。转接的
`target_domain` 默认当前 domain；跨 domain 目标必须在同一节点，否则返回
`CROSS_NODE_TRANSFER_UNSUPPORTED`。

分机目标的转接默认走 `ConnectManager`：opencc 自己 originate 目标分机，
目标应答后 `uuid_bridge`，不依赖 `default` context 或外部 Lua/dialplan。
只有显式 `transfer_mode=dialplan` 才使用 `uuid_transfer`。

## `/fs/xml` 入口

`/fs/xml` 只提供 `opencc` context 的 entry dialplan：

```text
set cc_call_uuid=${call_uuid}
set cc_call_id=${call_uuid}
set cc_domain=<业务 domain>
set cc_primary=true
set cc_role=caller
set cc_flow_id=<inbound route flow_id，fallback default>
set cc_flow_version=<inbound route version，fallback 0>
export cc_call_uuid=${call_uuid}
export cc_domain=<业务 domain>
answer
park
```

- directory 继续静态；
- 非 opencc context 返回空文档，依赖 FreeSWITCH 静态回退；
- 不在 XML 里裸 `export cc_call_id`，需要传 B-leg 时使用 originate 的
  `export_vars=cc_call_uuid,cc_domain` 或显式赋值 export；
- `cc_flow_id/cc_flow_version` 从数据库 `inbound_routes` 按 domain + 被叫号码
  选择；未命中回退 default；Flow Actor 从 `CHANNEL_PARK` 接管。

## IVR

- 每个通话最多一个 FlowActor，由 `ivr.Manager` 管理；
- FlowActor 独立于 Call Actor，Call Actor 仍是通话状态唯一权威；
- FlowActor 通过 `CallEventSink` 订阅 Manager 事件；
- 节点执行前先设置 `cc_flow_exec=<uuid>`，再发 ESL 命令；事件按 token 匹配；
- FlowActor 不保存 Call 的权威状态，只保存流程变量和当前节点；
- Flow 节点定义使用 JSON，存数据库 `flows`，按 `flow_id + version` 加载并缓存；
- 播放/DTMF 结果通过 ESL 事件回到 FlowActor；发布时 `Lint` 要求失败节点有
  error 边或 flow 级 fallback，运行时未匹配结果进入 fallback；
- 每个节点的执行结果由 `cdr.FlowWriter` 异步写入 `flow_run_steps`（带磁盘 spool），
  包含 `flow_id/flow_version` 和 run 内 `seq`；
- `transfer` 节点支持 `ConnectManager` 分机目标（originate+bridge）和
  `uuid_transfer` dialplan 模式；device 模式的目标无应答回退仍属于阶段 B。

## ACD

- 队列等待列表和策略游标由 `internal/acd` 管理，不放进 Call Actor；
- 坐席/设备运行时状态统一由 `telephony.DeviceRegistry` 管理，ACD 不保存
  `ringing/talking/queue` 副本；
- `DeviceRegistry` 同时保存呼叫占用/预留、坐席登录/暂停、当前 assignment、
  话后处理截止时间和坐席统计；
- `TryAcquireForACD` 原子完成可用性检查和 reservation + assignment；
  `ConnectManager` 接受 `PreReserved`，避免二次预留；
- 已实现 `longest-idle-agent` 和 `round-robin`；
- queue 节点入队/取消，成功桥接后结束 Flow 但不挂断；
- 已提供坐席 login/logout/pause/resume 接口；pause 只影响 ACD 分配；
- 队列定义和成员存数据库 `queues`/`queue_members`，按 `domain + name` 严格隔离；
  flow 节点只引用队列名；
- 当前按单 FS/数据库 directory 设计；设备注册在 Kamailio 时的 endpoint 路由后续扩展；
  多节点不是当前生产边界（见 `docs/deployment-boundaries.md`）；
- 无应答、忙、超时会释放 assignment 并设置冷却，caller 继续排队到 max_wait；
- 入呼路由由 opencc 的 IVR/ACD 控制，不由静态 dialplan 直接 bridge 分机；
- 多实例部署前不引入 Redis/NATS，先保持单进程队列；
- 等待音乐已接入（默认 `local_stream://default`，每队列可配，`none` 关闭）；
- TTS 排位播报已接入（`tts_commandline` + 模板，播报结束后恢复 MOH）；
- 队列实时统计已接入；持久化报表待补。

## CDR

- 基础链路已实现：`CallSink` → `cdr.Writer` → `store.CDRRepository`；
- Call 每次发布快照都会非阻塞投递，writer 按 `{node, call_uuid}` 合并；
- `cdr_calls` 记录 owner domain，`cdr_legs` 记录每个 leg 的 domain；
- `flow_run_steps` 记录 `domain + node + call_id + flow_id/flow_version`；
- 进行中的通话在开始/状态更新阶段就会落库，进程重启后保留已写入部分；
- 失败记录保留在内存中退避重试，不阻塞 Call 关闭；
- 进程退出时按“停止事件接入 → 关闭 Call Actor → 刷 CDR → 关闭 DB”的顺序收尾；
  这不是优雅下线：仍活跃的通话会被挂断；
- 启动时接管 FreeSWITCH 上已存在的通话：当前版本明确不支持；只支持维护窗口
  重启，启动阶段只同步 SIP 注册（见 `docs/deployment-boundaries.md`）；
- 录制文件关联、指标仍待补。

## 失败与背压

- Call mailbox 满：丢弃事件并记录 warn，不能阻塞 Manager；
- ESL 心跳超时：主动断开 reader 并重连；
- 节点重连后通过 `show channels` 对账，清掉幽灵 Call；只做存在性对账和孤儿
  清理，不重建断线期间的 ANSWER/BRIDGE/HOLD 状态；
- 查询失败不能当成“没有通话”；
- 所有新失败路径都必须有日志；上线前再补 metrics。

## 待定事项

- IVR 是否需要独立的 flow 执行 goroutine，还是复用 Call Actor；
- ACD 队列的持久化粒度；
- CDR 批量大小和重试上限；
- 多节点 Call 查询是否统一改成 `{node}/{id}` 路径（多节点不是当前生产边界）。
