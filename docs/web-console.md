# Web 控制台

opencc 自带一个 Vue 3 管理后台，源码在仓库根目录的 `web/` 下，构建产物通过
`go:embed` 内嵌进 opencc 二进制，由 opencc 自己在 `/console/` 提供。

当前阶段（阶段 0）只包含基础设施：

- 登录 / 登出 / 刷新 token / 修改密码；
- 角色感知的布局与路由守卫；
- 系统状态页（版本、运行时长、活跃通话、ESL 节点、配置快照状态与 reload）；
- 开发、单测、CI、单二进制构建链路。

业务页面（实时看板、配置管理、CDR、Flow 编辑）在后续阶段加入。

## 技术栈

- Vue 3 + TypeScript + Vite
- Element Plus + `@element-plus/icons-vue`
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

## 目录约定

```text
web/src/
├─ apis/          # request.ts、session.ts、按业务域拆分的 API 模块与类型
├─ stores/        # Pinia store（当前：auth）
├─ router/        # 路由表 + 守卫 + meta.title / meta.roles
├─ layouts/       # DefaultLayout（侧边栏、顶栏、改密、退出）
├─ views/         # 页面，按功能域分目录
├─ components/    # 可复用组件
├─ utils/         # 格式化等纯函数
└─ styles/        # 全局样式
```

## 新增 API 模块与页面

1. 在 `web/src/apis/types.ts` 补充响应类型（与 `docs/api.md` 对齐）；
2. 新建 `web/src/apis/<domain>.ts`，使用 `http.get/post/put/delete`；
3. 在 `web/src/views/<domain>/` 新建页面组件；
4. 在 `web/src/router/index.ts` 注册路由，填写 `meta.title`，必要时填写
   `meta.roles`（如 `['admin']` 或 `['admin', 'supervisor']`）；
5. 在 `web/src/layouts/DefaultLayout.vue` 的菜单中增加入口；
6. 补充 Vitest 单测；涉及后端新接口时同步更新 `docs/api.md`。

错误处理统一使用 `ApiError`（包含 `status`、`code`、`message`、`requestId`）。
后续阶段需要特别处理 `409 CONFIG_VERSION_CONFLICT` 与
`503 CONFIG_APPLIED_RELOAD_PENDING`。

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
