# opencc

轻量 CTI 核心服务。

当前进度：阶段 1 已完成；可靠性底座（心跳、重连对账、原子快照、完整 leg
历史）、呼叫控制 API（Originate/Hangup/Transfer/Hold/Mute）、分机控制 API
和 CDR 异步落库已落地。业务控制优先使用
`/api/v1/extensions/{ext}/...`；IVR/ACD 待开发。

安全默认值：

- `auth.api_key` 必填；本地如确实不需要鉴权，显式设置 `auth.allow_empty: true`；
- `debug.enabled` 默认 false，调试 ESL API 不注册；
- `fsxml.enabled` 默认 false，阶段 2 实现 provider 后再开启；启用时必须配置
  `fsxml.allowed_cidrs`，或显式设置 `fsxml.allow_all: true`（仅本地开发）；
- `freeswitch.allow_no_nodes` 默认 false，避免无节点时服务仍然报告 ready；
- 配置使用严格 YAML 解析，拼错的配置项会直接启动失败。

## 技术栈

- Go 1.27.1
- `net/http` / JSON
- MySQL（本地开发使用 192.168.9.199 的 MariaDB 12.3.3）
- 不使用 aeus / gRPC / protobuf / NATS / Redis

## 运行

```bash
cp configs/config.example.yaml configs/config.local.yaml
# 修改 DSN、FreeSWITCH 节点和 API Key
OPENCC_CONFIG=configs/config.local.yaml go run ./cmd/cc
```

默认 HTTP 端口：`32180`。

健康检查：

```bash
curl http://127.0.0.1:32180/healthz
curl http://127.0.0.1:32180/readyz
```

系统状态：

```bash
curl -H 'X-API-Key: dev-api-key' http://127.0.0.1:32180/api/v1/system/status
```

## 目录

```text
cmd/cc                 启动入口
internal/app           应用装配
internal/config        配置加载
internal/httpapi       HTTP 路由与中间件
internal/auth          API Key 鉴权
internal/esl           FreeSWITCH ESL 客户端
internal/telephony     Call Actor 与事件路由
internal/ivr           IVR（阶段 2）
internal/acd           ACD（阶段 2）
internal/cdr           CDR（阶段 3）
internal/fsxml         FreeSWITCH XML 配置接口
internal/store         MySQL 连接与迁移
internal/logger        日志
internal/version       版本
configs                配置示例
```

## 迁移

启动时自动执行 `internal/store/migrations` 下的 goose 迁移。
