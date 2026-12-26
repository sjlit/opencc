# Web 控制台

opencc 自带一个 Vue 3 管理后台，源码在仓库根目录的 `web/` 下，构建产物通过
`go:embed` 内嵌进 opencc 二进制，由 opencc 自己在 `/console/` 提供。

当前路由/菜单分组与权限约定（以 `internal/authz/catalog.yaml` 为准）：

| 菜单组 | 路径前缀 | 页面 |
|---|---|---|
| 坐席工作台 | `/workspace` | 坐席工作台（来电弹屏、通话控制、咨询转接、话后小结） |
| 运营监控 | `/monitor` | 运营总览、坐席状态（含监听会话）、排队等待、实时通话/详情、监控大屏 |
| 历史记录 | `/record` | 通话记录/详情、排队记录、流程记录/详情 |
| 报表管理 | `/report` | 运营报表 |
| 组织机构 | `/organize` | 用户、部门、角色 |
| 资源配置 | `/setting` | 分机、队列、结果码、中继 |
| 路由与流程 | `/route` | 呼入路由、呼出路由、呼叫流程/画布编辑、日历管理、号码名单 |
| 系统管理 | `/system` | 系统状态、审计日志 |

- 页面 `view` 由路径推导（如 `/monitor/agent` → `monitor.agent.view`）；详情/编辑页继承父页面权限；
- 操作权限逐动作声明，一个操作接口绑定一个权限码；共享操作（监听/耳语/强插/停止监听）只定义一个权限码，角色编辑页只显示一次并标注适用页面；
- 角色和权限全部通过角色管理界面配置，代码中没有内置默认权限矩阵或角色名特权；
- 角色编辑页勾选操作自动勾选其适用页面 `view`，至少保留一个页面 `view`；`organize.role.edit` 必须至少保留一个启用用户。

当前已包含（阶段 0–5）：

- 基础设施：登录 / 登出 / 刷新 token / 修改密码，角色感知布局与路由守卫，
  系统状态页，开发、单测、CI、单二进制构建链路；
- 运营监控：
  - `/monitor/realtime` 运营总览：坐席/队列/等待/通话/监听摘要，队列实时统计，
    排队等待，最近 `call.*` 事件流；
  - `/monitor/agent` 坐席状态：WS 实时坐席状态、分机注册、当前分配、统计、详情抽屉；
  - `/monitor/agent` 坐席操作：登录（选择分机）、暂停（原因）、恢复、登出；活跃通话可
    直接发起监听；
  - `/monitor/queue` 排队等待：各队列状态卡片 + 等待明细（本地计时、最大等待进度）；
  - `/monitor/call` 通话列表：筛选（节点/分机/用户）、分页、发起呼叫、挂断；
  - `/monitor/call/:node/:callId` 通话详情：leg 明细、保持/静音/转接/挂断、
    监听会话状态与停止入口；
  - 监听会话管理合并到 `/monitor/agent` 页面下方：创建（按分机或 Call ID）、按权限切换
    监听/耳语/强插模式、停止、包含最近结束会话。

坐席工作台（坐席侧增强）：

- `/workspace` 为 `/api/v1/me/*` 自服务页面，使用 `workspace.view` 页面权限；
  `auth.canOperate` 将其视为可建立实时连接，管理员默认仍落地 `/monitor/realtime`；
- 实时频道 `self-agent`（`device.state.changed` + `call.assigned` + `call.answered` +
  `call.hungup`，`filter.user_ids=[当前用户]`，250ms 聚合），独立写入 realtime store 的
  `selfAgent` 集合，不覆盖班长页面的全量集合；断线/非 ACD 直呼由 5 秒 `/me/device`
  轮询兜底，同时轮询 `GET /me/device/consult` 获取咨询状态；
- 来电弹屏（主叫/队列/等待时长/接听/拒接）、WebAudio 铃声与桌面通知、保持/静音/DTMF/
  转接（盲转设备/拨号方案或咨询转接）/挂断、话后结果码与补录最近一通；
- 结果码管理 `/setting/disposition`：按队列或全队列配置 `code/label/require_note/sort`；
  队列表单增加“要求结果码”开关；CDR 列表/详情展示结果码，列表支持结果码筛选；
- 配置页面新增 `/route/calendar` 日历管理（工作日/例外时段）与 `/route/caller-list`
  号码名单管理（条目分页、CSV 导入导出）。

阶段 2 新增：

- 记录查询（admin / supervisor）：
  - `/record/cdr` 通话记录：默认最近 24 小时，节点/方向/状态/号码/坐席等筛选与分页；
  - `/record/cdr/:node/:callId` 通话记录详情：主单、leg、排队尝试、流程执行；
  - `/record/queue-attempt` 排队记录：默认最近 24 小时，节点/队列/结果/接听分机筛选与分页；
  - `/record/flow-run` 流程记录：默认最近 7 天，列表与运行统计共用时间窗；
  - `/record/flow-run/:runId` 流程记录详情：状态、节点执行步骤（不展示流程变量）；
- 配置中心（仅 admin）：
  - `/organize/user` 用户管理：CRUD、角色、绑定分机、ACD/启用状态、改密；
  - `/setting/device` 分机管理：CRUD、SIP 密码（编辑留空保留）、注册状态；
  - `/setting/queue` 队列管理：完整参数与成员/Penalty 编辑（保存时提交完整定义）；
  - `/setting/trunk` 中继管理：peer/register/remote_register 动态表单、状态查询；
  - `/route/inbound` 呼入路由：destination + 流程/版本 + enabled；
  - `/route/outbound` 呼出路由：前缀/位数/trunk/主叫模式配置；
  - `/route/flow`、`/route/flow/:flowId` 呼叫流程（阶段 3 起为画布可视化编排）：
    节点面板/画布拖拽连线、按节点类型动态渲染参数表单、结果出线口与分支、
    变量/导出/入口/兜底设置、自动布局、撤销重做、校验错误定位到节点/字段/连线、
    画布与 JSON 双向切换、保存新版本、发布/回滚；
- 系统：`/system/audit-log` 审计日志筛选、分页与详情抽屉（仅 admin），默认最近 7 天。

阶段 4 新增：

- 录音闭环：
  - CDR 详情每条 leg 的 `recording_id` 渲染 `RecordingPlayer`：展示状态
    （录制中/可播放/失败/中断/缺失/已清理）、文件大小和起止时间；
  - “加载播放”通过短期票据获取 `<audio>` 地址（支持 Range/拖动进度），
    “下载”获取 attachment 票据；错误状态给出明确提示，不自动播放；
  - 前端 API 在 `src/apis/recordings.ts`，组件在
    `src/components/RecordingPlayer.vue`；
- 运营报表 `/report/operation`（admin / supervisor）：
  - Tab：话务报表 / 队列报表 / 坐席报表；时间范围支持今天/昨天/近 7 天/
    近 30 天和自定义 datetimerange；支持按小时/天分桶、方向/队列/坐席筛选；
  - KPI 卡片 + ECharts 柱状/折线/堆叠图 + Element Plus 明细表；CSV 导出
    （BOM、带格式文件名，走 Bearer 下载，401 自动刷新重试一次）；
  - 坐席报表“状态时间线”抽屉展示单用户状态区间，最多查询 7 天，超出自动
    截取范围末尾 7 天并提示；
  - 前端 API/类型在 `src/apis/reports.ts`，图表封装
    `src/components/ReportChart.vue`，页面 `src/views/report/operation/Index.vue`；
  - 口径与后端接口见 `docs/api.md` 的“报表”；
- 监控大屏 `/monitor/wallboard`（admin / supervisor，独立全屏页面，不在默认布局内）：
  展示当前等待、最长等待、活跃通话、在线/空闲/占用/暂停/话后坐席数、今日人工
  应答/队列进入/SLA/放弃率、排队等待进度、坐席状态墙、活跃通话列表；支持
  `?queues=sales,support` 过滤排队等待；`全屏` 按钮调用浏览器 Fullscreen API；
  实时数据来自 WS 四个频道（`agents-live`、`waiting-live`、`calls-live`、
  `monitors-live`），今日累计来自报表 API 每 30 秒刷新；
- 实时通道增强：
  - 新增频道 `calls-live`（`call.state.changed`，500ms 聚合）和
    `monitors-live`（`monitor.state.changed`，1000ms 聚合）；realtime store
    增加 `callState` / `monitorState` 快照/增量集合以及 `callList` /
    `monitorList` 导出；
  - 通话列表改为 WS 活跃通话快照 + 前端筛选/分页（未初始化时回退 REST），
    取消 5 秒兜底轮询；通话详情合并 WS 实时通话与监听会话；监听会话列表合并
    WS 实时会话（未初始化回退 REST），取消 2 秒轮询；运营总览的活跃通话/监听
    数以 WS 为准，队列实时统计仍按 3 秒轮询 `/queues/{name}/state`；
  - `call.*` 通配仅用于离散事件流，`call.state.changed` 需显式订阅（见
    `docs/api.md` 事件目录）；
- 数据保留状态：Dashboard 管理员区域新增“数据保留与清理”表格，展示
  `GET /api/v1/system/retention/status` 的策略、最近运行/成功时间、删除行数/
  文件数和错误；
- 安全加固：
  - 控制台登录/刷新/登出改走 `/api/v1/auth/console/*`，refresh token 不再写入
    localStorage，而是服务端 `HttpOnly; SameSite=Strict; Path=/api/v1/auth/console`
    Cookie（`Secure` 由 `auth.console_cookie.secure` 控制）；access token 仍只在
    Pinia 内存；`Origin`/`Host` 不同源被拒绝，也支持
    `auth.console_cookie.allowed_origins` 和可信代理的 `X-Forwarded-Host`；
    登出会用 Cookie 中的 refresh token 撤销 session（不依赖 Bearer）；
  - 通话列表/运营总览/坐席状态/排队等待/监听会话/监控大屏只在 WS 已连接且完成
    快照后采用 WS 数据；WS 断线后自动回退 REST 并恢复 5 秒轮询（等待电话明细走
    `GET /api/v1/queues/waiting`）；通话详情在通话从快照消失时标记 ended 并尝试
    拉取最终快照（无 `call.hungup` 事件也不会停留在旧状态）；
  - `/console/` 响应新增 CSP（禁止外部脚本、内联脚本、frame 嵌入；允许
    `'self'` 资源、`ws: wss:`、`blob:` 媒体/图片、`data:` 字体）以及
    `Permissions-Policy`；

默认落地页：登录后进入当前用户第一个拥有页面 `view` 权限的菜单页（按菜单组/页面顺序），
没有任何页面权限时进入 `/403`。具体能力完全由角色权限码决定，不再按角色名判断。

范围说明：流程配置中心（含画布）当前仅 admin 可访问，不提供 supervisor 只读模式；
流程版本暂不提供可视化 diff；坐席登录后可使用 `/workspace` 坐席工作台，
其权限由角色管理页勾选 `workspace.view` 页面授予。

### 前端接口与列表约定

- 所有 `/api/v1` JSON 响应统一为 `{code,message,data,request_id}`；`src/apis/request.ts` 负责解包 `data`，业务 API 模块不重复处理信封；错误仍通过 `ApiError.code/message/request_id` 暴露。
- 持久化列表页使用服务端分页：`src/composables/usePagedList.ts` 统一管理页码、页大小、筛选、加载状态和请求竞态；分页条统一使用 `src/components/TablePagination.vue`（20/50/100/200）。
- 记录类页面统一使用 `src/components/TimeRangePicker.vue`（`el-date-picker` datetimerange + `shortcuts`）作为唯一时间控件，不再提供“全部时间”或拆分快捷下拉；默认窗口、最大跨度、最早可查时间和快捷项来自 `/api/v1/query-policies`，由 `src/stores/queryPolicy.ts` 缓存、`src/utils/timeRange.ts` 校验，服务端仍做最终校验。
- 服务端筛选条件通过 `q` 和各资源过滤参数提交；列表页不再对当前页数据做客户端过滤。创建成功后回到第一页并清空筛选，删除后当前页为空会自动回退上一页；编辑冲突通过详情接口刷新表单。
- 表单/监控等下拉数据走 `src/apis/options.ts` 对应的 `/api/v1/<resource>/options` 接口，不依赖分页表格接口。
- 实时快照列表（坐席、等待队列、通话、监听）不分页请求服务端，必要时在完整快照上做前端分页。
- 例外：录音流成功返回原始音频（支持 Range），报表 `format=csv` 成功返回 CSV，
  号码名单导出成功返回 `text/csv`，WebSocket `/api/v1/events/ws` 使用独立帧协议。

## 技术栈

- Vue 3 + TypeScript + Vite
- Element Plus + `@element-plus/icons-vue`
- Vue Flow + dagre（流程可视化画布与自动布局）
- CodeMirror 6（流程 JSON 编辑）
- Pinia + Vue Router + Axios
- Vitest + Vue Test Utils + jsdom
- ESLint 9 flat config + `vue-tsc`

## UI 设计系统与主题

控制台使用「Element Plus + 自定义设计令牌」双主题（浅色 / 深色 / 跟随系统），
完整方案见 `.opencode/plan/opencc-web-ui-design-system-plan.md`（计划目录，不在仓库内）。

- 令牌单点定义在 `web/src/styles/tokens.css`：`--oc-*` 语义层（表面/文字/边框/
  主色/语义软色/状态色）+ 对 `--el-*` 的系统性覆盖（含颜色阶梯）；深色值在
  `html.dark` 段，须在 `element-plus/theme-chalk/dark/css-vars.css` 之后导入。
  组件作用域特判（主按钮文字色、Tag 文字-浅底配对、Vue Flow 深色）写在
  `web/src/styles/element-overrides.css`。业务代码禁止再写十六进制颜色，
  数字/时间文本加 `tabular-nums`（工具类 `.num`）。
- 主题运行时在 `web/src/stores/theme.ts` + `web/src/utils/theme.ts`：偏好
  `light|dark|system` 持久化到 `localStorage['opencc:theme']`，默认跟随系统；
  `main.ts` 在挂载前经 `initThemeEarly()` 同步落 class 防闪烁。顶栏下拉切换。
  ECharts（`ReportChart` + `utils/chartTheme.ts`）、CodeMirror（`JsonEditor`
  的 Compartment 主题）、Vue Flow（`FlowCanvas`）在主题切换时显式重建/重设；
  监控大屏恒深色，局部覆写深色令牌集，与全局偏好无关。
- 状态语义统一在 `web/src/utils/status.ts`（label + tone 注册表），
  `utils/telephony.ts` 的 `*Label` 基于其实现，新增 `*Tone` 函数；
  展示用 `components/StatusTag.vue`（状态点 + 文字，不只靠颜色）。
  等待紧迫度用 `utils/waitTone.ts` 的 `getWaitTone`（50% warn / 80% danger）。
- 公共组件：`PageHeader`（页题 + 操作槽）、`StatCard`
  （KPI，`dense` 档供大屏）、`StatusTag`、`WaitProgress`、`RowActionButton`
  （表格行图标操作：tooltip + `aria-label`，电话控制类动词按钮仍用文字）。
  新增页面优先复用这些组件与 `main.css` 的工具类
  （`.section/.muted/.num/.filters/.filter-field` 等；筛选行走全局
  `.filters` + `.filter-field`「标签在左、控件在右」横向行，控件宽度只认
  全局 `.filter-input/.filter-select`（210px）与 `.filter-daterange`），
  不要再在页面 scoped CSS 中重复定义。列表表格统一加 `border` 网格线，分页统一走
  `TablePagination`（无底色、左对齐）。
- 布局：侧栏恒深色（`rgb(21, 46, 77)`）、分组为可折叠 `el-sub-menu`（多组可同时展开，导航时自动展开当前组）、折叠宽度 64px（记忆到
  `localStorage['opencc:sidebar-collapsed']`）、<1024px 为抽屉；
  「排队等待 / 监听会话」菜单带 WS 实时计数角标。侧栏菜单为扁平整行，
  激活项仅白色加粗 + 浅底。
- 已打开页面页签：顶栏下方页签条，固定首页（运营角色为运营总览、坐席为
  系统状态）不可关闭，其余页签可关闭，右键提供刷新（重挂载当前页）/
  关闭 / 关闭其他 / 关闭全部；页签状态在 `stores/visitedTabs.ts`，按账号存
  `sessionStorage`（登出不清除同账号记录）。被保活页签数多时仅内部横滚
  （原生滚动条隐藏，靠左右箭头/滚轮横移，激活页签自动滚入可见，标题截断省略）。
- 页面保活：声明 `meta.keepAlive` 的列表/监控页（`router/index.ts`）进入
  `KeepAlive`（按路由名纳入 include，随页签关闭修剪），切页签保留筛选/分页/表单
  与内容区滚动位置（按路由名存于布局内）；轮询在停用时暂停、激活立即刷新，
  非轮询页切回时经 `useRefreshOnActivated` 刷新一次数据。详情页（`call-detail`/
  `cdr-detail`/`flow-run-detail`）与流程编辑器（`flow-edit`）不保活；流程编辑页
  为单例 store + 脏检查 + 全局快捷键，保活会误拦截其他页面的按键，不要纳入。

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

`make web-check` 依次执行 lint、type-check、test:unit；`make web-build`（以及
`make release`）会额外执行 `npm run check:bundle` 检查构建体积预算。

### 浏览器 E2E 与冒烟

- `web/e2e/` 使用 Playwright 驱动构建后的 `/console/`，通过 `page.route` /
  `page.routeWebSocket` 模拟 REST/WS，覆盖认证与角色权限、实时快照/增量/重连、
  配置冲突与配置 pending、流程画布/校验、CDR/报表/大屏等关键路径；
- 首次运行安装浏览器：`make web-e2e-install`；
- 本地运行：`make web-e2e`（会先构建再启动 preview server）；
- 真实环境只读冒烟：`scripts/run-console-smoke.sh`，或
  `OPENCC_SMOKE_BROWSER=1 OPENCC_BASE_URL=http://... scripts/run-console-smoke.sh`
  运行 `web/e2e/real-stack.spec.ts`（需 `OPENCC_E2E_REAL=1`，该文件默认跳过）；
- CI 执行 lint/type-check/unit/build/bundle 检查、`make release`、Playwright E2E，
  失败时上传 `web/playwright-report` 与 `web/test-results`；只读冒烟的用法见
  [operations.md](operations.md)，发布前人工验收清单见
  [console-acceptance.md](console-acceptance.md)。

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
`createWebHistory('/console/')`。控制台服务器还设置 CSP（禁止外部脚本/内联脚本/
frame 嵌入）与 `Permissions-Policy`，详见 `internal/httpapi/console.go`。

## 鉴权约定

- 登录接口：`POST /api/v1/auth/login`；
- access token 只保存在内存（Pinia store），refresh token 不暴露给 JS：控制台
  使用 `POST /api/v1/auth/console/login` 设置 `HttpOnly` Cookie
  `opencc_refresh`（`SameSite=Strict`、`Path=/api/v1/auth/console`），刷新走
  `/api/v1/auth/console/refresh`，登出走 `/api/v1/auth/console/logout`；
- 请求头由 `web/src/apis/request.ts` 自动注入 `Authorization: Bearer`；
- 收到 401 时调用 `refreshAccessToken()`：
  - 同页并发请求共享一个刷新 promise；
  - 跨标签页用 `navigator.locks` 串行化（refresh token 每次刷新都会轮换，
    重放旧 token 会撤销全部 session）；
  - 刷新成功（服务端轮换 Set-Cookie）后重试原请求一次；
  - 刷新失败清理内存会话并跳转登录页（带 `redirect` 参数）；
- 路由守卫在进入受保护页面前调用 `auth.restore()`：先静默调用
  `/auth/console/refresh`，成功后再请求 `/auth/me`；首次打开公开页面（如 `/login`）
  且没有同标签页会话提示时不会发 refresh 请求，避免无会话访问消耗刷新限流；
- 路由不写角色列表；`route.meta.page` 指向权限清单页面，守卫按生成清单检查页面 `view`，
  无权限跳 `/403`；按钮通过 `auth.canAction(code)` 检查操作权限；后端仍是最终权威；
  权限字段来自 `/auth/me` 的 `permissions`；遇到权限相关 403 会刷新一次权限并在当前
  页面已无权限时跳 `/403`；
- 登出调用 `POST /api/v1/auth/console/logout`，即使请求失败也会清理本地会话。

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
  - `call-events`：`call.*`（实时逐条离散事件）；
  - `calls-live`：`call.state.changed`，`interval_ms=500`（活跃通话快照+增量）；
  - `monitors-live`：`monitor.state.changed`，`interval_ms=1000`（监听会话快照+增量）；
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
| 坐席状态 | WS `device.state.changed` | snapshot + delta（1s 聚合）；初始化前或断线时回退 `/monitor/agent` 5s 轮询 |
| 排队明细 | WS `queue.waiting.changed` | snapshot + delta（1s 聚合）；初始化前或断线时回退 `GET /queues/waiting` 5s 轮询 |
| 队列实时统计 | `GET /queues/{name}/state` | 进入页面拉取 + 约 3s 轮询 |
| 活跃通话列表 | WS `call.state.changed` | snapshot + delta（500ms 聚合）；未初始化或断线时回退 `GET /calls` 5s 轮询 |
| 通话详情 | WS `call.state.changed` + `GET /calls/{id}?node=` | WS 更新快照，`call.*` 事件/操作后 REST 刷新兜底 |
| 监听会话 | WS `monitor.state.changed` | snapshot + delta（1000ms 聚合）；初始化前或断线时回退 `GET /monitors` 5s 轮询 |
| 监控大屏 | 上述 4 个 WS 频道 + 报表 API | 任一频道断线时回退对应 REST 5s 轮询；今日累计 30s 轮询 |
| 设备/队列定义 | `GET /devices`、`GET /queues` | 进入页面拉取 + 手动刷新 |

已知限制：

- 已结束通话不再出现在 `call.state.changed` 活跃快照中；详情页在通话结束
  后保留最后一次内容并依靠 `call.*` 事件/REST 刷新最终状态，完整记录请查 CDR；
- 监听会话 WS 快照包含最近结束/失败会话（`MonitorManager.List(all=true)` 保留
  10 分钟），页面默认按“包含最近结束”开关过滤；
- `GET /agents` 只返回当前运行时注册过的坐席；完整的 ACD 坐席目录来自
  `device.state.changed` 快照（默认 `logged_out`）；
- 事件无持久化与回放；断线期间丢失的事件在重连后通过 snapshot 恢复状态，
  但不会补发 `call.*` 事件流；
- 坐席状态历史由运行时状态变更事件驱动（`agent_state_intervals`），不再按秒采样；
- 报表查询只读取按系统时区小时桶预聚合的 rollup 表，当前未完成小时不进入报表；响应带 `data_until`/`truncated`，历史桶重算中返回 `409 REPORT_RECOMPUTING`；
  时间线仍查询单用户原始区间（上限 7 天）；
- 控制台日期选择、报表分桶与时间展示使用服务端系统时区（不是浏览器时区），
  服务端不再接受 `tz` 参数；
- 坐席工作台实时频道为 `self-agent`，其快照只包含当前账号的分配与离散呼叫事件；
  咨询/话后失败会在 5 秒轮询内刷新，操作成功后也会短延迟刷新。

## 目录约定

```text
web/src/
├─ apis/          # request.ts、session.ts、按业务域拆分的 API 模块与类型
├─ realtime/      # WS 协议解析、重连客户端、状态归并纯函数、订阅频道常量
├─ composables/   # usePolling、useNow 等组合式工具
├─ stores/        # Pinia store（auth、realtime、configStatus）
├─ router/        # 按菜单组模块化的路由表 + 守卫 + 生成清单权限判断
├─ layouts/       # DefaultLayout（侧边栏分组、WS 状态徽标、断线提示、改密、退出）
├─ generated/     # Go authz 清单生成的 TS 权限目录
├─ views/         # 页面目录镜像 URL：monitor/record/report/organize/setting/route/system；
│                 #   每个页面 Index.vue，私有组件在页面目录 components/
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
   在 `web/src/router/modules/<group>.ts` 注册路径/组件/keepAlive，并在
   `internal/authz/catalog.yaml` 声明页面 view 与操作权限；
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
- 配置写成功即视为已提交；`runConfigWrite` 成功后刷新 `configStatus` store。若
  `/system/config/status` 返回 `pending=true`，布局顶部显示生效中横幅，每 2 秒轮询
  直到 `pending` 和 `consecutive_failures` 清零；错误时保留错误信息继续重试；
- 队列 `PUT` 是完整替换且省略 `members` 会清空成员，因此队列表单始终提交完整字段
  和成员列表；
- 流程创建/发布/回滚同样通过 ConfigController 收敛，前端使用同一状态横幅。

已知限制（配置与流程）：

- `GET /flow-runs` 只支持 `limit`，不支持分页 offset/total，页面按“最近 N 条”展示；
- 流程画布位置通过 `flow definition.layout` 随版本保存；打开旧版本没有 layout 时自动布局；
- 流程节点参数元数据由后端 `GET /api/v1/flow-kinds` 提供，校验以服务端 `validate` 为准；
- 流程版本管理提供查看/发布/回滚，不提供版本内容可视化 diff；刷新当前版本前会确认
  未保存修改；非 active 版本只有一个“发布/回滚到此版本”动作，后端同样按目标版本
  相对 active 的方向校验 `route.flow.publish` / `route.flow.rollback` 权限；
- 报表文本单元格导出 CSV 时会中和以 `= + - @`（含前导空白/换行）开头的公式前缀；
- 队列列表响应不包含更新时间；配置冲突加载最新数据会覆盖当前表单未保存内容；
- CDR 列表筛选不包含队列名，队列维度请使用排队记录页；CDR 详情路由需要带
  `node` 参数以避免 `CDR_AMBIGUOUS`；
- 已结束通话不再出现在 `call.state.changed` 活跃快照中，完整记录请查 CDR；
- 事件无持久化与回放，断线期间丢失的 `call.*` 事件不会补发；
- 实时数据依赖单实例内存态：重启会丢失坐席登录/等待队列/监控会话并中断通话（见
  [deployment-boundaries.md](deployment-boundaries.md)）；
- 工作台使用普通浏览器通知与 WebAudio 铃声，首次来电前需要一次页面点击解锁音频；
  咨询转接依赖 FreeSWITCH 通道变量 `cc_consult_hold` 和 `wait_bridge_end` 节点；
- 号码名单整体加载到配置快照，单名单上限 50000 条；修改名单/日历通过配置通知刷新快照。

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

完整示例见 `deploy/nginx/opencc.conf`（包含 TLS、WebSocket 专用 location、录音
Range 下载、Host/转发头和安全头提示），最小片段如下：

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
