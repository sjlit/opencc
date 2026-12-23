# Observability, Correlation & Fact Delivery

本文档记录 opencc 的一致性交付契约、日志关联字段规范和指标约定。它是后续
新增异步链路、日志字段和指标的准绳；调整任一约定前先修改本文档。

## 1. 事实交付语义

每个由运行时产生、需要落库或推送的事实都必须在本表登记。默认规则：

- **同步必达**：与业务写事务同提交，失败则请求失败；
- **异步必达**：先写本地 spool 或进入可重放队列，最终落库；进程崩溃后重启重放，
  消费者按幂等键去重；
- **尽力而为**：允许在队列满/积压超限时丢弃，但必须有指标/日志可见。

| 事实 | 所有者 | 语义 | 幂等键 | 失败可见性 | 恢复方式 |
|---|---|---|---|---|---|
| CDR final 快照（`cdr_calls`/`cdr_legs`） | `cdr.Writer` | 异步必达（final 先写 spool，pending 满时优先淘汰非 final） | `(node, call_id)` upsert | `cdr_failed_total`、`cdr_dropped_total`、`cdr_pending`、`spool_failures_total{kind="calls"}` | 启动重放 spool；DB 恢复后重试 |
| CDR 中间快照 | `cdr.Writer` | 尽力而为（队列满丢弃，pending 满可被 final 淘汰） | `(node, call_id)` upsert | 同上，`cdr_dropped_total` | 无（final 快照覆盖） |
| 排队 attempt final（`cdr_queue_attempts`） | `cdr.QueueAttemptWriter` | 异步必达（final 先写 spool） | `attempt_id` upsert | `cdr_queue_attempt_failed_total`、`cdr_queue_attempt_dropped_total`、`cdr_queue_attempt_pending`、`spool_failures_total{kind="queue_attempts"}` | 启动重放 spool |
| 排队 attempt 中间状态 | `cdr.QueueAttemptWriter` | 尽力而为 | `attempt_id` upsert | `cdr_queue_attempt_dropped_total` | 无（final 覆盖） |
| 流程节点步骤（`flow_run_steps`） | `cdr.FlowWriter` | 异步必达（每条 step 先写 spool；永久性数据错误丢弃并打日志） | `exec_id` | `spool_failures_total{kind="flow_steps"}` | 启动重放 spool |
| 流程运行摘要（`flow_runs`） | `ivr.runWriter` | 终态异步必达（先写 spool）；进行中快照尽力而为 | `run_id` 更新/创建 | `ivr_flow_run_store_errors_total`、`ivr_flow_run_pending_writes`、`spool_failures_total{kind="flow_runs"}` | 启动重放终态 spool；遗留活跃 run 置 `interrupted` |
| 录音元数据（`recordings`） | `app.recordingMetaWriter` | 尽力而为（内存队列 2048 + 重试积压上限 5000，满则丢） | `recording_id` | `recording_metadata_dropped_total`、`recording_metadata_write_failures_total` | 无 spool；重启把遗留 recording 标记 `interrupted` |
| 审计日志（`audit_logs`） | `httpapi.Server` audit writer | 尽力而为（队列 1024，满/停止/关闭排空超时则丢） | 自增主键（无幂等重放） | `audit_dropped_total{reason}`、`audit_write_failures_total`、错误日志 | 无 |
| 坐席状态区间（`agent_state_intervals`） | `reports.StateRecorder` | 异步有序重试、无 spool；重启关闭 open 行为 `interrupted` | 内部行 id | `agent_history_write_failures_total`、`agent_history_open_intervals` | 重启修正 open 行；丢失的中间变更不补 |
| 报表 dirty 标记（`report_buckets`） | 各事实写入事务（`store/report_hooks.go`） | 同步必达（与 CDR/attempt/agent interval 同事务） | `(kind, domain, bucket)` 递增 revision | 事务失败即事实写入失败；`report_rollup_*` 指标 | `RollupWorker` 重试重建 |
| 报表 rollup（`report_*_rollups`） | `reports.RollupWorker` | 异步派生，可重算 | bucket + revision | `report_rollup_errors_total`、`report_rollup_backlog_total`、`report_rollup_lag_seconds` | 按 dirty 标记重建 |
| WebSocket 推送状态/事件 | `push.Hub` | 尽力而为、无持久化无回放 | 连接内 revision | `push_broker_dropped_total`、`push_slow_clients_closed_total` | 客户端重连后重新订阅取快照 |

补充约束：

- 配置了 `cdr.writer.spool_dir` 时，启动会校验 `calls`、`queue-attempts`、
  `flows`、`flow-runs` 四个子目录可创建可写；失败则启动失败，不再静默降级。
- spool 写入/读取/删除/解码失败统一记入
  `spool_failures_total{kind,operation}`（operation 含 write/load/remove/init/
  encode/decode/quarantine）；无法解码的 spool 文件会重命名为
  `<name>.corrupt` 隔离，避免每次重启重复报错。spool 文件在 DB 提交成功后才
  删除，重放依赖下游 upsert 幂等。
- 四个 spool 使用方（CDR calls、queue attempts、flow steps、flow runs）共享
  `internal/delivery` 的 `Spool[T]`（typed spool 存取/重放/隔离）；CDR calls 与
  queue attempts 另共享 `Stats`（计数与 pending 指标绑定）和 `Backoff`
  （失败退避）；各 writer 继续保留自己的合并、排序和 final 保护逻辑。
- 审计与录音元数据的“尽力而为”是当前实现事实；如需改为必达，先更新本表并
  纳入统一 spool/writer 改造。

## 2. 关联字段规范

### 2.1 上下文字段（HTTP 请求域）

`httpapi` 中间件把 `request_id` 写入 `X-Request-ID` 响应头、上下文和审计表；
认证后继续写入 `user_id`、`domain`。请求内日志通过 `logger.From(ctx, base)`
自动携带这些字段。

| 字段 | 含义 | 产生方 | 持久化位置 |
|---|---|---|---|
| `request_id` | HTTP 请求 ID（优先沿用入站 `X-Request-ID`，否则生成 UUID） | `requestIDMiddleware` | 响应头、`audit_logs.request_id`、该请求内日志 |
| `user_id` / `username` | 登录用户 | 认证中间件 | `audit_logs`、HTTP 日志 |
| `domain` | 业务 domain | 认证中间件 | `audit_logs`、业务日志 |
| `method` / `path` / `status` | 请求信息 | 访问日志 | 日志、`http_requests_total` |

### 2.2 运行时关联字段（事件域）

事件驱动的后台路径没有 HTTP 请求上下文，不能伪造 `request_id`；它们以
`call_id`（及下面的业务 ID）作为关联主键。API 触发的操作在访问日志/审计中
有 `request_id`，在通话链路中以 `call_id` 串接。

| 字段 | 含义 | 典型出现位置 |
|---|---|---|
| `node` | FreeSWITCH 节点名 | ESL、Runtime、CDR、监控、录音日志 |
| `call_id` | opencc Call 主键（`key.ID`） | Runtime、ESL 事件、Flow、ACD、CDR、监控/录音 |
| `leg_id` | 单个 channel/leg UUID | Runtime、Flow、监控、录音、控制日志 |
| `flow_id` / `flow_version` | 流程定义 ID/版本 | IVR 日志、`flow_runs` |
| `run_id` | 一次流程运行 ID | IVR 日志、`flow_runs.id`、`flow_run_steps.run_id` |
| `exec_id` | 单个节点执行 ID | `flow_run_steps.id`（只在持久化/审计事实中出现） |
| `queue_name` | 队列名 | ACD 日志、`cdr_queue_attempts`、队列指标 |
| `queue_attempt_id` | 一次排队尝试 ID | ACD 日志、`cdr_queue_attempts.id`、leg 字段 |
| `monitor_id` | 监控会话 ID（也是 supervisor leg UUID） | 监控日志/API |
| `recording_id` | 录音 ID | 录音日志、`recordings.recording_id`、CDR leg |
| `direction` / `stage` | 呼叫方向/阶段 | `call_setup_duration_seconds` 等指标与日志 |

日志规范：

- 新代码优先用 `logger.WithFields(ctx, ...)` + `logger.From(ctx, base)`；
  后台组件没有 context 时显式传字段，关键路径至少带 `node`/`call_id` 及所属
  对象 ID（`leg_id`、`run_id`、`queue_attempt_id`、`recording_id` 等）。
- 日志格式由配置决定（JSON/Text）；生产建议 JSON。
- 密码、token、密文永不写日志；`logger.MaskSecret` 只用于确认非空。
- 电话号码/分机号在运行时事件日志（设备注册/绑定、设备控制、监控 supervisor、
  流程 transfer target）中使用 `logger.MaskNumber`（长号保留后四位，6 位及以下
  保留后两位，如 `1001 -> **01`）；HTTP 访问日志和审计表的 `path` 保留原始路径
  用于审计追溯，排障需要完整号码时查 CDR/审计表。

## 3. 指标约定

- 命名：snake_case；counter 以 `_total` 结尾；延迟 histogram 以 `_seconds`
  结尾（如 `http_request_duration_seconds`）；gauge 不加后缀（如
  `cdr_pending`、`esl_event_queue_depth`）。
- Label 基数必须受控：禁止把 `call_id`、`leg_id`、`run_id`、`exec_id`、
  `recording_id`、完整命令串、号码放入 label。允许的维度是
  `node`、`domain`、`queue_name`、`route`（使用 `http.ServeMux` pattern，未匹配
  归为 `unmatched`）、`method`、`status`、`result`、`kind`、`stage`、`event`
  等有界集合。`domain` 数量在配置受控时可作为 label；若未来开放任意 domain，
  应移除该 label 或先评估基数。
- 直方图默认 buckets 为 `internal/metrics.DefaultDurationBuckets`（5ms 到 10s），
  非秒级指标显式传 buckets。
- `/metrics` 输出 Prometheus 文本格式，包含 counter、gauge、histogram
  （`_bucket{le}`、`_sum`、`_count`）；指标为进程内累计，重启归零，历史聚合
  由 Prometheus 负责，报表统计走 `report_*` 表。

当前延迟直方图清单：

| 指标 | Labels | 测量点 |
|---|---|---|
| `http_request_duration_seconds` | `method`, `route`, `status` | HTTP 访问中间件 |
| `esl_command_duration_seconds` | `node`, `command`, `result` | ESL API/BGAPI/Execute/Hangup |
| `esl_event_dispatch_delay_seconds` | `node`, `event` | reader 收到到 Runtime 开始处理 |
| `esl_event_handle_duration_seconds` | `node`, `event` | Runtime 单事件提交耗时 |
| `acd_wait_seconds` | `domain`, `queue_name`, `result` | waiter 结束时（入队到结束） |
| `call_setup_duration_seconds` | `stage`(`answer`/`bridge`), `domain`, `direction` | Runtime 呼叫状态迁移：`answer`=started→answer，`bridge`=answer→bridge（无 answer 不记录 bridge） |
| `cdr_flush_duration_seconds` | `kind`(`calls`/`queue_attempts`/`flow_steps`/`flow_runs`) | 各 writer 批量落库 |
| `config_reconcile_duration_seconds` | — | 配置协调单轮 |
| `gateway_reload_duration_seconds` | — | gateway reconcile 单轮 |
| `report_rollup_duration_seconds` | — | RollupWorker 单轮 |

## 4. 非目标

- 不引入 OpenTelemetry/distributed tracing；当前以日志 + 关联 ID + Prometheus
  指标为准。
- 不持久化 WebSocket 推送事件，不支持回放。
- 不承诺多实例指标/状态聚合；部署边界仍见
  [deployment-boundaries.md](deployment-boundaries.md)。
