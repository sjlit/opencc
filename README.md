# opencc

轻量 CTI 核心服务。

当前状态：阶段 0–5 已完成。Web 控制台（Vue 3 + Element Plus + Vue Flow）
通过 `go:embed` 内嵌在单二进制中，由 `/console/` 提供，覆盖坐席工作台
（来电弹屏、DTMF、盲转/咨询转接、结果码与话后小结）、实时运营监控、呼叫控制、
监听/耳语/强插、CDR/报表/大屏、配置管理（含日历、号码名单、结果码）与流程
可视化编排；录音元数据与受控播放/下载、坐席状态历史、保留清理和 CSP/Cookie
安全头已接入。交付侧提供
Playwright E2E、只读冒烟脚本、发布工作流和部署/验收文档：
[docs/web-console.md](docs/web-console.md)、
[docs/operations.md](docs/operations.md)、
[docs/console-acceptance.md](docs/console-acceptance.md)。

可靠性底座（心跳、节点 clean-slate 恢复、原子快照、完整 leg
历史）、呼叫控制 API（Originate/Hangup/Transfer/Hold/Mute）、分机控制 API
、CDR 异步落库与查询/超时清理、`/fs/xml` opencc entry dialplan 和 MySQL directory、MySQL flows 和 FlowActor
基础节点、Go 托管的设备 originate+bridge 转接、queue/ACD MVP、统一设备/坐席
状态已落地。API 只使用 User 和 Device 两个实体：`extension` 不再是独立实体，
它就是 `device.number`；坐席资格由 `user.acd_enabled` + 运行时 ACD 状态决定，不再依赖角色名。
分机/API/流程/CDR 已按 domain 隔离；业务接口不再在路径中携带
domain，统一使用 JWT 登录账号绑定的 domain。设备控制使用
`/api/v1/devices/{number}/...`，坐席账号绑定 `primary_device_number` 后可使用
`/api/v1/me/device/*` 和 `/api/v1/me/agent/*` 自服务接口。WebSocket 实时事件推送
（一次性 ticket、动态订阅/退订、按批次版本化的状态快照 + 增量、通话分配/接听/
挂断、坐席状态和排队电话明细、按角色过滤和 session 失效关闭）已接入；状态投影由
业务 owner 主动推送，不再轮询生成，详见
[docs/api.md](docs/api.md) 的“事件推送（WebSocket）”。ACD 登录/暂停通过
`/api/v1/users/{id}/agent/*` 或 `/api/v1/me/agent/*` 管理，运行时状态统一由
`telephony.Manager` 的 Runtime 状态持有。队列定义和成员
已落 MySQL（按 domain 严格隔离），flow 只引用队列名；等待音乐已接入
（默认 `local_stream://default`，可按队列配置），TTS 排位播报已接入
（`tts_commandline` + 模板）；流程 revision/publish/rollback/validate（typed lint + fallback）与 flow-runs 查询
和 inbound route 已接入，
分机 SIP 注册状态、设备 CRUD、动态 directory、trunk/outbound route、动态
`sofia.conf` gateway、配置快照和队列实时状态 API 已接入；ACD 支持 `longest_idle_agent`、
`round_robin`、`fewest_calls`、`least_talk_time`、`random` 策略及 `priority` 优先排队；
咨询转接、释放坐席回队（`wait_bridge_end @released`）、结果码/话后小结、日历路由
（`schedule`）和号码名单（`in_list` + CSV 导入导出）也已接入。CDR 已扩展为
`cdr_calls` + `cdr_legs` + `cdr_queue_attempts`，主单区分系统
应答和首次坐席应答，leg 记录 role/queue/recording id；流程节点执行事实统一存
`flow_run_steps`（observability/审计，不参与流程恢复），坐席 bridge 录音已接入，
默认关闭，录音文件按约定路径存放。

> 当前生产支持边界见 [docs/deployment-boundaries.md](docs/deployment-boundaries.md)：
> 推荐部署形态是单 opencc + 单 FreeSWITCH 节点；只支持维护窗口重启；
> 启动、ESL 重连或事件入口异常时采用 clean-slate 恢复：先挂断节点上的存量
> 通道并清空本地状态，再重新开放节点；多节点由后续 Kamailio 前置方案处理。

domain 与 node 的关系：

- 配置上一个 domain 可以跨多个 FreeSWITCH 节点，但当前生产边界是单节点；
  多节点直连仅用于开发/测试，ACD、监控、转接不承诺跨节点；
- 一个 Call 只在一台 FreeSWITCH 上；
- 当前禁止跨 domain 转接；
- 未配置 `telephony.domains` 时为单 domain 模式，所有节点通用。

安全默认值：

- `/api/v1/*` 只接受 Bearer JWT；`auth.jwt.secret` 必填且至少 32 字节；
- 业务权限按权限码控制：页面权限由页面路径推导，操作权限与接口一一对应；
  共享操作（如监听/耳语/强插/停止监听）只定义一个权限码并在多个页面复用；
  角色由角色管理界面配置，没有内置默认权限或角色名特权；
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

节点恢复与 ESL 重连处理：

节点在 `starting/recovering` 阶段不会接收事件、控制命令或 ACD 分配，`/readyz`
返回 `503 NODE_RECOVERING`；启用 `/fs/xml` 时，opencc 管理的 dialplan 在恢复
期间返回挂断，避免新呼叫进入正在清理的节点。

以下情况会触发 clean-slate 恢复：

- opencc 进程启动；
- ESL reader 断线重连；
- 事件入口无法在超时内提交，或设备绑定出现无法收敛的冲突；
- 节点状态巡检发现已就绪节点断开。

恢复流程：

1. 关闭该节点本地 Call，释放设备绑定、预留和 ACD assignment；
2. 查询 `show channels as json`，挂断该节点上的所有 channel（原因
   `ORPHAN_RECOVERY`）；
3. 持续轮询直到连续静默窗口内 channel 列表为空；期间新出现的通道继续清理；
4. 重新同步 SIP 注册，确认节点连接正常后切回 `ready`。

恢复失败时节点保持 `recovering`，`/readyz` 不就绪并持续重试，不会带着半份
状态开放流量。启动时数据库中遗留的未完成 CDR、leg 和 queue attempt 会标记为
`interrupted`。详见 [docs/deployment-boundaries.md](docs/deployment-boundaries.md)。

重启与升级：

当前版本只支持 **维护窗口重启**：收到 SIGTERM/SIGINT 后会关闭 Runtime 中的活跃 Call，
仍活跃的 leg 会被标记 `force_close` 并向 FreeSWITCH 发送挂断，正在进行的
通话会中断；ACD 等待者、坐席登录状态、监控会话和内存统计都会丢失。
启动时不会接管 FreeSWITCH 上已经存在的通话，而是先挂断存量通道再开放节点。
不提供优雅下线或滚动升级，详见 [docs/deployment-boundaries.md](docs/deployment-boundaries.md)。

## Web 控制台

仓库 `web/` 下是 Vue 3 管理后台源码，构建产物通过 `go:embed` 内嵌进单二进制，
由 opencc 在 `/console/` 提供。当前已包含坐席工作台（`/workspace`）、实时总览、坐席监控与操作、排队电话、
通话列表/详情/控制、监听/耳语/强插会话管理（admin/supervisor），以及 CDR/排队记录/
流程运行查询、用户/设备/队列/结果码/Trunk/路由/流程/日历/号码名单配置管理和审计日志（admin）。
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
OPENCC_LOADTEST_DOMAIN=test.local make loadtest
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
internal/telephony     Runtime 状态机与事件路由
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
中设为 `true`，启动会按 `internal/store/model` 中的模型自动建表；默认 flow
由应用启动时为配置的 domain 初始化。关闭该开关后，启动只连接数据库，不修改 schema。

> AutoMigrate 只创建或补充表结构，不会删除已移除的列或索引。当前 schema 使用
> `domains` 表及各表外键/唯一约束（包括 `users`、`devices`、`queues`、`queue_members`、
> `flows` 等）；开发期修改模型后应直接清空数据库并重启，让 AutoMigrate 从空库重建
> （可用 `scripts/reset-dev-db.sh --yes`），不要依赖旧库自动补齐约束。

`auth_sessions.user_id`、`queue_members.(domain, queue_id)` 和
`queue_members.(domain, user_id)` 使用数据库级外键；删除用户或队列时由
`ON DELETE CASCADE` 清理关联行。

PostgreSQL 示例：

```yaml
database:
  driver: postgres
  dsn: "host=127.0.0.1 user=opencc password=opencc dbname=opencc port=5432 sslmode=disable TimeZone=UTC"
  auto_migrate: true
```
