# HTTP API

基础地址：`http://127.0.0.1:32180`

除 `/healthz`、`/readyz`、`/fs/xml` 外，`/api/v1/*` 需要：

```text
X-API-Key: <auth.api_key>
```

## 健康检查

```http
GET /healthz
GET /readyz
```

`/readyz` 检查 MySQL 连接和至少一个 FreeSWITCH ESL 节点。

## 系统

```http
GET  /api/v1/version
GET  /api/v1/system/status
POST /api/v1/system/esl/api   # 仅 debug.enabled=true 时注册
```

`POST /api/v1/system/esl/api`：

```json
{
  "node": "fs1",
  "command": "status"
}
```

仅用于阶段 1 调试；默认不注册，生产环境不要开启。

## 呼叫

### 查询

```http
GET /api/v1/calls?node=fs1&limit=100&offset=0
GET /api/v1/calls/{id}?node=fs1
```

- `node` 可选；不传时返回所有节点。
- `limit` 默认 100，最大 1000；`offset` 默认 0。
- Call 的唯一标识是 `{node, id}`。同一个 `id` 可能出现在多个节点，
  此时查询详情必须传 `node`，否则返回 `409 CALL_AMBIGUOUS`。
- `CallInfo` 中 `legs` 是 leg 总数（包含已销毁的 leg），`active_legs` 是
  当前活跃 leg 数；`leg_details` 保留完整 leg 历史，包含 `destroyed_at` 和
  `hangup_cause`。

### 发起呼叫

```http
POST /api/v1/calls
Content-Type: application/json

{
  "node": "fs1",
  "endpoint": "user/1000@example.com",
  "caller_id": "2000",
  "timeout": 30,
  "vars": {
    "cc_test": "1"
  }
}
```

- `endpoint` 必填，使用 FreeSWITCH origination endpoint 语法，例如
  `user/1000@example.com`、`sofia/gateway/gw1/13800138000`。
- `node` 可选；不传时选择第一个已连接节点。
- `timeout` 单位秒，0 表示使用 FreeSWITCH 默认值。
- `cc_call_id`、`cc_primary` 由 opencc 自动注入，不允许覆盖。
- 返回 `202 Accepted`：

```json
{
  "status": "originate_submitted",
  "node": "fs1",
  "call_id": "生成的业务 Call ID",
  "job_id": "FreeSWITCH Job-UUID"
}
```

`bgapi originate` 是异步的；通话出现在 `/api/v1/calls` 后即可继续控制。

### 挂断

```http
POST /api/v1/calls/{id}/hangup?node=fs1&cause=USER_BUSY
```

- `cause` 可选，默认 `NORMAL_CLEARING`。
- 成功返回 `{"status":"hangup_requested","call_id":"...","node":"..."}`。

### 转接

```http
POST /api/v1/calls/{id}/transfer?node=fs1
Content-Type: application/json

{
  "target": "2000",
  "context": "default",
  "leg": "both"
}
```

- `target` 必填，扩展号/目的地。
- `context` 可选；提供时使用 `XML` dialplan 和该 context。
- `leg` 可选：`a`（默认）、`b`、`both`。
- 成功返回 `{"status":"transfer_requested","call_id":"...","node":"..."}`。

### 保持 / 静音

```http
POST /api/v1/calls/{id}/hold?node=fs1
POST /api/v1/calls/{id}/unhold?node=fs1
POST /api/v1/calls/{id}/mute?node=fs1
POST /api/v1/calls/{id}/unmute?node=fs1
```

- 均无需请求体。
- 成功分别返回 `hold_requested`、`unhold_requested`、`mute_requested`、
  `unmute_requested`。

### 控制类错误码

- `400 INVALID_ARGUMENT`：endpoint/target/cause/context 等参数非法；
- `404 CALL_NOT_FOUND`：Call 不存在；
- `409 CALL_NOT_ACTIVE`：Call 没有可控制的活跃 leg；
- `409 CALL_AMBIGUOUS`：多节点存在同名 Call，未指定 `node`；
- `503 ESL_UNAVAILABLE`：节点不可用；
- `502 ESL_ERROR`：FreeSWITCH 命令执行失败。

控制接口只表示命令已提交；Call 的权威状态始终以 FreeSWITCH 后续事件为准。

## FreeSWITCH XML

```http
POST /fs/xml
Content-Type: application/x-www-form-urlencoded
```

默认关闭；只有 `fsxml.enabled=true` 且配置了 provider 时才可用。
`fsxml.allowed_cidrs` 非空时会校验来源 IP。

当前阶段 1 尚未实现 directory/dialplan provider，因此启用后返回 503，
避免 FreeSWITCH 缓存空配置。阶段 2/4 接入 MySQL 配置。
