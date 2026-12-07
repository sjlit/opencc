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

当前阶段只读：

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

挂断：

```http
POST /api/v1/calls/{id}/hangup?node=fs1&cause=USER_BUSY
```

- `node` 可选；如果不传且多个节点存在同名 Call，返回 `409 CALL_AMBIGUOUS`。
- `cause` 可选，默认 `NORMAL_CLEARING`。
- 成功返回 `{"status":"hangup_requested","call_id":"...","node":"..."}`。
- 调用结果以 FreeSWITCH 后续事件为准，接口本身只表示命令已提交。
- 错误码：`404 CALL_NOT_FOUND`、`409 CALL_NOT_ACTIVE`、
  `503 ESL_UNAVAILABLE`、`502 ESL_ERROR`。

阶段 2 后续增加：

```text
POST /api/v1/calls
POST /api/v1/calls/{id}/transfer
POST /api/v1/calls/{id}/hold
POST /api/v1/calls/{id}/unhold
POST /api/v1/calls/{id}/mute
POST /api/v1/calls/{id}/unmute
```

## FreeSWITCH XML

```http
POST /fs/xml
Content-Type: application/x-www-form-urlencoded
```

默认关闭；只有 `fsxml.enabled=true` 且配置了 provider 时才可用。
`fsxml.allowed_cidrs` 非空时会校验来源 IP。

当前阶段 1 尚未实现 directory/dialplan provider，因此启用后返回 503，
避免 FreeSWITCH 缓存空配置。阶段 2/4 接入 MySQL 配置。
