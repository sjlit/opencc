# opencc

轻量 CTI 核心服务。

当前状态：阶段 0–5 已完成。Web 控制台（Vue 3 + Element Plus + Vue Flow）
通过 `go:embed` 内嵌在单二进制中，由 `/console/` 提供，覆盖实时运营监控、呼叫
控制、监听/耳语/强插、CDR/报表/大屏、配置管理与流程可视化编排；录音元数据与
受控播放/下载、坐席状态历史、保留清理和 CSP/Cookie 安全头已接入。交付侧提供
Playwright E2E、只读冒烟脚本、发布工作流和部署/验收文档：
[docs/web-console.md](docs/web-console.md)、
[docs/operations.md](docs/operations.md)、
[docs/console-acceptance.md](docs/console-acceptance.md)。

可靠性底座（心跳、重连对账、原子快照、完整 leg
历史）、呼叫控制 API（Originate/Hangup/Transfer/Hold/Mute）、分机控制 API
、CDR 异步落库与查询/超时清理、`/fs/xml` opencc entry dialplan 和 MySQL directory、MySQL flows 和 FlowActor
基础节点、Go 托管的设备 originate+bridge 转接、queue/ACD MVP、统一设备/坐席
状态已落地。API 只使用 User 和 Device 两个实体：`extension` 不再是独立实体，
它就是 `device.number`；`agent` 只是 `user.role=agent` + 运行时 ACD 状态。
分机/API/流程/CDR 已按 domain 隔离；业务接口不再在路径中携带
domain，统一使用 JWT 登录账号绑定的 domain。设备控制使用
`/api/v1/devices/{number}/...`，坐席账号绑定 `primary_device_number` 后可使用
`/api/v1/me/device/*` 和 `/api/v1/me/agent/*` 自服务接口。WebSocket 实时事件推送
（一次性 ticket、动态订阅/退订、状态快照 + 增量、通话分配/接听/挂断、坐席状态和
排队电话明细）已接入，事件 Broker 以接口抽象并默认使用内存实现，详见
[docs/api.md](docs/api.md) 的“事件推送（WebSocket）”。ACD 登录/暂停通过
`/api/v1/users/{id}/agent/*` 或 `/api/v1/me/agent/*` 管理，运行时状态统一由
`telephony.DeviceRegistry` 持有。队列定义和成员
已落 MySQL（按 domain 严格隔离），flow 只引用队列名；等待音乐已接入
（默认 `local_stream://default`，可按队列配置），TTS 排位播报已接入
（`tts_commandline` + 模板）；流程 revision/publish/rollback/validate（typed lint + fallback）与 flow-runs 查询
和 inbound route 已接入，
分机 SIP 注册状态、设备 CRUD、动态 directory、trunk/outbound route、动态
`sofia.conf` gateway、配置快照和队列实时状态 API 已接入。CDR 已扩展为
`cdr_calls` + `cdr_legs` + `cdr_queue_attempts` + `cdr_flows`，主单区分系统
应答和首次坐席应答，leg 记录 role/queue/recording id；坐席 bridge 录音已接入，
默认关闭，录音文件按约定路径存放。

> 当前生产支持边界见 [docs/deployment-boundaries.md](docs/deployment-boundaries.md)：
> 推荐部署形态是单 opencc + 单 FreeSWITCH 节点；只支持维护窗口重启；
> ESL 重连只做存在性对账和孤儿清理；多节点由后续 Kamailio 前置方案处理。

domain 与 node 的关系：

- 配置上一个 domain 可以跨多个 FreeSWITCH 节点，但当前生产边界是单节点；
  多节点直连仅用于开发/测试，ACD、监控、转接不承诺跨节点；
- 一个 Call 只在一台 FreeSWITCH 上；
- 当前禁止跨 domain 转接；
- 未配置 `telephony.domains` 时为单 domain 模式，所有节点通用。

安全默认值：

- `/api/v1/*` 只接受 Bearer JWT；`auth.jwt.secret` 必填且至少 32 字节；
- 业务权限按角色限制：admin 管配置/用户/审计，supervisor 管监控和呼叫控制，
  agent 只能操作自己绑定的分机；
- 首次启动必须通过 `auth.bootstrap` 创建管理员；`users` 表非空后该配置被忽略，创建后可删除整个 bootstrap 段；
- access token 默认 15 分钟，refresh token 默认 7 天并在服务端可撤销；
- 登录/刷新默认限流（`auth.login_rate_limit`），超限返回 `429 RATE_LIMITED`；
  过期 session 由后台 janitor 清理，不在登录路径执行全表删除；
- 部署在 Nginx/网关后时配置 `http.trusted_proxies`；未配置时只使用 TCP 对端
  地址，`X-Forwarded-For` 不会被信任；
- `debug.enabled` 默认 false，调试 ESL API 不注册；
- `fsxml.enabled` 默认 false，阶段 2 实现 provider 后再开启；启用时必须配置
  `fsxml.allowed_cidrs`，或显式设置 `fsxml.allow_all: true`（仅本地开发）；
- `freeswitch.allow_no_nodes` 默认 false，避免无节点时服务仍然报告 ready；
- `metrics.enabled` 默认 false；启用时必须配置 `metrics.allowed_cidrs`，或显式
  `metrics.allow_all: true`（仅内网）；
- 配置使用严格 YAML 解析，拼错的配置项会直接启动失败。

ESL 重连处理：

每次 ESL reader 重连都会立即查询该节点的 `show channels as json`，并绕过
`telephony.reconcile_grace` 做一次强制对账，不等待 30 秒周期任务。重连只做
“存在性对账 + 孤儿清理”，不会回放断线期间丢失的 ANSWER/BRIDGE/UNBRIDGE/HOLD
事件（详见 [docs/deployment-boundaries.md](docs/deployment-boundaries.md)）：

- 本地 Call 的 active leg 在远端不存在时，合成 `CHANNEL_DESTROY`；由本次重连
  清理关闭的 Call 记为 `NODE_RECONNECT`（如果 primary 在断线前已经正常结束，
  可能保留原结束原因）；
- 对已经消失的 leg 不再发送 `uuid_kill`；仍然存在、且仍属于本地 Call 的
  channel 不会因为这次重连被挂断；
- 该节点的 SIP 注册随后重新同步。

断线窗口内产生的孤儿通道：

如果某个 channel 在 ESL 断线期间创建，且不属于本地任何 Call 的 leg，
opencc 无法为它恢复 Flow/ACD，由 `freeswitch.reconnect.orphan_policy` 处理：

- `alert`：只记录日志和指标；
- `hangup`：挂断这些孤儿通道，原因 `ORPHAN_RECOVERY`；
- `ignore`：忽略。

注意：这里的“断线窗口”是**任意 ESL 断线窗口**，不区分 opencc 网络抖动和
FreeSWITCH 重启。也就是说，opencc 网络抖动期间进入 FS、但 opencc 没收到
`CHANNEL_CREATE` 的呼叫也会被视为孤儿；如果只希望在 FreeSWITCH 重启时清理，
需要额外的实例身份判断（例如 `Core-UUID`）或人工操作。

时间窗口：

- `orphan_lookback`：从断线前最后一次事件向前回看，吸收事件丢失；
- `orphan_settle`：重连前的静默窗口，最小 `1s`（`created_epoch` 只有秒级
  精度）；重连后新建的 channel 不会被误杀。

```yaml
freeswitch:
  reconnect:
    orphan_policy: alert   # alert | hangup | ignore
    orphan_lookback: 5s
    orphan_settle: 2s      # 最小 1s
```

上述清理只在 **ESL reader 重连** 时执行：

- opencc 首次启动或崩溃后重启时，不会自动清理 FreeSWITCH 上已有的通道；
- 启动阶段只同步 SIP 注册；
- 如果需要在崩溃重启后清理存量/孤儿通道，应额外增加启动清理策略或人工处理。

重启与升级：

当前版本只支持 **维护窗口重启**：收到 SIGTERM/SIGINT 后会关闭 Call Actor，
仍活跃的 leg 会被标记 `force_close` 并向 FreeSWITCH 发送挂断，正在进行的
通话会中断；ACD 等待者、坐席登录状态、监控会话和内存统计都会丢失。
启动时不会接管 FreeSWITCH 上已经存在的通话。不提供优雅下线或滚动升级，
详见 [docs/deployment-boundaries.md](docs/deployment-boundaries.md)。

## Web 控制台

仓库 `web/` 下是 Vue 3 管理后台源码，构建产物通过 `go:embed` 内嵌进单二进制，
由 opencc 在 `/console/` 提供。当前已包含实时总览、坐席监控与操作、排队电话、
通话列表/详情/控制、监听/耳语/强插会话管理（admin/supervisor），以及 CDR/排队记录/
流程运行查询、用户/设备/队列/Trunk/路由/流程配置管理和审计日志（admin）。
流程配置支持画布可视化编排：节点面板、连线、动态参数表单、自动布局、校验
定位、画布/JSON 双向切换。（Vue Flow + dagre）

```bash
# 开发：终端 1 启动 opencc，终端 2 启动 Vite（代理 /api 到 32180）
make web-dev

# 构建带控制台的单二进制
make release        # 等价于 make web-build + go build -tags console

# 前端检查与浏览器 E2E
make web-check      # lint + type-check + unit test
make web-e2e-install  # 首次安装 Chromium
make web-e2e        # 构建 + Playwright UI E2E

# 对运行中的实例做只读冒烟（可加 OPENCC_SMOKE_BROWSER=1 跑真实浏览器）
OPENCC_SMOKE_PASSWORD=... make smoke-console

# 打 tag 发布单个带控制台的二进制
# git tag v0.1.0 && git push origin v0.1.0
```

`make build` 仍然是不依赖 Node 的 Go-only 构建，此时 `/console/` 显示占位页。
控制台开发、鉴权、目录约定和 Nginx 反代说明见
[docs/web-console.md](docs/web-console.md)；生产部署、升级回滚、备份和排障见
[docs/operations.md](docs/operations.md)；发布前人工验收矩阵见
[docs/console-acceptance.md](docs/console-acceptance.md)。

## 技术栈

- Go 1.27.1
- `net/http` / JSON
- MySQL（本地开发使用 192.168.9.199 的 MariaDB 12.3.3）
- 不使用 aeus / gRPC / protobuf / NATS / Redis

## 运行

```bash
cp configs/config.example.yaml configs/config.local.yaml
# 修改 DSN、FreeSWITCH 节点、JWT secret 和 bootstrap 管理员
OPENCC_CONFIG=configs/config.local.yaml go run ./cmd/cc
```

默认 HTTP 端口：`32180`。

domain 路由在 `telephony` 配置：

```yaml
telephony:
  default_domain: "a.example.com"
  domains:
    - name: "a.example.com"
      nodes: ["fs1", "fs2"]
    - name: "b.example.com"
      nodes: ["fs2"]
```

配置了多个节点时，Originate 需要显式指定 `node`；未配置 `domains` 时是
单 domain 模式，所有节点通用。

健康检查：

```bash
curl http://127.0.0.1:32180/healthz
curl http://127.0.0.1:32180/readyz
curl http://127.0.0.1:32180/metrics
```

系统状态：

```bash
TOKEN=$(curl -s -X POST http://127.0.0.1:32180/api/v1/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"admin12345"}' | jq -r .data.access_token)

curl -H "Authorization: Bearer $TOKEN" http://127.0.0.1:32180/api/v1/system/status
```

并发压测需要真实 FreeSWITCH 和已注册的 pjsua 分机，默认不进入 CI：

```bash
OPENCC_LOADTEST_USERNAME=admin OPENCC_LOADTEST_PASSWORD=admin12345 \
OPENCC_LOADTEST_DOMAIN=ssa.dialme.cn make loadtest
```

参数、场景和清理说明见 `test/load/README.md`。

需要验证真实 SIP 信令（REGISTER/INVITE/407 Digest/ACK/BYE/RTP）时使用 SIPp：

```bash
SIPP_PASS='...' SIPP_CALLS=50 SIPP_CONCURRENCY=50 SIPP_RATE=10 \
make sipp
```

场景、安装方式和前置路由配置见 `test/sipp/README.md`。

## 目录

```text
cmd/cc                 启动入口
internal/app           应用装配
internal/config        配置加载
internal/httpapi       HTTP 路由与中间件
internal/auth          JWT 认证、密码、用户会话
internal/esl           FreeSWITCH ESL 客户端
internal/events        事件契约、Filter、Broker 接口与内存实现
internal/events/source 通话/坐席状态/排队电话事件生产者
internal/push          动态订阅 Hub、聚合、WebSocket 协议与 ticket
internal/telephony     Call Actor 与事件路由
internal/ivr           IVR（阶段 2）
internal/acd           ACD（阶段 2）
internal/cdr           CDR（阶段 3）
internal/fsxml         FreeSWITCH XML 配置接口
internal/store         GORM 存储层（MySQL / PostgreSQL）
internal/logger        日志
internal/version       版本
configs                配置示例
scripts                辅助脚本（含 run-console-smoke.sh）
deploy/                Nginx / systemd / Dockerfile 示例
web/                   Vue 3 控制台源码与 Playwright E2E
docs/web-console.md    控制台开发、鉴权、实时与路由约定
docs/operations.md     部署、升级回滚、备份、监控与排障
docs/console-acceptance.md  发布前人工验收清单
```

## 数据库

存储层使用 GORM。`database.driver` 支持 `mysql` 和 `postgres`。
`database.auto_migrate` 默认关闭；开发期在 `configs/config.local.yaml`
中设为 `true`，启动会按 `internal/store/model` 中的模型自动建表，
并写入默认 flow。关闭该开关后，启动只连接数据库，不修改 schema。

> AutoMigrate 只创建或补充表结构，不会删除已移除的列或索引。开发期修改模型后，
> 如果字段/索引需要收缩，直接删除数据库并重启，让 AutoMigrate 从空库重建。

`auth_sessions.user_id` 和 `queue_members.queue_id` 使用数据库级外键，
删除用户或队列时由 `ON DELETE CASCADE` 清理关联行。

PostgreSQL 示例：

```yaml
database:
  driver: postgres
  dsn: "host=127.0.0.1 user=opencc password=opencc dbname=opencc port=5432 sslmode=disable TimeZone=UTC"
  auto_migrate: true
```
