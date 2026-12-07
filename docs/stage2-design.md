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

1. HTTP handler 解析 `{node, call_id}`；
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

分机同一时间只允许一个活跃 Call。`ExtensionRegistry` 保存
`extension -> {call_key, leg_id}`；`TryReserve` 在呼出/ACD 分配前原子占用，
60 秒未建呼自动过期。Call ID 只作为响应和内部跟踪字段。

## IVR

- 每个通话最多一个 IVR 实例，由 IVR Engine 管理；
- IVR 订阅 Manager 产生的通话事件或轮询 Call 快照；
- IVR 发起播放、收号、转接时通过 `Service` 发送命令；
- IVR 不保存 Call 的权威状态，Call Actor 仍是唯一状态源；
- IVR 节点定义使用 JSON，落 `ivrs.data`，支持版本号；
- 播放/DTMF 结果通过 ESL 事件回到 Engine，失败的节点要记录到 `cdr_flows`。

## ACD

- 队列状态（等待列表、座席状态）由独立的 Queue Actor 拥有，不放进 Call Actor；
- 队列策略先实现 `longest-idle-agent` 和 `round-robin`；
- 入队/取消通过命令发送给 Queue Actor；
- 座席状态由登录/登出、通话事件驱动；
- 队列配置来自 MySQL，运行期状态保存在进程内；
- 分配坐席前必须 `TryReserve` 分机；坐席无应答、忙、超时都要释放；
- 入呼路由由 opencc 的 IVR/ACD 控制，不由静态 dialplan 直接 bridge 分机；
- 多实例部署前不引入 Redis/NATS，先保持单进程队列。

## CDR

- 基础链路已实现：`CallSink` → `cdr.Writer` → `store.CDRRepository`；
- Call 每次发布快照都会非阻塞投递，writer 按 `{node, call_uuid}` 合并；
- `cdr_calls` / `cdr_legs` 使用包含 node 的唯一键，批量 upsert；
- 进行中的通话在开始/状态更新阶段就会落库，进程重启后保留已写入部分；
- 失败记录保留在内存中退避重试，不阻塞 Call 关闭；
- 进程退出时按“停止事件接入 → 关闭 Call Actor → 刷 CDR → 关闭 DB”的顺序收尾；
- 待补：启动时接管 FreeSWITCH 上已存在的通话、录制文件关联、指标。

## 失败与背压

- Call mailbox 满：丢弃事件并记录 warn，不能阻塞 Manager；
- ESL 心跳超时：主动断开 reader 并重连；
- 节点重连后通过 `show channels` 对账，清掉幽灵 Call；
- 查询失败不能当成“没有通话”；
- 所有新失败路径都必须有日志；上线前再补 metrics。

## 待定事项

- IVR 是否需要独立的 flow 执行 goroutine，还是复用 Call Actor；
- ACD 队列的持久化粒度；
- CDR 批量大小和重试上限；
- 多节点 Call 查询是否统一改成 `{node}/{id}` 路径。
