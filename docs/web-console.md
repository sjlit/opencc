# Web 控制台

opencc 自带一个 Vue 3 管理后台，源码在仓库根目录的 `web/` 下，构建产物通过
`go:embed` 内嵌进 opencc 二进制，由 opencc 自己在 `/console/` 提供。

当前已包含（阶段 0 + 阶段 1 + 阶段 2 + 阶段 3）：

- 基础设施：登录 / 登出 / 刷新 token / 修改密码，角色感知布局与路由守卫，
  系统状态页，开发、单测、CI、单二进制构建链路；
- 运营监控：
  - `/realtime` 实时总览：坐席/队列/等待/通话/监听摘要，队列实时统计，
    排队电话，最近 `call.*` 事件流；
  - `/agents` 坐席监控：WS 实时坐席状态、分机注册、当前分配、统计、详情抽屉；
  - `/agents` 坐席操作：登录（选择分机）、暂停（原因）、恢复、登出；活跃通话可
    直接发起监听；
  - `/queues` 排队电话：各队列状态卡片 + 等待明细（本地计时、最大等待进度）；
  - `/calls` 通话列表：筛选（节点/分机/用户）、分页、发起呼叫、挂断；
  - `/calls/:node/:callId` 通话详情：leg 明细、保持/静音/转接/挂断、
    监听会话状态与停止入口；
  - `/monitors` 监听会话：创建（按分机或 Call ID）、模式切换
    （listen / whisper / barge）、停止、包含最近结束会话。

阶段 2 新增：

- 记录查询（admin / supervisor）：
  - `/cdr` 通话记录：时间范围/节点/方向/状态/号码/坐席等筛选与分页；
  - `/cdr/:node/:callId` 通话记录详情：主单、leg、排队尝试、流程执行；
  - `/cdr/queue-attempts` 排队记录：时间/节点/队列/结果/接听分机筛选与分页；
  - `/flow-runs` 流程运行：最近 N 条查询与运行统计；
  - `/flow-runs/:runId` 流程运行详情：状态、变量、节点执行步骤；
- 配置中心（仅 admin）：
  - `/config/users` 用户管理：CRUD、角色、绑定分机、ACD/启用状态、改密；
  - `/config/devices` 设备管理：CRUD、SIP 密码（编辑留空保留）、注册状态；
  - `/config/queues` 队列管理：完整参数与成员/Penalty 编辑（保存时提交完整定义）；
  - `/config/trunks` Trunk 管理：peer/register/remote_register 动态表单、状态查询；
  - `/config/inbound-routes` 呼入路由：destination + 流程/版本 + enabled；
  - `/config/outbound-routes` 呼出路由：前缀/位数/trunk/主叫模式配置；
  - `/config/flows`、`/config/flows/:flowId` 流程管理（阶段 3 起为画布可视化编排）：
    节点面板/画布拖拽连线、按节点类型动态渲染参数表单、结果出线口与分支、
    变量/导出/入口/兜底设置、自动布局、撤销重做、校验错误定位到节点/字段/连线、
    画布与 JSON 双向切换、保存新版本、发布/回滚；
- 系统：`/audit-logs` 审计日志筛选、分页与详情抽屉（仅 admin）。

默认落地页：admin / supervisor 进入 `/realtime`，agent 进入 `/dashboard`
（运营页面仅 admin 和 supervisor 可见；配置中心和审计日志仅 admin 可见）。

## 技术栈

- Vue 3 + TypeScript + Vite
- Element Plus + `@element-plus/icons-vue`
- Vue Flow + dagre（流程可视化画布与自动布局）
- CodeMirror 6（流程 JSON 编辑）
- Pinia + Vue Router + Axios
- Vitest + Vue Test Utils + jsdom
- ESLint 9 flat config + `vue-tsc`

## 本地开发

需要 Node 22+ 和 npm。

```bash
# 终端 1：启动 opencc（默认端口 32180）
OPENCC_CONFIG=configs/config.local.yaml go run ./cmd/cc

# 终端 2：启动 Vite 开发服务器
make web-dev
# 或 cd web && npm run dev
```

打开 `http://127.0.0.1:5173/console/`。Vite 会把 `/api`（包括
`/api/v1/events/ws` WebSocket）代理到 `http://127.0.0.1:32180`。

首次拉取依赖：`cd web && npm ci`。

## 构建与内嵌

构建分两种模式，避免未装 Node 的环境无法编译 Go：

| 命令 | 产物 | 控制台内容 |
|---|---|---|
| `make build` | `bin/cc` | 占位页（提示尚未构建控制台） |
| `make release` | `bin/cc` | 真实前端（`web/dist` 内嵌） |

实现方式：

- `web/embed_placeholder.go`（默认构建）嵌入 `web/placeholder/index.html`；
- `web/embed_console.go`（`-tags console`）嵌入 `all:dist`；
- 两个文件都提供 `web.Assets() fs.FS`，由 `internal/app` 注入
  `httpapi.Deps.Console`；
- `make release` 先执行 `make web-build`（`npm ci && npm run build`），再带
  `-tags console` 编译。

`web/dist` 不提交到仓库。CI 的 `web` job 会执行 lint、类型检查、单测、构建，
并用 `make release` 验证内嵌产物。

### 常用前端命令

```bash
cd web
npm run dev          # Vite 开发服务器
npm run lint         # ESLint
npm run type-check   # vue-tsc --noEmit
npm run test:unit    # Vitest
npm run build        # 类型检查 + 构建到 web/dist
```

`make web-check` 依次执行 lint、type-check、test:unit。

## 路由与静态服务

`internal/httpapi/console.go` 负责 `/console/`：

- `GET /console/`：命中静态文件则直接返回；
- 未命中且不带扩展名 / 不在 `static/` 下 → 回退 `index.html`（SPA 路由刷新可用）；
- `GET /console/static/*`：带 hash 的产物，`Cache-Control: public, max-age=31536000, immutable`；
- `index.html`：`Cache-Control: no-cache`；
- `GET /console`、`GET /` → 302 到 `/console/`；
- 响应带 `X-Content-Type-Options: nosniff`、`Referrer-Policy`、`X-Frame-Options: DENY`；
- 不拦截 `/api/v1/*`、`/fs/xml`、`/internal/*`、`/healthz`、`/readyz`、`/metrics`。

Vite 的 `base` 固定为 `/console/`，前端路由使用
`createWebHistory('/console/')`。

## 鉴权约定

- 登录接口：`POST /api/v1/auth/login`；
- access token 只保存在内存（Pinia store），刷新 token 保存在
  `localStorage` 的 `opencc.console.refresh_token`；
- 请求头由 `web/src/apis/request.ts` 自动注入 `Authorization: Bearer`；
- 收到 401 时调用 `refreshAccessToken()`：
  - 同页并发请求共享一个刷新 promise；
  - 跨标签页用 `navigator.locks` 串行化（refresh token 每次刷新都会轮换，
    重放旧 token 会撤销全部 session）；
  - 刷新成功持久化新 refresh token 并重试原请求一次；
  - 刷新失败清理本地会话并跳转登录页（带 `redirect` 参数）；
- 路由守卫在进入受保护页面前调用 `auth.restore()`：有 refresh token 时先静默
  刷新，再请求 `/auth/me`；
- 角色通过 `route.meta.roles` 控制，权限不足跳 `/403`；后端仍是最终权威；
- 登出调用 `POST /api/v1/auth/logout`，即使请求失败也会清理本地会话。

## 实时事件（WebSocket）

前端通过现有事件接口建立单向推送连接，命令仍走 REST：

```text
POST /api/v1/events/tickets        → 30 秒一次性 ticket
WS   /api/v1/events/ws?ticket=...  → ack / snapshot / delta / event / error
```

- 后端连接管理、ticket 和协议见 `docs/api.md` 的“事件推送（WebSocket）”；
- 每个标签页独占一条连接，由 `web/src/realtime/client.ts` 管理：
  - 断线后指数退避重连（1s → 2s → 4s … 上限 15s，加 jitter），
    每次重连都重新申请 ticket；
  - 浏览器 `online` / 页面重新可见时立即尝试重连；
  - 重连成功后自动重发当前有效订阅；
  - 登出或布局卸载时停止连接并清空内存状态；
- 订阅由 `web/src/stores/realtime.ts` 按 id 做引用计数管理：
  - `agents-live`：`device.state.changed`，`interval_ms=1000`；
  - `waiting-live`：`queue.waiting.changed`，`interval_ms=1000`；
  - `call-events`：`call.*`（实时逐条事件）；
- 状态合并规则（`web/src/realtime/reducers.ts`）：
  - `snapshot` 永远全量替换（包括服务重启后 revision 变小的情况）；
  - `delta` 仅当 `revision` 大于已应用版本才应用，`upsert` 按 key 覆盖，
    `remove` 删除 key；
  - 坐席 key 为 `user_id`，排队 key 为 `call_id`；
  - 通话事件按事件 `id` 去重，最多保留最近 100 条；
- 顶栏显示连接徽标（实时已连接 / 实时连接中 / 实时重连中 / 实时未连接）；
  断线时内容区顶部显示“数据可能不是最新”的提示条，重连后由 snapshot 覆盖恢复。

### 刷新策略

没有 WS 推送的数据使用可见性感知的短轮询（`web/src/composables/usePolling.ts`）：
页面隐藏时暂停、恢复可见立即刷新，请求串行不重叠，卸载时清理。

| 数据 | 来源 | 刷新方式 |
|---|---|---|
| 坐席状态 | WS `device.state.changed` | snapshot + delta（1s 聚合）；初始化前回退 `/agents` |
| 排队明细 | WS `queue.waiting.changed` | snapshot + delta（1s 聚合） |
| 队列实时统计 | `GET /queues/{name}/state` | 进入页面拉取 + 约 3s 轮询 |
| 活跃通话列表 | `GET /calls` | 进入页面拉取 + `call.*` 事件 debounce 刷新 + 5s 兜底轮询 |
| 通话详情 | `GET /calls/{id}?node=` | 进入页面拉取 + 相关事件触发 + 3s 兜底轮询 |
| 监听会话 | `GET /monitors` | 进入页面拉取 + 约 2s 轮询（操作后立即刷新） |
| 设备/队列定义 | `GET /devices`、`GET /queues` | 进入页面拉取 + 手动刷新 |

已知限制：

- 服务端暂无全量 Call 快照推送，通话列表/详情依赖事件触发 + 轮询兜底；
- 监听会话无推送事件，模式切换和结束状态最多约 2 秒后才在页面反映
  （话机上 DTMF 切换同理）；
- `GET /agents` 只返回当前运行时注册过的坐席；完整的 ACD 坐席目录来自
  `device.state.changed` 快照（默认 `logged_out`）；
- 事件无持久化与回放；断线期间丢失的事件在重连后通过 snapshot 恢复状态，
  但不会补发 `call.*` 事件流。

## 目录约定

```text
web/src/
├─ apis/          # request.ts、session.ts、按业务域拆分的 API 模块与类型
├─ realtime/      # WS 协议解析、重连客户端、状态归并纯函数、订阅频道常量
├─ composables/   # usePolling、useNow 等组合式工具
├─ stores/        # Pinia store（auth、realtime、configStatus）
├─ router/        # 路由表 + 守卫 + meta.title / meta.roles
├─ layouts/       # DefaultLayout（侧边栏分组、WS 状态徽标、断线提示、改密、退出）
├─ views/         # 页面，按功能域分目录（realtime/agents/queues/calls/monitors/
│                 #   cdr/flow-runs/config/audit/...；config/flow-editor 为流程画布组件）
├─ components/    # 可跨页面复用的组件（MonitorCreateDialog、JsonEditor、
│                 #   ConfigReloadBanner）
├─ utils/         # 格式化、状态标签、错误码文案、时间范围、配置写入/错误分类等纯函数
└─ styles/        # 全局样式
```

## 新增 API 模块与页面

1. 在 `web/src/apis/types.ts` 补充响应类型（与 `docs/api.md` 对齐）；
2. 新建 `web/src/apis/<domain>.ts`，使用 `http.get/post/put/delete`；
3. 在 `web/src/views/<domain>/` 新建页面组件；
4. 在 `web/src/router/index.ts` 注册路由，填写 `meta.title`，必要时填写
   `meta.roles`（如 `['admin']` 或 `['admin', 'supervisor']`）；
5. 在 `web/src/layouts/DefaultLayout.vue` 的菜单中增加入口；
6. 需要实时数据时优先复用 `useRealtimeStore` + `realtime/channels.ts` 的频道
   约定；新增订阅 id 时同时在 `stores/realtime.ts` 处理对应帧类型；
7. 需要短轮询时使用 `usePolling`，不要用裸 `setInterval`；
8. 补充 Vitest 单测；涉及后端新接口时同步更新 `docs/api.md`。

错误提示统一使用 `web/src/utils/errors.ts` 的 `describeError`（优先映射常见
业务错误码为中文文案，未命中时回退后端 `message`）。

### 配置写入约定（阶段 2）

配置类写操作统一使用 `web/src/utils/configMutation.ts` 的 `runConfigWrite`：

- 更新接口必须携带 `revision`（用户为 `USER_REVISION_CONFLICT`，其他配置为
  `CONFIG_REVISION_CONFLICT` / `CONFIG_VERSION_CONFLICT`）。收到冲突时**不自动重试**，
  弹窗询问是否加载最新数据；确认后调用 `onConflict` 刷新列表/表单并覆盖未保存内容；
- `503 CONFIG_APPLIED_RELOAD_PENDING` 表示配置已经落库、只是配置快照/gateway/队列
  后台生效中：按已提交处理，不重复提交；`configStatus` store 标记 pending，并在布局
  顶部显示恢复横幅，每 2 秒轮询 `/system/config/status` 直到 `stale`、
  `recovery_pending`、`consecutive_failures` 恢复；错误时保留错误信息继续重试；
- 队列 `PUT` 是完整替换且省略 `members` 会清空成员，因此队列表单始终提交完整字段
  和成员列表；
- 流程创建/发布/回滚也可能触发配置快照 pending，同样走上述处理。

已知限制（阶段 2）：

- `GET /flow-runs` 只支持 `limit`，不支持分页 offset/total，页面按“最近 N 条”展示；
- 流程画布位置通过 `flow definition.layout` 随版本保存；打开旧版本没有 layout 时自动布局；
- 流程节点参数元数据由后端 `GET /api/v1/flow-kinds` 提供，校验以服务端 `validate` 为准；
- 录音只在 CDR leg 中展示 `recording_id` 占位，播放/下载接口在阶段 4；
- 队列列表响应不包含更新时间；配置冲突加载最新数据会覆盖当前表单未保存内容；
- CDR 列表筛选不包含队列名，队列维度请使用排队记录页；CDR 详情路由需要带
  `node` 参数以避免 `CDR_AMBIGUOUS`。

## 常见问题

- **页面刷新 404**：确认访问的是 `/console/` 前缀，且 opencc 是最新构建；
- **开发时 API 404/代理失败**：确认 opencc 监听 32180，Vite `server.proxy` 目标
  地址一致；
- **WebSocket 连不上**：Vite 代理已开启 `ws: true`；生产环境 Nginx 反代需要
  转发 `Upgrade` / `Connection` 头；
- **多标签页频繁被踢下线**：检查浏览器是否支持 Web Locks；刷新逻辑必须串行，
  不能并发使用同一个 refresh token；
- **`/console/` 显示“尚未构建”**：当前二进制是 `make build` 的占位构建，改用
  `make release`。

## Nginx 反代示例

```nginx
server {
    listen 443 ssl;
    server_name cc.example.com;

    location / {
        proxy_pass http://127.0.0.1:32180;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_read_timeout 3600s;
    }
}
```

部署在可信反代后时，需要在 opencc 配置 `http.trusted_proxies`，限流和审计才会
使用真实客户端地址。
