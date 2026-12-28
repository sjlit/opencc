# HTTP API

> **v2 user/device model.** `extension` is now `device.number`; `agent` is a
> read-only view of users with `acd_enabled=true` plus runtime ACD state. See
> `docs/glossary.md` and `docs/migration-user-device.md` for the field map.
> Examples below use the v2 names; older screenshots or client code may still
> use `extension`, `call_uuid`, `leg_uuid` or `status`.

基础地址：`http://127.0.0.1:32180`

## 统一响应格式

所有 `/api/v1` 下的 JSON 接口统一返回：

```json
{
  "code": "OK",
  "message": "ok",
  "data": {},
  "request_id": "req-..."
}
```

- `code` 是稳定的字符串业务码；成功固定为 `OK`，失败沿用具体错误码；
- `message` 面向展示和排查，不用于程序判断；
- `data` 始终存在，无数据时为 `null`；
- `request_id` 与响应头 `X-Request-ID` 一致；
- HTTP 状态码保持语义：200/201/202 成功，4xx 客户端/权限/冲突错误，5xx 服务端错误；
- 失败响应示例：`{"code":"USER_NOT_FOUND","message":"user not found","data":null,"request_id":"..."}`；
- **下文各接口的响应示例展示的是 `data` 字段的内容**，实际响应外层始终带上述信封。

列表接口统一分页：

```http
GET /api/v1/users?limit=20&offset=0&q=alice&role_id=2&department_id=3&include_children=true
```

```json
{
  "code": "OK",
  "message": "ok",
  "data": {
    "items": [],
    "total": 0,
    "limit": 20,
    "offset": 0
  },
  "request_id": "req-..."
}
```

- `limit` 默认 20，最大 200；`offset >= 0`；非法参数返回 `400 INVALID_ARGUMENT`；
- 列表筛选全部在服务端完成，`total` 为筛选后的总数；
- 配置资源提供独立的 `/options` 接口供下拉选择使用；
- 支持服务端分页和筛选的列表包括：`users`（`q/role_id/department_id/include_children/enabled`）、`devices`（`q/enabled`）、`queues`（`q/enabled`）、`trunks`（`q/enabled/trunk_mode`）、`inbound-routes`（`q/enabled/flow_id`）、`outbound-routes`（`q/enabled/trunk_name`）、`flows`（`q`）、`flows/{id}/versions`、`flow-runs`（`call_id/flow_id/status`）、`audit-logs`、`cdr/calls`、`cdr/queue-attempts`、`calls` 和报表状态时间线。
- 下拉选项接口：`GET /api/v1/{users,devices,queues,trunks,flows}/options` 和 `GET /api/v1/flows/{flow_id}/versions/options`，返回轻量 `data: {items,total,limit,offset}`，支持 `q/limit/offset`（用户选项另支持 `role_id`；角色/部门另有 `/roles/options`、`/departments/options`）。
- 例外：录音流成功响应为 `audio/wav`（支持 Range/206），报表 `format=csv` 成功响应为 `text/csv`，`/api/v1/events/ws` 为 WebSocket 协议，`/healthz`、`/readyz`、`/metrics`、`/fs/xml` 使用各自原始格式；`/internal/sip/registrations` 成功返回 `204`，错误仍返回统一 JSON 错误信封；录音/CSV 的错误路径返回统一 JSON 信封。

### 时间窗查询约定

大数据量记录查询（`cdr/calls`、`cdr/queue-attempts`、`audit-logs`、`flow-runs`、`reports/*`）必须带时间窗，由服务端强制执行，不再支持“不传时间查询全部”：

- `from`、`to` 接受 RFC3339 或 unix 秒，区间为半开区间 `[from, to)`；
- 省略 `to` 时取服务端当前时间，超过当前时间的 `to` 自动截断到当前时间；
- 省略 `from` 时按资源的默认窗口回退（`reports` 默认当天 00:00 起，其余默认 24 小时或 7 天）；
- 超出最大跨度返回 `400 TIME_RANGE_TOO_LARGE`，早于最早可查时间返回 `400 TIME_RANGE_OUT_OF_BOUNDS`，格式非法或 `from >= to` 返回 `400 INVALID_TIME_RANGE`；
- 时间窗分页响应在 `{items,total,limit,offset}` 之外附带生效窗口 `window: {from,to}`。

策略通过 `GET /api/v1/query-policies` 下发给登录用户，`data.policies` 以资源 key 返回 `{default_preset,default_span_seconds,max_span_seconds,max_lookback_seconds,presets}`：

| 资源 key | 默认 | 最大跨度 | 最早可查 | 快捷项 |
|---|---|---|---|---|
| `cdr_calls` | 最近 24h | 31 天 | 5 年 + 35 天 | 今天 / 最近24小时 / 最近7天 / 最近30天 |
| `cdr_queue_attempts` | 最近 24h | 31 天 | 5 年 + 35 天 | 同上 |
| `audit_logs` | 最近 7d | 30 天 | 90 天 | 最近24小时 / 最近7天 / 最近30天 |
| `flow_runs` | 最近 7d | 30 天 | 31 天 | 最近24小时 / 最近7天 / 最近30天 |
| `reports` | 今天 | 5 年 + 35 天 | 不限 | 今天 / 昨天 / 近7天 / 近30天 |
| `report_timeline` | 最近 7d | 7 天 | 不限 | 最近24小时 / 最近7天 |

`max_lookback_seconds=0` 表示不限制最早时间。服务端校验是最终权威，前端仅用于交互限制。

除 `/healthz`、`/readyz`、`/fs/xml` 外，`/api/v1/*` 需要 Bearer JWT：

```http
Authorization: Bearer <access_token>
```

登录和刷新接口是公开的：

```http
POST /api/v1/auth/login
POST /api/v1/auth/refresh
```

业务接口不再在路径中携带 domain。登录账号绑定 domain（以及可选的分机），
所有数据访问都自动限制在该 domain 内；跨 domain 资源一律返回 404/403。

## 认证

### 登录

```http
POST /api/v1/auth/login
Content-Type: application/json

{"username":"admin","password":"..."}
```

响应：

```json
{
  "access_token": "eyJ...",
  "token_type": "Bearer",
  "expires_in": 900,
  "refresh_token": "oc_...",
  "refresh_expires_in": 604800,
  "user": {
    "id": 1,
    "domain": "test.local",
    "username": "admin",
    "display_name": "Administrator",
    "role_id": 1,
    "role": {"id": 1, "code": "admin", "name": "管理员"},
    "department_id": null,
    "permissions": ["monitor.realtime.view", "monitor.listen", "organize.role.edit"],
    "primary_device_number": "",
    "acd_enabled": false,
    "enabled": true
  }
}
```

- access token 默认 15 分钟，refresh token 默认 7 天；
- refresh token 每次刷新都会轮换；重放上一代 refresh token 时，该用户全部 session 会被撤销；
- 用户禁用、删除、logout 或管理员重置密码后，对应 access token 立即失效；
- 自助改密只撤销其他 session，当前 session 保留；
- 登录失败统一返回 `401 INVALID_CREDENTIALS`；
- 登录和刷新受 `auth.login_rate_limit` 限流；超过阈值返回
  `429 RATE_LIMITED`，并带 `Retry-After` 头。限流按客户端 IP 和用户名分别
  计数，进程内状态；`X-Forwarded-For` 默认不信任，部署在可信反代后时配置
  `http.trusted_proxies`（IP 或 CIDR）。

### 刷新

```http
POST /api/v1/auth/refresh
Content-Type: application/json

{"refresh_token":"oc_..."}
```

响应字段与登录一致（包含新的 access/refresh token）。

### 当前用户 / 登出 / 改密

```http
GET  /api/v1/auth/me
POST /api/v1/auth/logout
POST /api/v1/auth/password
```

改密请求：

```json
{"old_password":"...","new_password":"..."}
```

改密成功会撤销该用户其他 session，当前 session 保留。logout 返回 `200`，统一信封中 `data:null`。

### 用户管理

需要对应操作权限（`organize.user.view/create/edit/delete`），domain 自动取当前 token。

```http
GET    /api/v1/users?q=&role_id=&department_id=&include_children=&enabled=&limit=&offset=
POST   /api/v1/users
GET    /api/v1/users/options?q=&role_id=&enabled=
GET    /api/v1/users/{id}
PUT    /api/v1/users/{id}
DELETE /api/v1/users/{id}
```

创建：

```json
{
  "username": "alice",
  "password": "Pwd#12345",
  "display_name": "Alice",
  "role_id": 2,
  "department_id": 3,
  "primary_device_number": "1001",
  "acd_enabled": true,
  "enabled": true
}
```

- `username` 全局唯一、不可修改；`role_id` 必填且必须属于当前 domain；
- `department_id` 可选，必须属于当前 domain，一个用户只归属一个部门；部门仅用于归属展示和列表筛选，不参与鉴权和数据范围；
- `role_id`、`department_id` 通过 `PUT` 修改；`PUT` 必须带 `revision`；清除部门传 `department_id: null`；
- `acd_enabled` 独立控制坐席资格，创建时省略默认 `false`；
- 禁止删除/禁用自己；任何操作后必须至少保留一个启用用户拥有 `organize.role.edit`，否则返回 `409 LAST_ROLE_MANAGER`；
- `409 USER_REVISION_CONFLICT` 版本冲突，`409 USER_EXISTS`、`409 PRIMARY_DEVICE_IN_USE` 等保持原有语义。

### 角色与部门管理

```http
GET    /api/v1/roles
POST   /api/v1/roles
GET    /api/v1/roles/options
GET    /api/v1/roles/{id}
PUT    /api/v1/roles/{id}
DELETE /api/v1/roles/{id}

GET    /api/v1/departments
POST   /api/v1/departments
GET    /api/v1/departments/options
GET    /api/v1/departments/{id}
PUT    /api/v1/departments/{id}
DELETE /api/v1/departments/{id}
```

角色：

- 权限码来自 `internal/authz/catalog.yaml`，页面 `view` 由路径推导；操作权限与接口一一对应，共享操作只有一个权限码；
- 创建/更新角色提交 `{code,name,description,permissions,revision?}`；后端校验未知权限码并自动补齐页面依赖：操作权限至少需要一个适用页面的 `view`，否则自动补齐该操作所有适用页面的 `view`；
- 角色必须至少包含一个页面 `view`；`PUT` 必须带 `revision`；错误：`ROLE_NOT_FOUND`、`ROLE_CODE_EXISTS`、`ROLE_REVISION_CONFLICT`、`ROLE_IN_USE`、`LAST_ROLE_MANAGER`；
- 不提供内置角色特权，角色权限变化后下一次请求生效，服务端同时断开持有该角色的 WebSocket 连接。

部门：

- 单父节点树，`path` 由服务端维护用于树和“包含子部门”筛选；移动部门会事务内更新自身与后代 `path` 并拒绝环；
- 删除有子部门返回 `DEPARTMENT_HAS_CHILDREN`，有用户返回 `DEPARTMENT_IN_USE`；同级重名返回 `DEPARTMENT_NAME_EXISTS`；`PUT` 必须带 `revision`。

### 审计日志

```http
GET /api/v1/audit-logs?from=...&to=...&username=...&method=...&limit=50&offset=0
```

需要 `system.audit-log.view` 权限；支持 `limit/offset` 分页（默认 20，最大 200），时间窗遵循统一约定（`audit_logs` 策略，按 `created_at` 过滤），响应 `data` 为 `{items,total,limit,offset,window}`。记录所有写请求（POST/PUT/PATCH/DELETE）的用户、domain、
方法、路径、状态码、IP、user-agent、request_id 和耗时；不记录请求体和 token。
审计写入为异步队列，不阻塞业务响应；队列满或数据库写入失败时记录错误日志。
当前不自动清理历史记录，生产环境需要按需归档或定期删除。

### 认证错误码

- `401 UNAUTHORIZED`：缺少或无效 Bearer token；
- `401 TOKEN_EXPIRED`：access token 过期，应先调用 refresh；
- `401 INVALID_CREDENTIALS`：登录用户名/密码错误或账号禁用；
- `401 INVALID_REFRESH_TOKEN`：refresh token 无效、过期、已撤销或检测到复用；
- `403 FORBIDDEN`：当前角色没有该接口权限；
- `400 USER_EXTENSION_REQUIRED`：账号没有绑定分机，但调用了自服务接口。

## 角色与权限

除登录、刷新、健康检查、`/fs/xml` 外，所有接口都需要 JWT。权限模型：

- 页面权限：`<页面路径点分>.view`，例如 `/monitor/agent` → `monitor.agent.view`；控制页面/菜单及页面自身读取接口；
- 操作权限：逐动作定义（如 `monitor.listen`、`monitor.whisper`、`monitor.barge`、`monitor.stop`、`monitor.call.hangup`、`organize.role.edit`），一个操作接口只绑定一个操作权限码；
- 多个页面共享的操作只定义一个权限码（如监听在坐席状态/实时通话页共用 `monitor.listen`）；
- 锁定保护基于权限而非角色名：任意写操作完成后至少保留一个启用用户拥有 `organize.role.edit`；
- 共享读取接口允许显式声明的页面 `view` 任意一个（例如 `/agents` 允许 `monitor.agent.view`、`monitor.realtime.view`、`monitor.wallboard.view`、`report.operation.view`、`monitor.call.view`）；
- 自服务 `/api/v1/me/*` 只需登录，不需要操作权限；`/api/v1/auth/*`（除登录/刷新）、`/version`、`/query-policies`、`/events/tickets` 登录即可；
- 管理员由 `auth.bootstrap` 显式配置初始角色与权限；代码不内置默认角色权限表。

## 健康检查

```http
GET /healthz
GET /readyz
```

`/readyz` 检查数据库连接、至少一个 FreeSWITCH ESL 节点，以及所有配置节点已完成
clean-slate 恢复（恢复中返回 `503 NODE_RECOVERING`）。它不代表：

- 某个 domain 对应的所有节点都可用；
- 配置协调不处于 pending；
- CDR / 审计 writer 没有积压；
- edge 模式下注册状态完整。

当前只支持维护窗口重启，不提供优雅下线；启动或 ESL 重连时会先挂断存量通道
再开放节点，不接管旧通话。部署边界见 `docs/deployment-boundaries.md`。

## 内部注册推送（SIP edge / Kamailio）

当分机注册在外部 SIP edge（例如 Kamailio）时，edge 在 `REGISTER` 成功后调用：

```http
POST /internal/sip/registrations
Authorization: Bearer <telephony.edge.push_token>
Content-Type: application/json
```

也支持用 `X-OpenCC-Edge-Token: <token>` 传递同一个 token。

```json
{
  "event": "register",
  "domain": "tenant-a.com",
  "device_number": "1001",
  "contact": "sip:1001@203.0.113.10:5060",
  "received_from": "203.0.113.10:5060",
  "user_agent": "MicroSIP/3.21.3",
  "profile": "edge",
  "registrar": "kamailio-1",
  "expires_in_seconds": 300
}
```

- `event`：`register` / `unregister` / `expire`；
- `expires_in_seconds <= 0` 等同注销；
- `unregister` / `expire` 只需要 `domain` 和 `device_number`；
- 成功返回 `204 No Content`；错误返回统一 JSON 错误信封 `{code,message,data:null,request_id}`；
- 鉴权使用 `telephony.edge.push_token` 或 `telephony.edge.allowed_cidrs`，两者都未配置时接口拒绝所有请求；
- 注册状态按 `expires` 惰性过期；不提供周期性全量同步。opencc 重启后，分机在下次 REGISTER 前显示为未注册，ACD 不会分配。

当 `telephony.edge.gateway` 或 `telephony.edge.address` 配置后，ACD/监控/转接的坐席 leg 会走 edge，而不是 `user/<ext>@<domain>`。

注意：edge 注册推送 + ACD 当前属于联调能力，不是生产承诺。推送的
`registrar`（例如 `kamailio-1`）与 ACD 分配使用的 FreeSWITCH node 名不是同一
命名空间；启用前必须确认节点亲和语义。多节点方案的正式方向是 Kamailio 前置
负责注册与节点选择（见 `docs/deployment-boundaries.md`）。

## 系统

```http
GET  /api/v1/version
GET  /api/v1/system/status
GET  /api/v1/system/nodes
GET  /api/v1/system/config/status
POST /api/v1/system/config/reload
POST /api/v1/system/esl/api   # 仅 debug.enabled=true 时注册
```

`GET /api/v1/system/nodes` 返回当前配置的节点名称、连接状态和节点状态，供
Originate / 转接选择 `node`（不暴露节点地址），也供系统状态页的节点卡片使用。
拥有 `system.status.nodes` 或 `monitor.call.view` 任一权限即可访问；`/system/status`
的诊断统计（运行时长、活跃通话、完整节点统计）要求 `system.status.runtime`：

```json
{
  "nodes": [
    {"name": "fs1", "connected": true}
  ]
}
```

`GET /api/v1/system/config/status` 返回配置协调状态：

```json
{
  "generation": 12,
  "routing_generation": 12,
  "queues_applied_generation": 12,
  "gateways_applied_generation": 11,
  "pending": true,
  "loaded_at": "2026-12-09T10:00:00+08:00",
  "last_attempt_at": "2026-12-09T10:01:00+08:00",
  "last_success_at": "2026-12-09T10:00:00+08:00",
  "last_error": "",
  "consecutive_failures": 0,
  "device_count": 2,
  "inbound_route_count": 1,
  "trunk_count": 3,
  "outbound_route_count": 2,
  "queue_count": 2
}
```

配置写接口只在数据库提交失败时返回错误；提交成功后由统一的 ConfigController
异步加载 desired snapshot，并依次更新路由快照、ACD 队列和 FreeSWITCH gateway。
客户端不需要重复提交。`pending` 表示路由、队列或 gateway 尚未收敛到
`generation`；`last_error`、`consecutive_failures`、各 `*_applied_generation`
用于观察后台重试进度，失败时 controller 会按 1s→30s 退避重试。

`POST /api/v1/system/config/reload` 触发一次配置协调（无需请求体），返回
`202 {"result":"reconcile_requested"}`；不会等待 FreeSWITCH 命令完成，可通过
`system/config/status` 观察结果。

`POST /api/v1/system/esl/api`：

```json
{
  "node": "fs1",
  "command": "status"
}
```

仅用于阶段 1 调试；默认不注册，生产环境不要开启。

## 设备 / directory

设备配置存数据库 `devices` 表，`/fs/xml` 的 `directory` 从这里生成。
运行时注册/坐席状态不在这里，由 telephony Runtime 维护。

```http
GET    /api/v1/devices
POST   /api/v1/devices
GET    /api/v1/devices/{number}
PUT    /api/v1/devices/{number}
DELETE /api/v1/devices/{number}
```

创建：

```json
POST /api/v1/devices
{
  "number": "1001",
  "display_name": "pjsua A",
  "password": "Pwd#1001",
  "call_timeout": 30,
  "user_context": "default",
  "caller_id_name": "pjsua A",
  "caller_id_number": "1001",
  "enabled": true
}
```

- 响应不返回 `password`，只返回 `password_set: true/false` 和 `revision`；
- 列表会返回 disabled 设备；`/fs/xml` directory 只返回 enabled 设备；
- `PUT` 必须带 `revision`，版本不匹配返回 `409 CONFIG_REVISION_CONFLICT`；
- `PUT` 时 `password` 为空表示保留原密码，`enabled` 省略表示保留原值，其他字段按请求替换；
- `contact` 目前只保存，directory 的 domain dial-string 仍使用默认值；
- 新增/修改后下一次 REGISTER/认证立即生效；已经存在的注册不会被主动踢掉，
  需要等待过期或手工 `flush_inbound_reg`；
- 禁用/删除设备后，后续认证返回 user not found。

错误码：

- `404 DEVICE_NOT_FOUND`：设备不存在；
- `409 DEVICE_EXISTS`：同 domain/number 已存在；
- `400 INVALID_ARGUMENT`：number/password/call_timeout 等非法；
- `404 DOMAIN_NOT_FOUND`：当前 domain 未初始化；
- `503 DEVICE_STORE_UNAVAILABLE`：设备存储未配置；
- `504 DEVICE_STORE_TIMEOUT`：数据库请求超时；
- `500 DEVICE_STORE_ERROR`：数据库或内部错误。

## Inbound route

被叫号码到 flow 的路由按 `domain + destination` 精确匹配；没有命中时回退到
当前 domain 自己的 `default` flow；route 引用的 flow 必须在同一 domain 存在。

```http
GET    /api/v1/inbound-routes
POST   /api/v1/inbound-routes
GET    /api/v1/inbound-routes/{destination}
PUT    /api/v1/inbound-routes/{destination}
DELETE /api/v1/inbound-routes/{destination}
```

创建：

```json
POST /api/v1/inbound-routes
{
  "destination": "4008001234",
  "flow_id": "support",
  "flow_version": 0,
  "enabled": true
}
```

- `destination` 是精确被叫号码，允许 `+ * # . @ - _` 等字符；
- `flow_id` 必须是当前 domain 已发布（存在 flow release）的流程；非 0 的 `flow_version` 必须是对应流程的已存在版本；
- `flow_version=0` 表示跟随该 flow 当前的 active release，入口 dialplan 会解析成
  具体版本；
- 创建/更新时校验 flow 或具体版本是否存在；
- 路由禁用或删除后，该被叫号码回到 `default` flow；
- `/fs/xml` 读取内存配置快照，修改成功后自动重建，不需要重启；
- `PUT` 必须带 `revision`，冲突返回 `409 CONFIG_REVISION_CONFLICT`。

错误码：

- `404 INBOUND_ROUTE_NOT_FOUND`：路由不存在；
- `409 INBOUND_ROUTE_EXISTS`：同 domain/destination 已存在；
- `400 INVALID_ARGUMENT`：destination/flow_id/version 非法；
- `503 INBOUND_ROUTE_STORE_UNAVAILABLE`：路由存储未配置。

## Trunk

trunk 是外呼线路，全部配置存数据库，支持三种模式：

- `peer`：点对点/IP 白名单，不注册；
- `register`：FreeSWITCH 注册到外部线路；
- `remote_register`：外部网关注册到 FreeSWITCH。

```http
GET    /api/v1/trunks
POST   /api/v1/trunks
GET    /api/v1/trunks/{name}
GET    /api/v1/trunks/{name}/state
PUT    /api/v1/trunks/{name}
DELETE /api/v1/trunks/{name}
```

创建示例：

```json
{
  "name": "carrier-a",
  "trunk_mode": "register",
  "profile": "default",
  "gateway_name": "carrier-a",
  "proxy": "sip.carrier.example:5060",
  "transport": "udp",
  "username": "10086",
  "password": "secret",
  "from_domain": "carrier.example",
  "expire_seconds": 600,
  "retry_seconds": 30,
  "caller_id_number": "4008001234",
  "enabled": true
}
```

remote_register 示例：

```json
{
  "name": "customer-gw",
  "trunk_mode": "remote_register",
  "register_user": "gw100",
  "register_password": "secret",
  "caller_id_number": "gw100",
  "enabled": true
}
```

说明：

- 当前只支持 `profile=default`；多 profile 后续扩展；
- `peer`/`register` 用于生成 `sofia.conf` 中的 gateway；
- `gateway_name` 省略时按 domain+name 自动生成；
- `peer` 不保存用户名密码，按 IP 白名单；
- `register` 必须提供 `proxy`、`username`、`password`；
- `remote_register` 不生成 gateway，`register_user/password` 会合并进 directory；
- trunk 的 `register_user` 不能与同 domain 的 device number 冲突；
- 密码不回显，只返回 `password_set` / `register_password_set`；
- `PUT` 必须带 `revision`，冲突返回 `409 CONFIG_REVISION_CONFLICT`；
- trunk 变更后 ConfigController 会比较 desired gateway 集合并触发 `reloadxml` + `sofia profile <profile> rescan`；
- 删除/禁用 gateway 会先 `killgw`；
- `GET .../state` 返回 remote_register 的 SIP 注册状态，或 register gateway 的
  `sofia status gateway` 文本。

错误码：

- `404 TRUNK_NOT_FOUND`；
- `409 TRUNK_EXISTS`；
- `409 TRUNK_IN_USE`：仍有 outbound route 引用；
- `409 DIRECTORY_USER_EXISTS`：remote_register 用户名与设备冲突；
- `409 CONFIG_REVISION_CONFLICT`；
- `400 INVALID_ARGUMENT`：模式字段组合或号码格式非法；
- `503 TRUNK_STORE_UNAVAILABLE`。

## Outbound route

```http
GET    /api/v1/outbound-routes
POST   /api/v1/outbound-routes
GET    /api/v1/outbound-routes/{name}
PUT    /api/v1/outbound-routes/{name}
DELETE /api/v1/outbound-routes/{name}
```

```json
{
  "name": "mobile",
  "priority": 10,
  "match_prefix": "9",
  "strip_digits": 1,
  "prepend": "0",
  "trunk_name": "carrier-a",
  "caller_id_mode": "trunk",
  "caller_id_number": "",
  "enabled": true
}
```

- 匹配规则：最长 `match_prefix` 优先，同前缀按 `priority`；
- 被叫处理：先去掉 `strip_digits` 位，再拼 `prepend`；
- `caller_id_mode`：`trunk` / `device` / `custom`；
- `trunk_name` 必须是同 domain 下 enabled 的 trunk；
- `PUT` 必须带 `revision`；
- 不支持正则，只有前缀匹配。

## 流程管理

流程严格按 `domain + flow_id` 隔离，版本不可变。

```http
GET    /api/v1/flow-kinds
GET    /api/v1/flows?q=&limit=&offset=
POST   /api/v1/flows
GET    /api/v1/flows/{flow_id}
GET    /api/v1/flows/{flow_id}/versions?limit=&offset=
GET    /api/v1/flows/{flow_id}/versions/options?q=&limit=&offset=
GET    /api/v1/flows/{flow_id}/versions/{version}
POST   /api/v1/flows/{flow_id}/versions
POST   /api/v1/flows/{flow_id}/publish     {"version": 2}
POST   /api/v1/flows/{flow_id}/rollback    {"version": 1}
POST   /api/v1/flows/{flow_id}/validate

GET    /api/v1/flow-runs?call_id=&flow_id=&status=&limit=&offset=
GET    /api/v1/flow-runs/stats?flow_id=&status=&from=&to=
GET    /api/v1/flow-runs/{run_id}
```

创建流程：

```json
POST /api/v1/flows
{
  "flow_id": "support",
  "name": "support ivr",
  "start": "queue",
  "fallback": "apology",
  "nodes": [
    {"id":"queue","runnable":"queue","arguments":{"queue_name":"support"},
     "transitions":[{"result":"@timeout","next":"apology"},{"result":"@error","next":"apology"}]},
    {"id":"apology","runnable":"playback","arguments":{"sound":"spec/busy.wav"},
     "transitions":[{"result":"@success","next":"hangup"},{"result":"@error","next":"hangup"}]},
    {"id":"hangup","runnable":"hangup","arguments":{"cause":"NORMAL_CLEARING"}}
  ]
}
```

`@overflow` 没有专用边时按失败结果处理：有 `@error` 边走 `@error`，否则走流程的 `fallback`。

- 初始版本为 `version=1`，创建流程时自动设为 active；
- 新版本用 `POST .../versions` 自动递增，只创建 revision，不改变 active；
- `POST .../publish` 将 active release 指针移动到不早于当前 active 的版本；
  `POST .../rollback` 只能移动到严格早于当前 active 的历史版本；方向不匹配返回
  `409 FLOW_VERSION_ACTION_MISMATCH`（不会改变 active 指针），两个接口分别要求
  `route.flow.publish` 与 `route.flow.rollback` 权限；
- `GET /flows/{flow_id}` 默认返回 active 版本，`?version=N` 查指定 revision；
- `GET /flows` 分页返回每个 flow 的 `latest_version` 和 `active_version`（`q` 按 flow_id/名称过滤）；`GET /flows/{flow_id}/versions` 按版本倒序分页；
- 发布/回滚后刷新配置快照，新通话使用解析出的具体版本；进行中的 FlowActor
  固定使用已加载版本，缓存按不可变具体版本索引，无需手工失效；
- 每个配置 domain 在启动时初始化自己的 `default` flow v1；不存在跨 domain 回退；
- 创建/新增版本会执行发布校验；`errors` 会拒绝发布，`warnings` 会随响应返回；
- `flow-runs` 返回流程运行摘要和节点执行记录，按 `call_id/flow_id/status` 过滤并支持 `limit/offset` 分页，时间窗遵循统一约定（`flow_runs` 策略，按 `started_at` 过滤，响应附带 `window`），按 token 所属 domain 隔离；FlowRun 只是观测/审计记录，不包含流程变量、子流程调用栈或等待状态，也不支持恢复/重放执行；
- `flow-runs/stats` 按 flow/version/status 聚合运行次数、平均/最大耗时，`from`/
  `to` 使用 RFC3339；
- 已结束的运行记录默认保留 7 天，由 `cdr.flow_run_retention` /
  `cdr.flow_run_purge_interval` 控制清理。

发布校验失败示例：

```json
{
  "code": "FLOW_INVALID",
  "message": "flow is invalid: play: NO_ERROR_EDGE: node can fail but has no @error transition and the flow has no fallback",
  "request_id": "..."
}
```

dry-run 校验：

```http
POST /api/v1/flows/{flow_id}/validate
POST /api/v1/flows/{flow_id}/validate?version=2
```

- 带 JSON body 时校验提交的定义，不落库；
- 不带 body 时校验已存储版本，默认 active 版本；
- 始终返回 `200`（存储错误除外）：

```json
{
  "flow_id": "support",
  "valid": false,
  "errors": [
    {"node_id": "play", "code": "NO_ERROR_EDGE", "message": "..."}
  ],
  "warnings": [
    {"node_id": "", "code": "NO_FALLBACK", "message": "..."}
  ]
}
```

流程错误码：

- `404 FLOW_NOT_FOUND`：流程或版本不存在；
- `409 FLOW_EXISTS`：同 domain 下 flow_id 已存在；
- `400 FLOW_INVALID`：结构/参数/lint 校验失败；
- `503 FLOW_STORE_UNAVAILABLE`：流程存储未配置；
- `500 FLOW_STORE_ERROR`：数据库或内部错误。

`GET /api/v1/flow-kinds` 返回注册的节点类型元数据（字段、类型、必填、范围、枚举、
默认值、结果列表和流程级限制），供 Web 画布编辑器生成表单与出线口；元数据由
`internal/ivr` 的注册表反射生成，与服务端校验同源。

流程定义可选携带编辑器布局，服务端原样随版本存储、不参与编译：

```json
"layout": {"nodes": {"welcome": {"x": 120, "y": 80}}}
```

校验问题的 `errors` / `warnings` 在原有 `node_id`、`code`、`message` 基础上，
可选携带 `field`（参数名）和 `transition_result`（结果/连线），供编辑器精确定位：

```json
{"node_id":"menu","field":"regexp","code":"INVALID_REGEXP","message":"..."}
```

节点参数、fallback 语义和 lint 规则见 `docs/flows.md`。

## 队列管理

队列严格按 `domain + name` 隔离，同名队列在不同 domain 下互相独立。

```http
GET    /api/v1/queues
POST   /api/v1/queues
GET    /api/v1/queues/{name}
GET    /api/v1/queues/{name}/state
PUT    /api/v1/queues/{name}
DELETE /api/v1/queues/{name}
PUT    /api/v1/queues/{name}/members
```

创建 / 更新：

```json
{
  "name": "support",
  "strategy": "longest_idle_agent",
  "max_wait_seconds": 120,
  "ring_timeout_seconds": 30,
  "retry_delay_seconds": 5,
  "wrap_up_seconds": 15,
  "max_waiting_calls": 100,
  "service_level_target_seconds": 20,
  "moh": "local_stream://default",
  "tts_engine": "tts_commandline",
  "tts_voice": "zh",
  "announce_template": "您当前排在第{position}位，请稍候。",
  "announce_interval_seconds": 30,
  "enabled": true,
  "members": [
    {"user_id": 1, "penalty": 0, "enabled": true},
    {"user_id": 2, "penalty": 1, "enabled": true}
  ]
}
```

- `PUT` 是完整替换：未提供的字段使用默认值，未提供 `members` 会清空成员；
  仅更新成员请使用 `PUT .../members`；两个接口统一要求 `setting.queue.edit` 权限
  （不再单独提供 `setting.queue.members`）；
- `PUT` 和 `PUT .../members` 必须带 `revision`（必须大于 0，缺失或 0 返回
  `400 VERSION_REQUIRED`），冲突返回 `409 CONFIG_REVISION_CONFLICT`；
- 队列成员必须指向同 domain 下已存在、启用且启用了 ACD 的用户账号（HTTP 层校验）；数据库复合外键还会保证队列与用户属于同一 domain；
- 服务写入 `queues`/`queue_members` 后通知 ConfigController，由它用完整队列集合调用 ACD `ReloadAll`；
- `strategy` 支持 `longest_idle_agent`（最长空闲）、`round_robin`（轮询）、
  `fewest_calls`（最少已接听）、`least_talk_time`（最短累计通话）、`random`（最低
  penalty 组内随机）；后三种使用进程内累计的 `stats.answered` / `stats.talk_seconds`，
  进程重启后归零；
- `penalty` 越小优先级越高；
- `max_wait_seconds` 为等待秒数；`ring_timeout_seconds` 最大 55 秒；
  `max_waiting_calls > 0` 为显式等待上限（最大 10000）；`0` 表示按队列 enabled
  成员数自动取 `2 × 成员数`（最小 20、最大 1000）；`-1` 表示不限制；
- `acd.max_waiting_calls_per_domain` 可限制同一 domain 下所有队列的等待人数
  总和，`0` 表示不启用；建议按 1.5~2 × 该域坐席数配置；
- `moh` 默认 `local_stream://default`；设为 `none` 关闭等待音乐；
- TTS 播报通过 FreeSWITCH `speak:tts_commandline|<voice>|<text>` 执行，
  `tts_engine` 默认 `tts_commandline`；
- `announce_template` 支持 `{position}`、`{wait_seconds}`、`{queue}`；
- `announce_interval=0` 关闭播报；播报时暂停 MOH，播放结束后恢复；
- TTS 依赖 FreeSWITCH 上可用的 `tts_commandline` 命令和 voice；合成失败时
  记录日志并恢复 MOH；
- 流程 `queue` 节点只引用队列名，配置修改不需要改 flow；
- 队列删除/禁用后，等待中的 caller 收到 `@error` 路由，队列尝试结果记为
  `unavailable`；只有入口队列满才是 `@overflow`（结果 `overflow`）。

### 队列实时状态

```http
GET /api/v1/queues/{name}/state
```

```json
{
  "domain": "test.local",
  "name": "support",
  "enabled": true,
  "strategy": "longest_idle_agent",
  "max_waiting_calls": 100,
  "waiting_calls": 2,
  "longest_wait_seconds": 42,
  "assigned_agents": 1,
  "agents": {
    "total": 3,
    "available": 1,
    "not_ready": 0,
    "paused": 1,
    "wrap_up": 0,
    "busy": 1,
    "logged_out": 0
  },
  "stats": {
    "enqueued": 9,
    "answered": 5,
    "abandoned": 1,
    "canceled": 0,
    "timeout": 2,
    "overflow": 1,
    "unavailable": 0,
    "node_restart": 0
  }
}
```

- `waiting_calls` 是当前在队列中等待的 caller 数；已经分配给坐席、正在振铃/通话的不算 waiting；
- `max_waiting_calls` 是当前生效的等待上限（`0` 自动值解析后的结果；`-1` 表示不限制）；
- `assigned_agents` 是当前分配给该队列的坐席数，包含振铃中和已桥接；
- `agents.total` 只统计 enabled 的队列成员；`available` 表示当前可被 ACD 分配；
- `stats` 是进程内累计计数，服务重启或队列删除/重建后归零；`enqueued` 是成功入队数，不包含入口 overflow；`node_restart` 记录 ESL 重连清理导致的等待结束，不计入 `abandoned`；`canceled` 记录 flow 取消或平台关闭导致的未接通结束，单独计数不并入 `abandoned`；`unavailable` 记录等待中队列被禁用/删除释放的等待者，不计入 `overflow`；
- `longest_wait_seconds` 是当前 waiting_calls 中最长等待秒数。

### 等待电话（REST 回退）

```http
GET /api/v1/queues/waiting?queue_name=
```

返回当前 domain 中仍在队列等待（尚未分配）的 caller 列表，供控制台在 WebSocket
断线时轮询回退。仅 `admin` / `supervisor` 可访问，按 token domain 隔离；可选
`queue_name` 精确过滤。

```json
{
  "waiting": [
    {
      "call_id": "...",
      "node": "fs1",
      "queue_attempt_id": "...",
      "queue_name": "support",
      "caller": "13800138000",
      "callee": "9999",
      "direction": "inbound",
      "enqueued_at": "2026-12-21T10:00:00Z",
      "max_wait_seconds": 120
    }
  ]
}
```

项结构与 WebSocket `queue.waiting.changed` 快照/增量项一致；队列服务不可用时返回
`503 QUEUE_UNAVAILABLE`。

队列错误码：

- `404 QUEUE_NOT_FOUND`：队列不存在；
- `409 QUEUE_EXISTS`：同 domain 下队列名已存在；
- `400 INVALID_ARGUMENT`：名称/strategy/成员/时长非法；
- `503 QUEUE_UNAVAILABLE`：队列服务未配置或不可用。

## 分机控制（推荐）

业务调用方使用分机号控制，不需要保存 `call_id`。分机在 **domain 内** 唯一；
同一分机号可以出现在多个 domain。一个 `{domain, number}` 同一时间最多
一个活跃通话；振铃、通话、保持期间都视为 busy。

显式指定分机：

```http
GET  /api/v1/devices/{number}
POST /api/v1/devices/{number}/answer
POST /api/v1/devices/{number}/hangup
POST /api/v1/devices/{number}/transfer
POST /api/v1/devices/{number}/hold
POST /api/v1/devices/{number}/unhold
POST /api/v1/devices/{number}/mute
POST /api/v1/devices/{number}/unmute
```

如果登录账号绑定了分机，可以省略 `{ext}`，直接使用当前账号的分机：

```http
GET  /api/v1/me/device
POST /api/v1/me/device/answer
POST /api/v1/me/device/hangup
POST /api/v1/me/device/transfer
POST /api/v1/me/device/hold
POST /api/v1/me/device/unhold
POST /api/v1/me/device/mute
POST /api/v1/me/device/unmute
POST /api/v1/me/device/dtmf
POST /api/v1/me/device/consult
POST /api/v1/me/device/consult/complete
POST /api/v1/me/device/consult/cancel
GET  /api/v1/me/device/consult
POST /api/v1/me/device/release
POST /api/v1/me/agent/wrap-up
POST /api/v1/me/agent/wrap-up/done
GET  /api/v1/me/disposition-codes
```

账号没有绑定分机时，自服务接口返回 `400 USER_EXTENSION_REQUIRED`。

### 查询分机状态

```http
GET /api/v1/devices/1001
```

空闲：

```json
{
  "number": "1001",
  "domain": "test.local",
  "state": "idle",
  "registration": {
    "registered": true,
    "contact": "sip:1001@192.168.6.76:5062",
    "user_agent": "pjsua",
    "profile": "default",
    "registrar": "fs1",
    "network_ip": "192.168.6.76",
    "network_port": 5062,
    "registered_at": "2026-12-08T10:00:00+08:00",
    "expires_at": "2026-12-08T11:00:00+08:00"
  }
}
```

`registration` 来自 FreeSWITCH `sofia::register` / `sofia::unregister` 事件，
是运行时状态；服务重启后需要分机重新注册才会恢复。未注册时
`registration.registered=false`，其余字段省略。

```json
{
  "number": "1001",
  "domain": "test.local",
  "state": "idle",
  "registration": {"registered": false}
}
```

通话中：

```json
{
  "number": "1001",
  "domain": "test.local",
  "state": "talking",
  "registration": {"registered": true},
  "call": {
    "call_id": "2f1c...",
    "node": "fs1",
    "state": "bridged",
    "direction": "inbound",
    "peer": "13800138000",
    "leg_id": "e3a1...",
    "leg_role": "agent",
    "started_at": "2026-12-07T15:20:00+08:00"
  }
}
```

`state` 取值：`idle`、`reserved`、`ringing`、`talking`、`held`。
`reserved` 表示分机已被某个待建立的呼叫占用，通常只出现很短暂的时间。
`held` 表示分机当前活跃 leg 自身被 hold，或其当前 bridge peer 被 hold；无关 leg
被 hold 不会影响该分机状态。分机接口发起的 hold/unhold 作用于当前 bridge peer。

如果该设备当前登录了 ACD 用户，响应会额外带 `current_user`：

```json
{
  "number": "1001",
  "domain": "test.local",
  "state": "idle",
  "current_user": {"user_id": 1, "acd_state": "available"}
}
```

完整的坐席状态见 `GET /api/v1/agents` 或 `GET /api/v1/users/{id}`。

`agent.state` 取值：`logged_out`、`available`、`paused`、`wrap_up`。
`wrap_up` 由 `wrap_up_until` 派生，不是持久状态。分机的 `state` 和
`agent.state` 是正交的：例如坐席已登录但正在接普通呼叫时，`state=talking`、
`agent.state=available`。

### 坐席登录 / 暂停

```http
GET  /api/v1/agents
POST /api/v1/devices/1001/agent/login   {"user_id": 1}
POST /api/v1/devices/1001/agent/logout
POST /api/v1/devices/1001/agent/pause?reason=break
POST /api/v1/devices/1001/agent/resume
```

账号绑定分机后，可使用自服务路径（无需传 `1001`）：

```http
POST /api/v1/me/agent/login
POST /api/v1/me/agent/logout
POST /api/v1/me/agent/pause?reason=break
POST /api/v1/me/agent/resume
```

- `login` 后坐席才参与 ACD 分配；默认新设备是 `logged_out`；
- `pause` 只影响 ACD 分配，不阻止直接转接/呼入；
- 正在振铃或通话中的坐席不能 `logout/pause`，返回 `409 AGENT_BUSY`；
- 话后处理期间坐席保持 `wrap_up`，到期后自动回到 `available`；
- `idle_since`（`available` 且无当前 assignment 时返回）是该坐席可再次参与
  ACD 分配的时刻（登录/恢复、通话结束、话后处理到期或冷却结束），
  `longest_idle_agent` 策略按它排序选择坐席；
- `GET /api/v1/agents` 与坐席动作响应会返回 `wrap_up_call_id`、`wrap_up_queue_name`
  （当前话后对应的通话与队列）以及 `last_call_id`、`last_call_node`、`last_queue_name`
  （最近一通已结束通话，供超时后补录结果码）。

响应：

```json
{
  "result": "agent_paused",
  "agent": {
    "user_id": 1,
    "domain": "test.local",
    "acd_state": "paused",
    "pause_reason": "break",
    "state_since": "2026-12-08T10:05:00+08:00",
    "stats": {"answered": 12, "missed": 1, "talk_seconds": 3600}
  }
}
```

### 挂断

```http
POST /api/v1/devices/1001/hangup?cause=USER_BUSY
POST /api/v1/me/device/hangup?scope=leg&cause=CALL_REJECTED
```

默认语义是整个 Call 挂断（`scope=call`）；自服务接口支持 `scope=leg` 只挂断当前
账号分机自己的 leg，例如坐席拒接 ACD offer 时让客户继续留在队列中。需要把客户
送回流程（而非挂断整个呼叫）时使用 `POST /api/v1/me/device/release`。

### 转接

```http
POST /api/v1/devices/1001/transfer
Content-Type: application/json

{
  "target": "1002",
  "target_domain": "test.local",
  "transfer_mode": "device"
}
```

`target_domain` 可选；不传时默认当前登录账号的 domain。当前版本禁止跨 domain
转接，显式传其他 domain 返回 `403 CROSS_DOMAIN_FORBIDDEN`；跨 domain 能力后续
配合平台管理员角色再开放。

`transfer_mode` 必填（`device` / `dialplan`），不再根据 `target` 猜测默认值。
`device` 模式由 opencc 自己 originate 目标分机，目标应答后执行 `uuid_bridge`，
不依赖 `default` context 或外部 Lua/dialplan。目标 leg 会带上 `cc_device_number`、
`cc_domain` 和当前 `cc_call_id`，因此分机 API 可以直接看到目标分机。

- 分机有两方通话时：目标分机桥接到分机的对端 leg（`anchor=对端`），桥接完成后
  释放分机自己的 leg（`replace=分机当前活跃 leg`，blind transfer 语义）；
- 分机只有一条 leg 时：目标分机直接桥接到这条 leg；
- 成功响应包含 `connect_id`、`anchor_leg_id`、`replace_leg_id` 等字段，最终桥接
  结果由事件和 CDR 记录；
- `source_leg_id` 是 Call 级精确控制字段，分机接口禁止传（传了返回
  `400 INVALID_ARGUMENT`）。

如果确实要转给外部 dialplan/中继，显式传：

```json
{
  "target": "some-destination",
  "context": "default",
  "transfer_mode": "dialplan"
}
```

此时 opencc 使用 `uuid_transfer`，目标是否可达由外部 dialplan 负责。`context`
只在 `dialplan` 模式允许；`device` 模式传 `context` 返回 `400 INVALID_ARGUMENT`。

### 保持 / 静音

```http
POST /api/v1/devices/1001/hold
POST /api/v1/devices/1001/unhold
POST /api/v1/devices/1001/mute
POST /api/v1/devices/1001/unmute
```

- `hold/unhold` 操作分机当前活跃 leg 的 bridge peer；没有 bridge peer 时返回
  `409 CALL_NOT_BRIDGED`，不会回退到分机自己的 leg；
- `mute/unmute` 操作分机自己的活跃 leg；
- hold/mute 状态是 leg 属性，命令成功后才会更新；重复请求同一目标状态是幂等的，
  不会重复下发 FreeSWITCH 命令。

控制接口返回：

```json
{
  "result": "hangup_requested",
  "device_number": "1001",
  "domain": "test.local",
  "call_id": "2f1c...",
  "node": "fs1"
}
```

`call_id` 仅用于日志/排查；调用方不需要保存。

### 分机错误码

- `400 INVALID_ARGUMENT`：分机号/目标/context 非法；
- `400 DOMAIN_NOT_CONFIGURED`：domain 没有配置对应节点；
- `409 EXTENSION_IDLE`：分机当前没有活跃通话；
- `409 EXTENSION_BUSY`：分机已有活跃通话，不能再分配/发起；
- `409 AGENT_BUSY`：坐席正在振铃/通话，不能 logout/pause；
- `409 AGENT_NOT_LOGGED_IN`：坐席尚未 login；
- `404 AGENT_NOT_FOUND`：坐席状态不存在（从未 login 且没有运行状态）；
- `409 CALL_NOT_ACTIVE`：分机通话没有可控制的 leg；
- `409 LEG_NOT_ACTIVE`：目标 leg 已结束；
- `409 CALL_NOT_BRIDGED`：hold/unhold 或转接需要 bridge peer，但当前没有桥接对端；
- `409 DEVICE_STATE_CHANGED`：控制命令解析期间设备绑定已变化；
- `403 CROSS_DOMAIN_FORBIDDEN`：尝试跨 domain 转接；
- `409 CROSS_NODE_TRANSFER_UNSUPPORTED`：目标分机不在当前 FS 节点；
- `409 NODE_AMBIGUOUS`：domain 对应多个节点，需要指定节点；
- `409 CONNECT_BUSY`：该 Call 已有进行中的 originate + bridge；
- `503 CONNECT_UNAVAILABLE`：ConnectManager 未配置；
- `503 ESL_UNAVAILABLE`：节点不可用；
- `502 ESL_ERROR`：FreeSWITCH 命令执行失败。

### DTMF 发送

```http
POST /api/v1/me/device/dtmf
POST /api/v1/devices/{number}/dtmf
POST /api/v1/calls/{call_id}/legs/{leg_id}/dtmf
```

```json
{"digits":"123#","duration_ms":300,"target":"peer"}
```

- `digits`：1–32 位 `0-9 A-D * #`，字母规范化为大写；
- `target`：`peer`（默认，分机自己的 leg 发送、对端听到）或 `self`（对端发送、本端听到；要求已桥接）；
- `duration_ms`：0–5000，省略由 FreeSWITCH 决定；
- 设备/leg 级接口要求 `monitor.call.dtmf` 权限；`/me/device/dtmf` 为坐席自助；
- 命令为 `uuid_send_dtmf <senderLeg> <digits>[@duration_ms]`，日志只记录位数不记录内容。

### 咨询转接

坐席与客户通话时可发起咨询：先用 `ConnectManager` 呼起目标分机并让客户进入 `local_stream://default`
等待音（客户 leg 设置 `cc_consult_hold=true`，`wait_bridge_end` 不会把该拆桥当成通话结束），
目标应答后完成/取消。

```http
POST /api/v1/me/device/consult          {"target":"1003","target_domain":"test.local","timeout_seconds":30}
POST /api/v1/me/device/consult/complete
POST /api/v1/me/device/consult/cancel
GET  /api/v1/me/device/consult
```

响应 `{"result":"consult_started","consult":{...}}`；`GET` 返回 `{"consult":{...}}` 或 `{"consult":null}`。
`consult.state` 取值：`starting`、`ringing`（目标振铃）、`talking`（坐席与目标通话、客户保持）、
`completing`、`canceling`。`complete` 仅在 `talking` 可用，`cancel` 在 `ringing/talking` 可用。

- 完成：桥接客户↔目标并释放坐席 leg，清空保持标记与等待音；
- 取消：目标未应答时取消 originate 并清空保持；目标已应答时桥接客户↔坐席并挂断目标；
- 目标未接/挂断时自动取消并清理；坐席挂断时目标已应答则自动完成，否则取消；客户挂断时取消并挂断目标；
- 错误：`409 CONSULT_ACTIVE`、`409 CONSULT_NOT_ACTIVE`、`409 CONSULT_NOT_ANSWERED`、
  `409 CONSULT_BUSY`、`409 CALL_NOT_BRIDGED`、`503 CONSULT_UNAVAILABLE`、`502 CONSULT_FAILED`。

### 释放坐席回队

流程在 `wait_bridge_end` 上路由了 `@released` 时，坐席可把自己从客户通话中释放，客户保留在
flow 上继续后续节点（典型为回到队列）：

```http
POST /api/v1/me/device/release
```

- 客户 leg 未设置 `cc_release_supported=true`（流程未路由 `@released`）返回 `409 RELEASE_UNSUPPORTED`；
- 读取/维护 `cc_release_count`，达到 3 次返回 `409 RELEASE_LIMIT`；
- 设置 `cc_release_count` 与 `cc_release_requested=true` 后只挂断坐席 leg；客户 leg 依靠
  `park_after_bridge` 继续驻留，`wait_bridge_end` 在下一个 `CHANNEL_UNBRIDGE` 返回 `@released`；
- 流程通常写成 `queue → @success → wait_bridge_end → @released → queue(priority=true)`。

### 结果码与话后小结

```http
GET    /api/v1/disposition-codes?queue_name=&enabled=true
POST   /api/v1/disposition-codes
PUT    /api/v1/disposition-codes/{id}
DELETE /api/v1/disposition-codes/{id}
POST   /api/v1/me/agent/wrap-up            {"code":"sold","note":"...","finish":true}
POST   /api/v1/me/agent/wrap-up/done
GET    /api/v1/me/disposition-codes?queue_name=
```

- 结果码按 `domain` 隔离；`queue_name` 为空表示整个 domain 通用，非空必须是本 domain 队列；
  `code` 匹配 `^[a-z0-9][a-z0-9_-]{0,31}$`，编辑/删除需携带/校验 `revision`；
- 队列定义增加 `disposition_required`：为 true 时该队列来的通话必须选择可用结果码并满足
  `require_note`，否则 `POST /me/agent/wrap-up` 返回 `400 DISPOSITION_REQUIRED`；
- `(domain,node,call_id)` 唯一，重复提交覆盖结果；话后超时后仍允许补录最近一通；
- `finish` 默认 true，`finish=false` 只保存小结；`POST /me/agent/wrap-up/done` 可提前结束话后（非话后返回 `409 AGENT_NOT_IN_WRAP_UP`）；
- CDR 列表/详情返回 `disposition`，列表支持 `disposition_code` 精确筛选。

### 日历与号码名单

```http
GET    /api/v1/calendars
POST   /api/v1/calendars
GET    /api/v1/calendars/{name}
PUT    /api/v1/calendars/{name}            {"revision":1,...}
DELETE /api/v1/calendars/{name}
```

日历名称 `[A-Za-z0-9_.-]{1,64}`，规则 JSON：

```json
{
  "weekly": [{"weekday": 1, "start": "09:00", "end": "18:00"}],
  "exceptions": [
    {"date": "2026-12-25", "closed": true},
    {"start_date": "2026-12-28", "end_date": "2026-12-31", "closed": false,
     "ranges": [{"start": "10:00", "end": "12:00"}]}
  ]
}
```

- `weekday` 为 ISO 编号 1=Monday … 7=Sunday；时间为服务端系统时区 `HH:MM`，结束 `24:00` 可用；
  `start > end` 表示跨午夜并归属于开始日；区间左闭右开；
- 例外按顺序匹配，第一条命中生效；`closed=true` 全天关闭；`closed=false` 且 `ranges` 非空时只在这些
  时段开放；`closed=false` 无 `ranges` 时回落到工作日规则；日历禁用视为关闭；
- 修改/删除需 `route.calendar.*` 权限；写成功后通知 ConfigController 刷新配置快照。

```http
GET    /api/v1/caller-lists
POST   /api/v1/caller-lists                 {"name":"vip","kind":"vip","description":"","entries":[...]}
GET    /api/v1/caller-lists/{name}
PUT    /api/v1/caller-lists/{name}          {"kind":"vip","description":"","enabled":true,"revision":1}
DELETE /api/v1/caller-lists/{name}
GET    /api/v1/caller-lists/{name}/entries?q=&limit=20&offset=0
POST   /api/v1/caller-lists/{name}/entries  {"entries":[{"number":"138...","note":"VIP"}]}  # 追加/更新
PUT    /api/v1/caller-lists/{name}/entries  {"entries":[...]}                              # 全量替换
DELETE /api/v1/caller-lists/{name}/entries/{number}
POST   /api/v1/caller-lists/{name}/import?mode=replace|append   CSV 文本或 {"csv":"number,note\n..."}
GET    /api/v1/caller-lists/{name}/export                       # text/csv attachment
```

- 号码规范化为去空白后的 `[A-Za-z0-9_+*#.-]{1,64}`；单名单最多 50000 条；CSV 表头可选，重复号码后者覆盖前者；
- `POST /api/v1/caller-lists` 带 `entries` 时与名单在同一事务创建，非法条目不会留下半成品名单；
  追加/导入更新已有号码不会重复计入 50000 条上限；
- 流程表达式 `in_list("vip")` 按 `call.caller_number` 检查成员；名单名必须是
  `[A-Za-z0-9_.-]{1,64}` 的字面量，否则在表达式编译阶段报错；发布校验名单不存在返回
  `CALLER_LIST_NOT_FOUND`，运行时名单缺失返回 `@error`，名单禁用视为不命中；
- 权限 `route.caller-list.create/edit/delete`，页面 `view` 由 `/route/caller-list` 推导。

### 呼叫与坐席错误码补充

- `400 INVALID_ARGUMENT` / `400 CALENDAR_INVALID` / `400 CALLER_LIST_INVALID` / `409 CALENDAR_EXISTS` /
  `409 CALLER_LIST_EXISTS` / `404 CALENDAR_NOT_FOUND` / `404 CALLER_LIST_NOT_FOUND`；
- `409 CONFIG_REVISION_CONFLICT`、`400 VERSION_REQUIRED` 同配置写入约定。

## 呼叫

> `/api/v1/calls/{id}/...` 保留为精确控制和内部调试接口；业务调用方优先使用
> 上面的分机接口。

### 查询

```http
GET /api/v1/calls?node=fs1&limit=100&offset=0
GET /api/v1/calls/{id}?node=fs1
```

- `node` 可选；不传时返回所有节点。
- 分页参数遵循统一约定：`limit` 默认 20，最大 200；`offset` 默认 0；响应 `data` 为 `{items,total,limit,offset}`。
- domain 是 Call 的 owner domain；当前禁止跨 domain 转接。
- Call 的唯一标识是 `{node, id}`。同一个 `id` 可能出现在多个节点，
  此时查询详情必须传 `node`，否则返回 `409 CALL_AMBIGUOUS`。
- `CallInfo` 中 `domain` 是 owner domain；`leg_details[].domain` 是该 leg
  实际所属 domain。`leg_count` 是 leg 总数（包含已销毁的 leg），
  `active_leg_count` 是当前活跃 leg 数；`legs` 保留完整 leg 历史，包含
  `destroyed_at` 和 `hangup_cause`。

### Call 状态

```text
initiated → ringing → answered → bridged → ending → ended
```

| 状态 | 含义 |
|---|---|
| `initiated` | Call 已创建，尚未振铃 |
| `ringing` | 至少一个 leg 在振铃 |
| `answered` | 至少一个 leg 已接听，尚未桥接 |
| `bridged` | 至少两个 leg 已桥接 |
| `ending` | 已发起挂断或 primary leg 已结束，等待其他 leg 释放 |
| `ended` | 终态，所有 leg 已结束 |

`ended` 时的 `end_reason`：

```text
normal | busy | no_answer | canceled | failed | timeout | shutdown | max_duration
```

原始 FreeSWITCH 原因仍在 `hangup_cause`。

排队中的 caller 挂断时，CDR `end_reason` 为 `canceled`；队列实时统计里的
`abandoned` 是独立计数器，不等同于 CDR 状态。

### Leg 状态

```text
new → ringing → answered → bridged → ended
```

`held`、`muted` 是独立布尔字段，不是生命周期状态；`destroyed_at` 表示通道销毁时间。
`bridged_to_leg_id` 表示当前与该 leg 成对桥接的对端 leg，未桥接时省略。
`held`/`muted` 由控制命令成功后写入对应的 leg 状态，命令失败不改变状态；电话侧
直接按保持/静音不保证实时反映。设备查询状态的 `held` 表示设备活跃 leg 自身被
hold，或其当前 bridge peer 被 hold；无关 leg 被 hold 不会影响设备状态。

`force_close` 表示该 leg 是在 Call 关闭时由服务端强制终结的；服务端会异步
尝试挂断对应 FreeSWITCH channel，避免本地状态已结束但远端仍有残留通道。

### 发起呼叫

```http
POST /api/v1/calls
Content-Type: application/json

{
  "node": "fs1",
  "endpoint": "user/1000@example.com",
  "device_number": "1000",
  "leg_role": "agent",
  "caller_id_number": "2000",
  "timeout_seconds": 30,
  "vars": {
    "x_test": "1"
  }
}
```

- `endpoint` 必填，使用 FreeSWITCH origination endpoint 语法，例如
  `user/1000@example.com`、`sofia/gateway/gw1/13800138000`。
- domain 自动取当前登录账号，写入 `cc_domain`。
- `device_number` 可选；显式传入时关联该设备；不传且账号绑定了设备时默认使用
  账号分机。设置后该 leg 会在分机 busy 时返回 `409 EXTENSION_BUSY`。
- `role` 可选，默认 `callee`，写入 `cc_leg_role`。
- `node` 可选；domain 只配置了一个可用节点时可省略；配置多个节点时必须显式指定。
- `timeout` 单位秒，0 表示使用 FreeSWITCH 默认值。
- 请求 `vars` 不能使用 `cc_` 前缀的内部变量（`cc_var_*` 除外），`user_id` 必须是当前 domain 内的用户；
- `cc_call_id`、`cc_domain`、`cc_primary_leg` 由 opencc 自动注入，
  不允许覆盖。
- `cc_call_id`、`cc_domain` 会自动加入 `export_vars`，保证 A/B leg 归入
  同一个 Call 并保留 domain。
- 返回 `202 Accepted`：

```json
{
  "result": "originate_submitted",
  "domain": "test.local",
  "node": "fs1",
  "call_id": "内部 Call ID",
  "job_id": "FreeSWITCH Job-UUID"
}
```

`bgapi originate` 是异步的；通话出现在对应 domain 的 `/calls` 后即可继续控制。

### 挂断

```http
POST /api/v1/calls/{id}/hangup?node=fs1&cause=USER_BUSY
```

- `cause` 可选，默认 `NORMAL_CLEARING`。
- 挂断整个 Call：会向所有活跃 leg 发送挂断命令。
- 成功返回 `{"result":"hangup_requested","call_id":"...","node":"..."}`。

### 转接

```http
POST /api/v1/calls/{id}/transfer?node=fs1
Content-Type: application/json

{
  "target": "2000",
  "target_domain": "test.local",
  "context": "default",
  "transfer_mode": "dialplan",
  "source_leg_id": "leg-a"
}
```

- `target` 必填，扩展号/目的地。
- `target_domain` 可选；默认当前 Call 的 owner domain。当前版本只允许同
  domain，显式传其他 domain 返回 `403 CROSS_DOMAIN_FORBIDDEN`。
- `transfer_mode` 必填（`device` / `dialplan`），不再有默认值。
- `source_leg_id` 必填，且必须是当前 Call 的未结束 leg：
  - `device` 模式：`source_leg_id` 是要被替换的一侧。若它有活跃 bridge peer，
    目标分机与 peer 桥接，成功后释放 `source_leg_id`；若没有 peer，目标直接与
    `source_leg_id` 桥接；
  - `dialplan` 模式：`source_leg_id` 就是实际执行
    `uuid_transfer <source_leg_id> <target> [XML <context>]` 的 leg，不会自动
    切换到它的 bridge peer。
- `context` 可选；仅 `transfer_mode=dialplan` 时允许使用 `XML` dialplan 和该 context。
- 成功返回包含 `result`、`call_id`、`node`、`source_leg_id`；`device` 模式还会
  返回 `anchor_leg_id`、`replace_leg_id`、`connect_id`，`dialplan` 模式返回
  `target_leg_id`。

### 保持 / 静音

```http
POST /api/v1/calls/{id}/legs/{leg_id}/hold?node=fs1
POST /api/v1/calls/{id}/legs/{leg_id}/unhold?node=fs1
POST /api/v1/calls/{id}/legs/{leg_id}/mute?node=fs1
POST /api/v1/calls/{id}/legs/{leg_id}/unmute?node=fs1
```

- 均无需请求体；`leg_id` 必填且必须是未结束 leg，不再自动选择 primary/alternate。
- `hold/unhold` 操作该精确 leg；`mute/unmute` 操作该精确 leg。
- 成功分别返回 `hold_requested`、`unhold_requested`、`mute_requested`、
  `unmute_requested`，并带有 `call_id`、`node`、`leg_id`。

### 控制类错误码

- `400 INVALID_ARGUMENT`：endpoint/target/target_domain/cause/context 等参数非法；
- `400 DOMAIN_NOT_CONFIGURED`：domain 没有配置对应节点；
- `404 CALL_NOT_FOUND`：Call 不存在；
- `404 LEG_NOT_FOUND`：leg 不存在或不属于该 Call；
- `409 LEG_NOT_ACTIVE`：leg 已结束；
- `409 CALL_NOT_ACTIVE`：Call 没有可控制的活跃 leg；
- `409 CALL_NOT_BRIDGED`：hold/unhold 需要 bridge peer，但当前没有桥接对端；
- `409 DEVICE_STATE_CHANGED`：控制命令解析期间设备绑定已变化；
- `409 CALL_AMBIGUOUS`：多节点存在同名 Call，未指定 `node`；
- `403 CROSS_DOMAIN_FORBIDDEN`：尝试跨 domain 转接；
- `409 CROSS_NODE_TRANSFER_UNSUPPORTED`：目标分机不在当前 FS 节点；
- `409 NODE_AMBIGUOUS`：domain 对应多个节点，Originate 未指定 node；
- `409 CONNECT_BUSY`：该 Call 已有进行中的 originate + bridge；
- `503 CONNECT_UNAVAILABLE`：ConnectManager 未配置；
- `503 ESL_UNAVAILABLE`：节点不可用；
- `502 ESL_ERROR`：FreeSWITCH 命令执行失败。

控制接口只表示命令已提交；Call 的权威状态始终以 FreeSWITCH 后续事件为准。

## 监听 / 耳语 / 强插

监控会话由 opencc 发起：opencc 呼叫 supervisor（班长）分机，接听后执行
FreeSWITCH `eavesdrop`，把班长接入一条已经 bridged 的通话。

限制：

- 目标通话必须已经 bridged；排队中、振铃中、已结束的通话不能监控；
- supervisor 和目标必须在同一个 FreeSWITCH 节点；
- 每通电话同时只允许 1 个监控会话；
- 每个 supervisor 同时只允许 1 个监控会话；
- 监控只处理音频，不包含录音、视频、转写；
- supervisor 默认使用当前登录账号绑定的分机；也允许在请求体显式指定同 domain
  的有效分机；
- 监控会产生一条 supervisor 的外呼 CDR，channel 上带 `cc_scene=monitor`，
  但当前 CDR 查询未使用该变量；监控呼叫会以 supervisor 为 `device` 出现。

### 创建

```http
POST /api/v1/monitors/listen
POST /api/v1/monitors/whisper
POST /api/v1/monitors/barge
Content-Type: application/json
```

按坐席分机（以 `/monitors/whisper` 为例）：

```json
{
  "supervisor_device_number": "1001",
  "target_device_number": "1002",
  "whisper_side": "target",
  "dtmf_control": true,
  "timeout_seconds": 30
}
```

按 Call ID（以 `/monitors/listen` 为例）：

```json
{
  "supervisor_device_number": "1001",
  "target_call_id": "f00a3838-742e-4a5f-8001-21205268774c",
  "node": "fs1"
}
```

字段：

| 字段 | 说明 |
|---|---|
| `supervisor_device_number` | 可选，班长设备号；不传时使用当前账号绑定分机；必须在 `devices` 中存在且启用 |
| `target_device_number` | 被监听分机，和 `target_call_id` 二选一 |
| `target_call_id` | 被监听 Call ID，和 `target_device_number` 二选一 |
| `node` | 仅 `target_call_id` 时可选；多节点同名时必填 |
| 路径/权限 | `/monitors/listen` → `monitor.listen`；`/monitors/whisper` → `monitor.whisper`；`/monitors/barge` → `monitor.barge` |
| `whisper_side` | `target` / `peer`，仅 `/monitors/whisper` 有效，默认 `target` |
| `dtmf_control` | 是否允许班长用 DTMF 切换模式，默认 `true` |
| `timeout_seconds` | supervisor 振铃超时秒数，默认 30，范围 5～120 |

`whisper_side`：

- `target`：只让被监听 leg 听到班长（通常是坐席）；
- `peer`：只让对端 leg 听到班长（通常是客户）。

响应 `202`：

```json
{
  "result": "monitor_requested",
  "monitor": {
    "id": "f81fd8e0-82c5-43f3-8c8f-7a14e519b596",
    "domain": "test.local",
    "node": "fs1",
    "supervisor_device_number": "1001",
    "supervisor_leg_id": "f81fd8e0-82c5-43f3-8c8f-7a14e519b596",
    "target_call_id": "7caaf25f-6737-4185-9965-6bfc71bdb620",
    "target_device_number": "1002",
    "target_leg_id": "9abf2f8e-4d50-4e0a-abde-8e6c28e04ecc",
    "mode": "whisper",
    "whisper_side": "target",
    "dtmf_control": true,
    "state": "originating",
    "job_id": "a2d9db38-dec5-4927-b918-4e99e656a298",
    "requested_at": "2026-12-09T12:18:41+08:00"
  }
}
```

`originate` 是异步的；`state` 会从 `originating` 变为 `active`，也可能会变为
`failed`（未接听、supervisor 不可达等）。`supervisor_leg_id` 在 FreeSWITCH 创建
channel 后出现，正常情况下等于 `id`。

### 查询

```http
GET /api/v1/monitors
GET /api/v1/monitors?state=all
GET /api/v1/monitors/{id}
```

- 默认只返回活跃会话；
- `state=all` 额外返回最近 10 分钟内结束/失败的会话；
- 结束后的 `ended_at`、`end_reason`、`error` 可用于排查。

`state` 取值：

```text
starting | originating | active | ending | ended | failed
```

`end_reason` 常见值：

```text
normal | stopped | target_ended | target_unbridged | no_answer | busy | canceled | supervisor_ended | originate_failed
```

### 停止

```http
POST /api/v1/monitors/{id}/stop
```

返回：

```json
{"result":"monitor_stopped","monitor_id":"f81fd8e0-82c5-43f3-8c8f-7a14e519b596"}
```

停止只影响 supervisor leg，不会挂断被监听的通话。

### 切换模式

```http
PUT /api/v1/monitors/{id}/mode/listen
PUT /api/v1/monitors/{id}/mode/whisper
PUT /api/v1/monitors/{id}/mode/barge
Content-Type: application/json

{}
```

或（耳语时指定方向）：

```json
{
  "whisper_side": "peer"
}
```

成功后返回新的 `mode`、`whisper_side` 和完整 `monitor` 状态。

模式切换通过向 supervisor leg 注入 DTMF 实现：

| 模式 | DTMF |
|---|---|
| `listen` | `0` |
| `whisper` + `peer` | `1` |
| `whisper` + `target` | `2` |
| `barge` | `3` |

班长在话机上按 `0/1/2/3` 也可以切换；`*` 结束监听。监控期间 DTMF 会被
`eavesdrop` 消费，不会传给通话双方。`dtmf_control=false` 时模式固定，切换接口
返回 `409 MONITOR_DTMF_DISABLED`。

### 错误码

- `400 INVALID_ARGUMENT`：参数非法；
- `400 DOMAIN_NOT_CONFIGURED`：domain 没有配置节点；
- `404 MONITOR_NOT_FOUND`：监控会话不存在；
- `404 SUPERVISOR_NOT_FOUND`：supervisor 分机不存在；
- `404 TARGET_NOT_FOUND`：目标 Call 不存在；
- `409 SUPERVISOR_BUSY`：supervisor 正在通话；
- `409 SUPERVISOR_DISABLED`：supervisor 分机未启用；
- `409 SUPERVISOR_IS_TARGET`：supervisor 就是被监听分机/leg；
- `409 TARGET_NOT_ACTIVE`：目标分机没有活跃通话；
- `409 TARGET_AMBIGUOUS`：多节点同名 Call，未指定 `node`；
- `409 CALL_NOT_MONITORABLE`：目标未 bridged 或已 held；
- `409 MONITOR_ALREADY_ACTIVE`：该通话已有监控；
- `409 MONITOR_NOT_ACTIVE`：监控已结束或正在结束；
- `409 MONITOR_DTMF_DISABLED`：DTMF 控制已关闭；
- `409 CROSS_NODE_MONITOR_UNSUPPORTED`：supervisor 与目标不在同一节点；
- `503 MONITOR_UNAVAILABLE`：监控服务或节点不可用；
- `502 ESL_ERROR`：FreeSWITCH 命令失败。

## CDR 查询

```http
GET /api/v1/cdr/calls
GET /api/v1/cdr/calls/{call_id}
GET /api/v1/cdr/queue-attempts
```

列表过滤：

- `node`、`caller`、`callee`、`caller_device_number`、`last_agent_device_number`、`last_agent_user_id`、`state`、`end_reason`、`direction`：精确匹配；
- `disposition_code`：精确匹配已提交的坐席结果码；
- `from`、`to`：遵循统一时间窗约定（`cdr_calls` 策略），按 `started_at` 半开区间 `[from,to)` 过滤；
- 分页参数遵循统一约定：`limit` 默认 20，最大 200；`offset` 默认 0；响应 `data` 为 `{items,total,limit,offset,window}`。

队列明细过滤：

- `node`、`queue_name`、`result`、`device_number`、`user_id`：精确匹配；
- `from`、`to`：遵循统一时间窗约定（`cdr_queue_attempts` 策略），按 `enqueued_at` 半开区间过滤；
- 分页参数与 calls 列表一致，响应附带 `window`；
- `result` 取值：`in_progress`、`answered`、`abandoned`、`timeout`、
  `overflow`、`canceled`、`unavailable`、`node_restart`、`error`、`interrupted`。

```json
{
  "items": [
    {
      "node": "fs1",
      "call_id": "17cb513b-c770-4b9a-beae-77f5e4ae3160",
      "domain": "test.local",
      "direction": "inbound",
      "caller": "1001",
      "callee": "9999",
      "caller_device_number": "",
      "last_agent_user_id": 1,
      "last_agent_username": "pjsua-b",
      "last_agent_device_number": "1002",
      "last_queue_name": "support",
      "state": "ended",
      "end_reason": "normal",
      "started_at": "2026-12-08T21:50:50+08:00",
      "answered_at": "2026-12-08T21:50:50+08:00",
      "first_agent_answered_at": "2026-12-08T21:50:53+08:00",
      "hangup_at": "2026-12-08T21:50:58+08:00",
      "bill_seconds": 8,
      "agent_talk_seconds": 5,
      "queue_wait_seconds": 3,
      "transfer_count": 0,
      "hangup_cause": "NORMAL_CLEARING",
      "created_at": "2026-12-08T21:50:50.47+08:00",
      "updated_at": "2026-12-08T21:50:58.61+08:00"
    }
  ],
  "total": 1,
  "limit": 50,
  "offset": 0,
  "window": {
    "from": "2026-12-08T00:00:00Z",
    "to": "2026-12-09T00:00:00Z"
  }
}
```

详情在列表字段之外返回：

- `call`：通话主记录；
- `legs`：leg 列表，包含 `leg_role`、`device_number`、`user_id`、`trunk_name`、
  `gateway_name`、`queue_attempt_id`、`queue_name`、`recording_id`、
  `bridged_at`、`bill_seconds`；
- `queue_attempts`：每次排队的等待时长、结果和最终接听 leg；
- `flows`：IVR 节点执行记录，包含 `run_id`、`flow_id`、`flow_version`、
  `flow_node_id`、`runnable`、`result`；`arguments` 为 JSON 时返回对象；
- `disposition`：坐席话后提交的结果码/备注（`code`、`label`、`note`、`user_id`、`queue_name`），未提交时省略。

`last_agent_user_id` 是最后一次接听坐席的用户 ID，`last_agent_device_number` 是对应设备；
`last_queue_name` 是最后一次排队队列。`answered_at` 是系统/运营商应答时间，
`first_agent_answered_at` 才是首次坐席应答时间；`bill_seconds` 按系统应答到挂断
计算，`agent_talk_seconds` 按 `leg_role=agent` 的 bridge 到挂断累计。

错误码：

- `400 INVALID_ARGUMENT`：分页或 call_id 非法；
- `400 INVALID_TIME_RANGE` / `TIME_RANGE_TOO_LARGE` / `TIME_RANGE_OUT_OF_BOUNDS`：时间窗非法、超跨度或超回溯范围；
- `404 CDR_NOT_FOUND`：CDR 不存在；
- `409 CDR_AMBIGUOUS`：同一 call_id 存在于多个节点，需指定 `node`；
- `503 CDR_STORE_UNAVAILABLE`：CDR 存储未配置；
- `504 CDR_STORE_TIMEOUT`：数据库查询超时；
- `500 CDR_STORE_ERROR`：数据库或内部错误。

`cdr.stale_after`（默认 `2h`）和 `cdr.janitor_interval`（默认 `5m`）控制
超时未结束记录（`initiated/ringing/answered/bridged/ending`）的清理：后台任务先用
ESL `show channels` 核对通话是否真实存在，确认不存在才标记为 `interrupted`，
`hangup_cause=stale_cleanup`。任一项为 0 关闭。超过阈值的未完成
`cdr_queue_attempts` 会标记为 `result=interrupted`、`finished=true`。

## 录音

录音默认关闭，配置在 `recording`：

```yaml
recording:
  enabled: true
  root: "/var/lib/opencc/recordings"
  retention: 0s            # 0 关闭清理
  purge_interval: 1h
```

行为：

- 只为 opencc `ConnectManager` 建立的坐席 bridge 录音，从 `CHANNEL_BRIDGE`
  开始，`CHANNEL_UNBRIDGE`、转接或 agent leg 挂断时停止；
- 实际对 caller leg 执行 `uuid_record ... start/stop`，录音文件包含双方音频；
- `recording_id` 写在 agent leg 的 `cdr_legs.recording_id` 上；
- 文件路径为
  `{root}/{domain}/{node}/{YYYYMMDD}/{call_id}/{recording_id}.wav`，
  其中 domain/node/call_id 会做路径安全处理；
- 录音生命周期元数据异步写入 `recordings` 表（`recording` / `completed` /
  `failed` / `interrupted` / `missing` / `purged`）；启动时遗留的 `recording`
  行标记为 `interrupted`；
- `transfer_mode=dialplan` 的 `uuid_transfer`、外部 dialplan bridge 和普通
  `POST /calls` 不保证录音；这类转接不会产生新的 agent leg，第一版不拆分。

录音 API（`admin` / `supervisor`，按 token domain 隔离，跨 domain 返回 404）：

```http
GET  /api/v1/recordings/{recording_id}
POST /api/v1/recordings/{recording_id}/ticket
GET  /api/v1/recordings/{recording_id}/stream?ticket=...&download=1
```

- `GET` 返回元数据：`recording_id/domain/node/call_id/leg_id/user_id/device_number/
  status/available/started_at/stopped_at/size_bytes/error/purged_at`；文件不存在
  时会把可清理状态标记为 `missing`；
- `POST .../ticket` body 可省略或 `{"download":true}`，返回
  `{"ticket":"rt_...","expires_at":"...","stream_url":"/api/v1/recordings/.../stream?ticket=..."}`；
  票据默认 2 分钟有效，同一录音的 Range/seek 请求可在有效期内复用；票据绑定
  录音、用户与 domain，不跨录音使用；
- `GET .../stream` 支持 `Range`（`206`/`416`）与 `HEAD`，默认
  `Content-Disposition: inline`，`download=1` 返回 `attachment`；也支持直接
  `Authorization: Bearer` 调用；响应带 `Cache-Control: private, no-store`；
- 票据签发（POST）与流访问写审计日志；`recording` 状态返回
  `409 RECORDING_NOT_READY`，已清理返回 `410 RECORDING_PURGED`，文件缺失返回
  `404 RECORDING_FILE_MISSING`；
- 错误码：`RECORDING_NOT_FOUND`、`RECORDING_UNAVAILABLE`、
  `RECORDING_FILE_MISSING`、`RECORDING_NOT_READY`、`RECORDING_PURGED`、
  `RECORDING_TICKET_INVALID`、`RECORDING_STORAGE_ERROR`；只有确认文件不存在
  才会标记 `missing`，root 未挂载/权限或路径非法等存储错误返回
  `503/500` 且不修改元数据状态；解析后的真实路径必须位于 recording.root
  之内（拒绝符号链接逃逸）。

## 报表

报表按 token domain 隔离，仅 `admin` / `supervisor` 可访问，时间窗遵循统一约定：
主报表使用 `reports` 策略（默认当天 00:00 至当前时间，单次最大 5 年 + 35 天），状态时间线使用
`report_timeline` 策略（最大 7 天）；`from`/`to` 为 RFC3339 或 unix 秒，区间半开 `[from,to)`。
报表时区固定为服务器系统时区（OS timezone / `time.Local`），不接受 `tz` 参数，
不把浏览器时区传给后端；所有接口时间、分桶边界和 CSV 均按系统时区输出并带系统偏移。
`interval` 为 `hour`（默认）或 `day`。`format=csv` 返回 UTF-8 BOM CSV，并写审计。
`GET /api/v1/query-policies` 返回 `timezone`、`utc_offset_seconds` 和 `server_now` 供控制台展示。

```http
GET /api/v1/reports/calls?from=&to=&interval=hour|day&direction=
GET /api/v1/reports/queues?from=&to=&interval=hour|day&queue_name=
GET /api/v1/reports/agents?from=&to=&user_id=
GET /api/v1/reports/agents/{user_id}/intervals?from=&to=&limit=&offset=
```

口径：

- 报表只统计**已结束的整点小时**，是结算口径而不是实时口径：当前未结束小时永远不进入报表，未 final 的 CDR、未 finished 的 queue attempt 不计入；未关闭的坐席区间按已完成桶的桶结束时间截断计费；查询窗口会向外规整到完整小时（`from` 向上取整、`to` 向下取整），并裁剪到该 kind 的 `data_until`；
- 响应新增 `data_until`（数据已发布到的整点右边界）和 `truncated`（请求窗口被 `from`/`to` 裁剪，包括超出 `data_until` 或历史回填尚未覆盖的起点）；此时响应中的 `from/to` 是实际生效窗口；CSV 响应带 `X-Report-Data-Until` 头；
- 新部署的 watermark 从当前整点边界开始发布；历史桶由后台从最新小时向更旧小时回填，尚未覆盖的旧时间范围查询返回 `409 REPORT_RECOMPUTING`，部分已覆盖时裁剪 `from` 并标记 `truncated=true`；
- 所有聚合只读预聚合 rollup，不再回退原始大表；`report_buckets` 按 `(kind, domain, bucket_start)` 记录 revision；事实写入事务内递增 revision 并标 dirty，worker 重建后写 `built_revision` 并推进连续 `data_until`；
- 如果查询范围内某个历史小时因迟到 final 正在重算，接口返回 `409 REPORT_RECOMPUTING`（带 `Retry-After`），不返回旧 rollup；客户端稍后重试；CSV 在输出响应头前也会做 readiness 检查；
- 话务报表：`report_call_rollups` 只聚合 `cdr_calls.finalized_at IS NOT NULL`；按 `started_at` 归属系统时区小时；`answered` 表示首次坐席应答（`first_agent_answered_at` 非空），`system_answered` 表示 `answered_at` 非空；`total_bill_seconds/total_agent_talk_seconds` 统计全部 final 通话，`answered_bill_seconds/answered_agent_talk_seconds` 只统计首次坐席应答的通话；平均时长 = 对应 answered 累计值 / `answered`；
- 队列报表：`report_queue_rollups` 只聚合 `cdr_queue_attempts.finished = true`，按 `enqueued_at` 归属；`offered` 为已完成尝试数，`unfinished` 恒为 0；`service_level_pct = answered_within_target / answered`（`wait_seconds <= service_level_target_seconds`）；`answer_rate_pct = answered / offered`，`abandonment_rate_pct = abandoned / offered`；`avg_wait_seconds` 统计已结束尝试，`avg_answered_wait_seconds` 分母为 `answered`，`max_wait_seconds` 取已结束尝试最大等待秒数；未知结果归入 `other` 并保留 `by_result`；
- 坐席报表：状态时长由运行时状态变更事件生成 `agent_state_intervals`（无 1 秒采样），`report_agent_state_rollups` 对已完成桶使用桶结束时间截断 open interval；`report_agent_activity_rollups` 只聚合所属 Call 已 final 的 agent leg（按 `started_at` 归属），`offered` 为这些 leg 数，`answered` 为 `answered_at` 非空，`talk_seconds` 为这些已应答 leg 的 `bill_seconds` 之和；`answered_calls` 在汇总时按 `(domain,user,call_id)` 查询计算并归因到首个应答 leg 所在小时，跨桶求和不会重复计数；`logged_in_seconds` 为全部非 `logged_out` 状态之和；`occupancy_pct = (ringing + talking + wrap_up) / logged_in`；暂停按 `pause_reason` 汇总；坐席报表同时依赖 `agent_state` 与 `agent_activity` 两个 kind 的 `data_until`，取更早者并在任一 kind 有待重算桶时返回 409；
- 时间线接口返回单用户区间分页列表（`data` 包含 `user_id/from/to/items/total/limit/offset/window`），最大查询窗口 7 天；区间按 `[from,to)` 裁剪：
  `started_at` 截断到 `from`，`ended_at`/`duration_seconds` 截断到 `to`（未结束区间截到 `min(now,to)`，`open=true`、`ended_at` 为空）；
  用户不存在或不属于当前 domain 返回 `404 USER_NOT_FOUND`；
- 单次报表查询超时 30 秒，超时返回 `504 REPORT_TIMEOUT`；服务端最多同时执行
  4 个报表查询，排队超时返回 `503 REPORT_BUSY`；报表聚合行数受小时桶约束，CSV 流式
  写出；服务不可用返回 `503 REPORT_UNAVAILABLE`，参数错误返回 `400 INVALID_ARGUMENT`，
  时间窗超限返回 `400 TIME_RANGE_TOO_LARGE`，历史桶重算中返回 `409 REPORT_RECOMPUTING`。

## 数据保留与清理

```yaml
cdr:
  call_retention: 0s          # CDR 事实至少保留 5 年；0 = 默认 5 年，不可调低
  call_purge_interval: 1h
  purge_batch_size: 1000
recording:
  retention: 0s
  purge_interval: 1h
reports:
  agent_state_retention: 0s
  agent_state_purge_interval: 1h
```

CDR 事实保留期至少 5 年：`cdr.call_retention` 为 `0s` 时使用默认 5 年，小于 5 年会被配置拒绝；
SQL 后端按整月分区删除，ClickHouse 后端按 `clickhouse.retention_years` + `retention_grace`
删除整月分区。`flow_run_steps` 跟随 CDR 保留策略；`cdr.flow_run_retention` 只清理
短生命周期 `flow_runs` 摘要。录音只在 `completed/failed/interrupted/missing` 且超过
保留期时删除文件并标记 `purged`（`recording` 状态永不清理，删除文件失败会保留
行等待下次重试）；坐席历史只删除已结束区间。

```http
GET /api/v1/system/retention/status   # admin
```

响应 `{"targets":[{"target":"cdr","configured":true,"retention_seconds":...,
"last_run_at":...,"last_success_at":...,"last_error":...,"last_deleted_rows":...,
"last_deleted_files":...,"total_deleted_rows":...,"total_deleted_files":...}]}`；
进程重启后运行统计归零，指标见 `/metrics` 的 `retention_*`。

## 控制台 Cookie 会话

外部 API 的 `POST /api/v1/auth/login`、`/auth/refresh` 保持 JSON token 语义不变；
内置控制台使用以下同源 Cookie 端点（均校验 `Origin` 与 `Host` 同源，跨站返回
`403 FORBIDDEN`；请求限流与普通登录/刷新共享）：

```http
POST /api/v1/auth/console/login    # 返回 access_token + user，不返回 refresh_token
POST /api/v1/auth/console/refresh  # 读取 Cookie 并轮换
POST /api/v1/auth/console/logout   # 清除 Cookie；可选 Bearer 撤销当前 session
```

Cookie 名为 `opencc_refresh`，`HttpOnly`、`SameSite=Strict`、
`Path=/api/v1/auth/console`；是否 `Secure` 由 `auth.console_cookie.secure`
（`auto`/`true`/`false`，默认 `auto`：TLS 或可信代理 `X-Forwarded-Proto=https`）
决定。刷新失败会清除 Cookie；控制台 access token 只保存在页面内存中。
refresh 限流（`refresh:ip`）只在请求携带 Cookie 时计数，缺少 Cookie 的 401
不会消耗限流额度。
登出时即使没有 Bearer，也会用 Cookie 中的 refresh token 撤销对应 session。
同源校验默认比较 `Origin` 与请求 Host；反代改写 Host 时可配置
`auth.console_cookie.allowed_origins`，直接来源命中 `http.trusted_proxies` 时也接受
`X-Forwarded-Host`。

## 事件推送（WebSocket）

浏览器通过 WebSocket 订阅实时事件。命令仍走 REST；推送只做单向事件下发，不持久化、
不回放，断线后客户端重新连接、重新拉快照并重新订阅。

### 1. 获取一次性 ticket

WebSocket 握手无法从浏览器携带 Bearer header，先用现有 JWT 换一次性 ticket：

```bash
TOKEN=$(curl -s -X POST http://127.0.0.1:32180/api/v1/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"admin12345"}' | jq -r .data.access_token)

curl -s -X POST http://127.0.0.1:32180/api/v1/events/tickets \
  -H "Authorization: Bearer $TOKEN"
# {"ticket":"...","expires_at":"2026-12-21T10:00:30Z"}
```

- ticket 默认 30 秒有效、一次性消费，绑定发放时的用户/session/domain；
- 连接 `ws(s)://<host>/api/v1/events/ws?ticket=<ticket>`；
- `GET /api/v1/events/ws` 不走 Bearer 中间件，由 handler 校验 ticket；
- 每个连接只能收到 ticket 对应用户 domain 的事件；
- 订阅按页面权限授权：拥有监控相关页面 `view` 的角色可订阅对应状态与 `call.*`；无监控权限的账号只能订阅
  带自身 `user_ids` 或主分机 `device_numbers` 过滤的 `device.state.changed`；
- 连接绑定 auth session，logout、账号禁用/删除、角色变更、改密或周期 session
  校验失效时服务端关闭连接；
- 心跳：服务端每 20 秒 ping，写/握手使用 10 秒超时。

### 2. 动态订阅与取消

一条连接可同时维护多个订阅，每个订阅有客户端生成的唯一 `id`：

```json
// 订阅自己的通话事件和设备状态
{"op":"subscribe","id":"self","types":["call.*","device.state.changed"],
 "filter":{"user_ids":[12]}}

// 主管批量监控坐席：首次返回全部快照，之后每 1 秒只返回变化项
{"op":"subscribe","id":"agents","types":["device.state.changed"],
 "filter":{"user_ids":[12,13,14]},"interval_ms":1000}

// 排队电话：首次全量明细，之后增量
{"op":"subscribe","id":"waiting","types":["queue.waiting.changed"],
 "filter":{"queue_names":["sales"]},"interval_ms":1000}

// 取消订阅
{"op":"unsubscribe","id":"self"}
```

字段：

- `types`：支持精确事件类型或尾部通配：`call.*`、`device.*`、`queue.*`。
- `filter`：`user_ids`、`device_numbers`、`queue_names`、`call_ids`。空条件不限制；
  同一字段多值取 OR，不同字段取 AND。过滤字段必须对订阅的某个事件类型适用
  （例如排队电话只能用 `queue_names`，坐席状态不能用 `call_ids`），否则返回
  `INVALID_FILTER`；对混合订阅中某个事件类型不适用的字段会被忽略。
- `interval_ms`：状态/集合订阅的聚合窗口。省略或 `0` 表示变化即推；非零时须在
  100–5000ms 之间。窗口内同一 key 多次变化合并为最后一次，只有变化项会出现在
  `delta` 帧；窗口内没有变化就不推送。通话事件 `call.*` 始终实时单条推送，不受
  `interval_ms` 影响。
- 同一连接多个订阅匹配同一通话事件时只推一条；订阅断开自动清理。

### 3. 服务端帧

```json
{"op":"ack","id":"self","action":"subscribe"}

{"op":"snapshot","id":"agents","type":"device.state.changed",
 "ts":"2026-12-21T10:00:00Z","revision":120,"data":[{"user_id":12,"...":"完整状态"}]}

{"op":"delta","id":"agents","type":"device.state.changed",
 "ts":"2026-12-21T10:00:01Z","revision":121,
 "data":{"upsert":[{"user_id":13,"...":"最新完整状态"}],"remove":[]}}

{"op":"event","id":"<event-id>","type":"call.answered",
 "ts":"2026-12-21T10:00:02Z","data":{...}}

{"op":"unsubscribed","id":"self"}

{"op":"error","id":"self","code":"INVALID_FILTER","message":"..."}
```

状态类事件（`device.state.changed`、`queue.waiting.changed`）订阅成功先收到 `ack`，
再按类型各收一帧 `snapshot`（无匹配数据也返回空数组）。之后只收 `delta`：

- key：`device.state.changed` 用 `user_id`；`queue.waiting.changed` 用 `call_id`；
- `upsert` 是完整最新项，`remove` 是离开集合的 key；
- 快照和增量带 `revision`。一个状态批次只产生一个 `revision` 和一帧增量；
  开启 `interval_ms` 时多批次会合并成一帧并携带最新 `revision`（允许跳号，帧内
  包含自上次发送版本以来的完整聚合变化）。客户端丢弃 `revision <= 已应用版本`
  的帧。状态从匹配 filter 变为不匹配时会收到对应 key 的 `remove`。

### 4. 事件目录

通话事件（实时流）：

| 类型 | 触发 | data 字段 |
|---|---|---|
| `call.assigned` | ACD 成功向坐席发起呼叫 | `call_id`、`node`、`queue_name`、`queue_attempt_id`、`connect_id`、`user_id`、`device_number`、`caller`、`callee`、`direction`、`offered_at`、`attempt` |
| `call.answered` | 坐席 leg 记录应答 | `call_id`、`node`、`queue_name`、`queue_attempt_id`、`user_id`、`device_number`、`leg_id`、`caller`、`callee`、`direction`、`answered_at` |
| `call.hungup` | 该坐席 leg 结束（含未接听挂断、转接）；未接听 offer 由 ACD 结束事件产生，`leg_id` 可能为空 | `call_id`、`node`、`queue_name`、`queue_attempt_id`、`user_id`、`device_number`、`leg_id`、`caller`、`callee`、`direction`、`assigned_at`、`answered_at`、`hangup_at`、`talk_seconds`、`answered`、`end_reason`、`hangup_cause` |

状态型事件：

- `call.state.changed`：完整 `CallInfo` 快照 + 增量。key 为 `node:call_id`，
  `snapshot`/`delta` 的 item 与 `GET /calls` 的返回项一致；通话进入 `ended`
  或从管理器移除时发 `remove`。过滤字段可组合 `call_ids`、`user_ids`、
  `device_numbers`、`queue_names`（匹配任意 leg）。`call.*` 通配只匹配离散通话
  事件，完整通话状态需显式订阅 `call.state.changed` 或 `call.state.*`；
- `monitor.state.changed`：完整 `MonitorState` 快照 + 增量，key 为 `monitor.id`；
  支持 `call_ids`（target call）与 `device_numbers`（班长/目标分机）过滤。
  订阅 `monitor.state.changed`/`monitor.*` 时先收到快照，之后变化按 `interval_ms`
  聚合；会话被清理后发 `remove`。

状态/集合事件（快照 + 增量）：

- `device.state.changed`：完整 `AgentState`，包含 `user_id`、`username`、
  `display_name`、`acd_state`、`current_device_number`、`registered`、`registrar`、
  `pause_reason`、`state_since`、`wrap_up_until`、`next_eligible_at`、
  `last_assigned_at`、`last_call_ended_at`、`idle_since`、`assignment`、`stats`、
  `revision`。由 runtime/用户目录变更通知驱动；话后/冷却到期按最近 deadline 的
  timer 刷新，不轮询全部坐席。
- `queue.waiting.changed`：等待电话明细，包含 `call_id`、`node`、
  `queue_attempt_id`、`queue_name`、`caller`、`callee`、`direction`、`enqueued_at`、
  `max_wait_seconds`。不推送等待时长和名次字段，由前端根据 `enqueued_at` 本地计算。

后续 `wallboard.*` 大屏聚合事件预留同样的快照/增量订阅机制，本期未实现。

### 5. 限制与错误

- 入站帧最大 64KB，非法 JSON/未知 `op` 返回 `INVALID_FRAME`；
- 每连接最多 64 个订阅、每个订阅过滤值合计最多 256 个；
- 订阅 id 重复返回 `DUPLICATE_SUBSCRIPTION`，超限返回 `TOO_MANY_SUBSCRIPTIONS`
  或 `LIMIT_EXCEEDED`；角色不允许的订阅返回 `FORBIDDEN`；
- 每连接有界发送队列（256 帧），慢客户端会直接断开（可能无法收到 close code
  `1013`），不阻塞事件分发和其他连接；客户端重连后重新订阅并获取快照即可，
  不补发断线期间事件；
- 服务关闭时使用 close code `1001`。

## FreeSWITCH XML

```http
POST /fs/xml
Content-Type: application/x-www-form-urlencoded
```

默认关闭；只有 `fsxml.enabled=true` 且配置了 provider 时才可用。
`fsxml.allowed_cidrs` 非空时会校验来源 IP。

`/fs/xml` 提供 directory、dialplan 和 configuration 三类 section：

- `section=directory`：从数据库 `devices` 和 remote_register trunk 生成用户 XML；
  用户不存在/禁用时返回 `user not found`，domain 无用户时返回空 directory；不会
  返回空文档回退静态 directory；
- `Hunt-Context=opencc`：返回 `opencc` entry dialplan；
- `Hunt-Context=opencc_outbound`：按 outbound route/trunk 生成外呼 bridge；
- `section=configuration` + `key_value=sofia.conf`：从 peer/register trunk 生成
  sofia gateway 列表；
- 非 opencc 的 dialplan context 返回空文档，由 FreeSWITCH 使用本地静态 dialplan；
  `sofia.conf` 始终由 opencc 生成（即使 gateway 为空）。

`opencc_outbound` dialplan 负责：

```text
set cc_domain
set cc_outbound_route
set cc_trunk
set cc_outbound_number
set effective_caller_id_name/number
peer/register:     bridge sofia/gateway/<gateway>/<number>
remote_register:   bridge user/<register_user>@<domain>
```

`mod_xml_curl` 的测试环境绑定为：

```xml
bindings="dialplan directory configuration"
```

启用 configuration 后会接管 `sofia.conf`，**所有 gateway 必须先在 trunks 表中
创建**；静态 `sip_profiles/gateways/*.xml` 不再生效。trunk 变更后执行
`reloadxml` + `sofia profile <profile> rescan`。

`opencc` entry dialplan 负责：

```text
set cc_call_id=${call_id}
set cc_call_id=${call_id}
set cc_domain=<请求的 domain>
set cc_primary_leg=true
set cc_leg_role=caller
set cc_flow_id=<route flow_id，未命中时当前 domain 的 default>
set cc_flow_version=<route 指定版本或 active release 解析出的具体版本>
export cc_call_id=${call_id}
export cc_domain=<请求的 domain>
answer
park
```

注意：不要在 XML dialplan 中使用裸 `export cc_call_id`；FreeSWITCH 会把
`cc_call_id` 当作导出变量并置为 `UNDEF`。需要传给 B-leg 时，应在
`originate` 中使用 `export_vars=cc_call_id,cc_call_id,cc_domain`，或显式
`export cc_call_id=${call_id}`。

`/fs/xml` 从 channel 变量提取 domain（`variable_cc_transfer_domain`、
`variable_cc_domain`、`variable_domain_name`、`variable_sip_to_host`），并写入
`cc_domain`。被叫号码来自 `Caller-Destination-Number` /
`Hunt-Destination-Number`；opencc 从配置快照按 `domain + destination` 查询
`inbound_routes`，命中时使用 route 的 `flow_id/flow_version`，否则回退
当前 domain 自己的 `default` flow。后续 Flow 按 `{domain, flow_id, version}` 加载。
