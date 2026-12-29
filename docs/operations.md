# 部署与运维

本文档面向交付和运维：如何构建、首次部署、升级回滚、备份、排障，以及控制台
相关的安全配置。部署边界（单 opencc + 单 FreeSWITCH、维护窗口重启等）以
[deployment-boundaries.md](deployment-boundaries.md) 为准，本文不扩大支持范围。

## 构建产物

| 命令 | 产物 | 说明 |
|---|---|---|
| `make build` | `bin/cc` | Go-only 构建；`/console/` 显示“尚未构建控制台”占位页 |
| `make release` | `bin/cc` | 构建前端并内嵌控制台（`-tags console`） |
| `make ci` | — | 本地等价检查：Go fmt/vet/test/race/build + 前端 lint/type-check/unit |
| `make web-check` | — | 前端 lint + type-check + Vitest |
| `make web-e2e` | — | 构建前端并运行 Playwright UI E2E（首次需 `make web-e2e-install`） |
| `make smoke-console` | — | 对已运行实例做只读冒烟检查（见下） |

构建依赖：Go 1.27.1、Node 22+、npm；生产运行不依赖 Node。

Tag `v*` 推送会触发 `.github/workflows/release.yml`，产出
`opencc-<version>-linux-amd64.tar.gz` 与 `.sha256` 并创建 GitHub Release。
每次 CI 构建也会上传 `opencc-linux-amd64` artifact 供验收使用。

## 首次部署

1. 准备 MySQL 8 或 PostgreSQL 16 数据库和账号；如需大规模 CDR 存储，再准备 ClickHouse 数据库和账号（`cdr.backend=clickhouse`，默认库名 `opencc`，时区按本地 `Asia/Shanghai`）；准备 FreeSWITCH 节点（当前推荐单节点）。
2. 解压发布包，把 `cc` 放到 `/opt/opencc/cc`，配置放到 `/etc/opencc/config.yaml`。
3. 至少设置以下配置/环境变量（参考 `configs/config.example.yaml`）：

```bash
# /etc/opencc/opencc.env（权限 600，不要提交到仓库）
OPENCC_CONFIG=/etc/opencc/config.yaml
OPENCC_JWT_SECRET=<至少 32 字节随机串>
OPENCC_BOOTSTRAP_PASSWORD=<首次管理员密码>
OPENCC_DB_DSN=opencc:<db-password>@tcp(127.0.0.1:3306)/opencc?charset=utf8mb4&parseTime=true&loc=Local
```

配置要点：

- `database.auto_migrate`：生产默认 `false`，由部署流程管理 schema。当前仓库没有
  独立 migration 工具；新库首次部署可临时在有备份的空库上开启一次
  `auto_migrate: true` 建表后关闭。AutoMigrate 只增不删，修改字段/索引需人工处理；
  当前 schema 使用 `domains` 表和各表外键/唯一约束，旧库不能依赖 AutoMigrate 补齐，
  开发/测试环境需按 `scripts/reset-dev-db.sh` 清空后重建；
- `http.trusted_proxies`：Nginx 同机反代时填 `["127.0.0.1/32"]`（或实际代理 IP），
  否则限流、审计拿不到真实 IP，且控制台 Cookie 的 `Secure` 推导失效；
- `auth.console_cookie.secure`：生产 HTTPS 保持 `auto` 或显式 `true`；
  反代改写 `Host` 时配置 `auth.console_cookie.allowed_origins` 为公网 Origin；
- `fsxml.enabled`：启用时必须配置 `fsxml.allowed_cidrs`（或仅开发环境 `allow_all`）；
- `metrics.enabled`：建议内网启用并配置 `metrics.allowed_cidrs`；
- `recording.enabled` 与 `recording.root`：确认运行用户对目录有读写权限，且是共享存储挂载（NFS/对象存储）；
- CDR 保留期强制至少 5 年（`cdr.call_retention` 0 表示默认 5 年）；
  `recording.retention`、`reports.agent_state_retention` 默认关闭，按容量规划显式设置；
  `cdr.flow_run_retention` 只清理短生命周期 `flow_runs` 摘要，`flow_run_steps` 跟随 CDR 保留。

4. 安装服务：

```bash
# systemd
cp deploy/systemd/opencc.service /etc/systemd/system/opencc.service
systemctl daemon-reload
systemctl enable --now opencc

# 或容器（可选）
docker build -f deploy/Dockerfile -t opencc:dev .
```

5. 首次登录控制台 `https://<host>/console/`，用 bootstrap 管理员登录后立即修改密码。
   `users` 表非空后 `auth.bootstrap` 会被忽略，确认不再需要后可删除该配置段。

6. 配置反向代理：参考 `deploy/nginx/opencc.conf`。关键点：

- 保留 `Host` 头并传递 `X-Forwarded-For` / `X-Forwarded-Proto` / `X-Forwarded-Host`；
- `/api/v1/events/ws` 必须转发 `Upgrade` / `Connection` 并设置足够长的读超时；
- 启用 TLS，控制台登录 Cookie 才会带 `Secure`；
- 录音下载走 `/api/v1/recordings/`，需要允许较长下载时间，保留 Range 头。

## 升级与回滚

当前版本只支持**维护窗口重启**，重启会中断进行中的通话并清空 ACD 等待、坐席
登录和监控会话（见 [deployment-boundaries.md](deployment-boundaries.md)）。

升级前：

1. 备份数据库；确认录音目录和 `recording.root` 持久化；
2. 在 SIP edge/trunk 停止新呼入，通知坐席结束通话；
3. 确认 `/api/v1/calls` 无活跃通话（或明确接受中断）；
4. 记录当前版本 `bin/cc`（或发布包），便于回滚。

升级步骤：

1. 停止服务：`systemctl stop opencc`；
2. 替换二进制；如本次版本涉及 schema 变更，按发布说明执行 schema 变更（见下）；
3. 启动服务：`systemctl start opencc`；
4. 检查 `/healthz`、`/readyz`、`/metrics`（如启用）；
5. 登录控制台检查：系统状态正常、节点已连接、分机注册恢复、队列/坐席可见；
6. 运行只读冒烟：`OPENCC_BASE_URL=https://<host> OPENCC_SMOKE_USERNAME=admin OPENCC_SMOKE_PASSWORD=... scripts/run-console-smoke.sh`；
7. 按需恢复新呼入，检查真实来电/坐席接听/CDR 写入。

回滚步骤：

1. 停止服务，恢复上一版本二进制；若新版本已执行不可逆 schema 变更，需要同时恢复
   数据库备份（因此升级前备份是前提）；
2. 启动并重复上面的健康检查与冒烟；
3. 回滚后旧版本会按自身逻辑处理数据；不确定时先在测试环境验证。

## CDR 存储后端与数据迁移

CDR 事实存储由 `cdr.backend` 在部署时二选一：

- `sql`：终态 CDR 事实写入主库（MySQL 或 PostgreSQL）的按月分区表；
- `clickhouse`：终态 CDR 事实写入 ClickHouse 的按月分区 `ReplacingMergeTree` 表。

CDR 写链路只归档**不可变终态事实**：活跃呼叫的中间快照写入主库检查点表
（`cdr_call_checkpoints` / `cdr_queue_attempt_checkpoints`），仅用于进程崩溃恢复；
呼叫结束时生成一次终态事实，先写本地 `cdr.writer.spool_dir`，再由异步 writer 幂等追加到
归档后端。SQL 与 ClickHouse 的事实表、flow steps 和工单分类注解表都按呼叫开始月份
（`call_month`）分区；完整月份到期后整分区删除，至少保留 5 年（`cdr.call_retention`
小于 5 年会被配置校验拒绝，0 表示默认 5 年）。

报表控制状态（小时桶、水位和租约）与坐席状态历史仍在主库；CDR 呼叫、排队和坐席活动
聚合结果存放在当前 CDR 后端（SQL 同库或 ClickHouse `report_bucket_rollups`），由报表
worker 从事实重算。工单分类仍以主库 `call_dispositions` 为事实源，ClickHouse 后端通过
`cdr_annotation_outbox` 异步投影到 `cdr_call_annotations` 供筛选。既有部署切换到
ClickHouse 前需注意：本版本不迁移旧报表桶与旧 CDR 明细。

**不支持不同 CDR 后端之间的数据迁移**，包括但不限于：

- `sql` → `clickhouse`；
- `clickhouse` → `sql`；
- SQL 主库之间的 CDR 数据复制；
- 运行时双写多个 CDR 后端。

切换 `cdr.backend` 只会改变之后新产生 CDR 的写入目标和查询来源，不会自动导出、转换、
复制或校验旧后端中的历史 CDR、legs、queue attempts、flow steps。切换后控制台和 CDR
查询接口只读取新后端，旧后端的历史明细不会出现在查询结果中；既有 MySQL/PostgreSQL
报表桶和汇总数据不会自动迁移或重新生成，ClickHouse 后端会从切换后的新事实重建报表。

因此：

- 新部署应在初始化前确定 CDR 后端，不要在已有历史数据的部署上直接切换后端；
- 如确需迁移历史 CDR，必须在停机维护窗口使用独立的一次性迁移工具完成导出、转换、
  导入和核对，该工具和流程不在当前支持范围内；
- 切换前必须自行备份旧后端数据，并确认业务可以接受旧 CDR 明细不再在线可查；
- 禁止配置多个后端同时写入，也不要把切换后端当作在线扩容或数据迁移手段。

## 备份与数据保留

- **数据库**：至少每日备份，升级/变更前手动备份；主库（MySQL/PostgreSQL）保存
  配置、权限、活跃呼叫检查点、报表桶/水位/租约、坐席状态历史和录音元数据；
  `cdr.backend=sql` 时 5 年 CDR 终态明细也在主库按月分区；`cdr.backend=clickhouse`
  时 CDR 终态明细、Flow 步骤、工单分类投影和 CDR 报表聚合在 ClickHouse，默认按
  `clickhouse.retention_years` + `retention_grace` 通过整月分区删除；主库和 ClickHouse
  必须成对备份；
- **录音文件**：`recording.root` 目录独立备份；保留策略开启后由后台任务删除文件
  并标记元数据为 `purged`，不会删除备份副本；
- **保留清理可观测**：`GET /api/v1/system/retention/status`（admin）或控制台系统状态页
  查看最近运行/成功时间、删除行数/文件数与错误；
- CDR 保留期是硬性下限（至少 5 年）；录音和坐席状态清理关闭（retention 为 0）时
  表/文件会持续增长，需要容量监控和人工归档。

## 监控与排障

基础检查：

```bash
curl -fsS http://127.0.0.1:32180/healthz
curl -fsS http://127.0.0.1:32180/readyz
curl -fsS http://127.0.0.1:32180/metrics   # 需启用 metrics 且来源在 allowed_cidrs 内
```

日志中关注：`config_reconcile_failures_total`、`gateway_reload_*`、`retention_*`、
`cdr_dropped_*`、节点恢复日志（`node_recovery_*`）、`console auth` 拒绝日志和请求 `request_id`。

控制台常见问题：

- **登录后立刻跳回登录页或刷新失败**：检查是否通过 HTTPS 访问、Nginx 是否保留
  `Host`、`http.trusted_proxies` 是否包含代理地址、`X-Forwarded-Proto=https` 是否传递；
  跨域部署需配置 `auth.console_cookie.allowed_origins`；
- **Cookie 未设置**：确认访问的是 `/console/` 同源部署；控制台登录走
  `/api/v1/auth/console/login`，不要把 API 和页面拆到不同域名；
- **WebSocket 一直重连**：Nginx 是否对 `/api/v1/events/ws` 转发 `Upgrade`/`Connection`；
  检查 `proxy_read_timeout`；浏览器控制台是否被代理剥离 CSP/连接；
- **多标签页被踢下线**：确认浏览器支持 Web Locks（Chrome/Edge/Safari/Firefox 新版均支持）；
  不要同时打开多个使用同一 refresh token 的非浏览器客户端；
- **`/console/` 显示“尚未构建控制台”**：当前二进制是 `make build` 产物，改用
  `make release` 或发布包；
- **录音显示“缺失/不可用”**：确认 `recording.enabled=true`、`recording.root` 在运行用户
  下可读、文件未被保留清理或外部移动；审计中可查下载/播放记录；
- **报表为空 / 数据截至时间较早**：报表只包含已结束整点小时并受 `data_until` 限制，
  当前小时不进入报表；确认查询时间范围、服务器系统时区（`date`/`TZ`）及响应
  `data_until`。若返回 `409 REPORT_RECOMPUTING`，表示迟到 final 事实正在重算对应
  历史桶，或历史回填尚未覆盖请求的旧时间范围，稍后重试即可；历史回填按
  最新小时向旧小时推进，期间可先查询最近已发布窗口；报表时区固定为服务器系统时区，API 不接受 `tz`；
- **配置保存后提示生效中**：写请求已成功提交，`/system/config/status` 返回
  `pending=true` 表示路由、队列或 gateway 仍在后台收敛；不要重复提交，在系统状态页
  观察 `pending`、`last_error` 和各 `*_applied_generation` 恢复。

## 非功能基线

- 前端构建产物预算（`npm run check:bundle`）：所有 JS/CSS gzip 合计 ≤ 1100 KB，
  单个 chunk gzip ≤ 320 KB。当前基线约 946 KB（最大 chunk `vendor` 约 282 KB）；
  新增依赖后如果超预算，应拆包或按路由懒加载；
- 控制台关键页面：登录后 `/monitor/realtime`、`/monitor/agent`、`/monitor/call`、`/report/operation`、`/route/flow`
  首屏在本地构建上应在秒级完成；大快照渲染和长列表分页应避免一次性渲染全量数据；
- 冒烟：每次发布前后运行 `scripts/run-console-smoke.sh`；完整人工验收见
  [console-acceptance.md](console-acceptance.md)。

## 已知限制（运维视角）

- 单实例、内存态：重启会丢失坐席登录/ACD 等待/监控会话，不支持优雅下线；
- schema 变更没有内置 migration 工具，需要发布流程管理；
- 事件不持久化、不回放，客户端重连后依赖快照恢复；
- 录音文件依赖共享存储，未内置对象存储加密/法律保留；
- 控制台登录/刷新限流为进程内令牌桶，重启后重置。

## 指标、直方图与告警基线

`GET /metrics` 除了 counter/gauge，还暴露关键路径的 Prometheus histogram
（`_bucket{le}`、`_sum`、`_count`）。指标是进程内累计，重启归零；告警以下方
规则为初始建议，压测/生产运行后按基线校准。完整交付语义和字段规范见
[observability.md](observability.md)。

常用查询示例：

```promql
# HTTP p99 延迟（按路由）
histogram_quantile(0.99,
  sum by (le, route) (rate(http_request_duration_seconds_bucket[5m])))
# ESL 命令 p95 与错误率
histogram_quantile(0.95,
  sum by (le, node, command) (rate(esl_command_duration_seconds_bucket[5m])))
sum(rate(esl_command_duration_seconds_count{result="error"}[5m]))
  / sum(rate(esl_command_duration_seconds_count[5m]))
# 事件分发滞后 p99（reader 收到 -> Runtime 处理）
histogram_quantile(0.99,
  sum by (le, node) (rate(esl_event_dispatch_delay_seconds_bucket[5m])))
# ACD 等待 p95
histogram_quantile(0.95,
  sum by (le, domain, queue_name) (rate(acd_wait_seconds_bucket[5m])))
```

建议的初始告警规则：

| 告警 | 条件示例 | 说明 |
|---|---|---|
| CDR 写失败/积压 | `increase(cdr_failed_total[5m]) > 0` 持续，或 `cdr_pending > 1000` 或 `cdr_flush_duration_seconds` p99 接近写超时 | DB 故障或写入饱和；final 会继续走 spool/重试 |
| 磁盘 spool 失败 | `increase(spool_failures_total[5m]) > 0` | 立即处理：必达事实的持久化保护失效 |
| 审计/录音元数据丢弃 | `increase(audit_dropped_total[5m]) > 0`、`increase(audit_write_failures_total[5m]) > 0`、`increase(recording_metadata_dropped_total[5m]) > 0` | 当前为尽力而为事实，需调整容量或 DB 健康 |
| 节点事件滞后 | `esl_event_dispatch_delay_seconds` p99 > 1s，或 `node_recovery_*` 增加 | Runtime 锁竞争、事件洪峰或节点异常 |
| ESL 命令错误 | `esl_command_duration_seconds_count{result!="ok"}` 比例 > 1% | FreeSWITCH/网络异常 |
| 配置未收敛 | `config_reconcile_failures_total` 增加，或 `/api/v1/system/config/status` 长时间 `pending=true` | 配置协调失败（队列/gateway 未应用） |
| 报表 rollup 滞后 | `report_rollup_lag_seconds > 300` 或 `report_rollup_backlog_total` 增加 | 报表查询会返回 409 重算中 |
| 推送慢客户端 | `push_slow_clients_closed_total` 持续增加 | 客户端消费能力不足或网络问题 |

## 测试数据库

集成测试通过环境变量选择后端；未设置 DSN 时相关测试会跳过。

```bash
# MySQL（覆盖控制面 + SQL CDR）
OPENCC_TEST_DRIVER=mysql \
OPENCC_TEST_DSN='opencc:opencc@tcp(127.0.0.1:3306)/opencc_test?charset=utf8mb4&parseTime=true&loc=Local' \
  go test -p 1 ./internal/store ./internal/cdr/... -count=1

# PostgreSQL（空库首次启动会创建 5 年历史 + 3 个月未来月度分区，耗时较长）
OPENCC_TEST_DRIVER=postgres \
OPENCC_TEST_DSN='host=127.0.0.1 user=opencc password=opencc dbname=opencc_test port=5432 sslmode=disable TimeZone=Asia/Shanghai' \
  go test -p 1 ./internal/store ./internal/cdr/... -count=1

# ClickHouse（CDR 事实后端）
OPENCC_CH_TEST_DSN='clickhouse://opencc:opencc@127.0.0.1:9000/opencc?dial_timeout=5s&read_timeout=30s' \
OPENCC_CH_TEST_DATABASE=opencc \
  go test -p 1 ./internal/store ./internal/cdr/... -count=1
```

PostgreSQL 测试需使用独立空库或清理 schema 后运行；`TimeZone` 应与运行环境本地时区一致。
