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
GET /api/v1/calls
GET /api/v1/calls/{id}
```

阶段 2 增加：

```text
POST /api/v1/calls
POST /api/v1/calls/{id}/hangup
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
