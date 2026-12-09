# opencc

轻量 CTI 核心服务。

当前进度：阶段 1 已完成；可靠性底座（心跳、重连对账、原子快照、完整 leg
历史）、呼叫控制 API（Originate/Hangup/Transfer/Hold/Mute）、分机控制 API
、CDR 异步落库与查询/超时清理、`/fs/xml` opencc entry dialplan 和 MySQL directory、MySQL flows 和 FlowActor
基础节点、Go 托管的分机 originate+bridge 转接、queue/ACD MVP、统一设备/坐席
状态已落地。分机/API/流程/CDR 已按 domain 隔离；业务控制优先使用
`/api/v1/domains/{domain}/extensions/{ext}/...`。ACD 坐席通过
`/agent/login`、`/agent/pause` 等接口管理，设备运行时状态统一由
`telephony.DeviceRegistry` 持有，ACD 不再保存第二份坐席状态。队列定义和成员
已落 MySQL（按 domain 严格隔离），flow 只引用队列名；等待音乐已接入
（默认 `local_stream://default`，可按队列配置），TTS 排位播报已接入
（`tts_commandline` + 模板）；流程 CRUD/reload 和 inbound route 已接入，
分机 SIP 注册状态、设备 CRUD、动态 directory、trunk/outbound route、动态
`sofia.conf` gateway、配置快照和队列实时状态 API 已接入。

domain 与 node 的关系：

- 一个 domain 可以跨多个 FreeSWITCH 节点；
- 一个 Call 只在一台 FreeSWITCH 上；
- 跨 domain 转接只支持同节点，跨节点转接暂不支持；
- 未配置 `telephony.domains` 时为单 domain 模式，所有节点通用。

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
```

系统状态：

```bash
curl -H 'X-API-Key: dev-api-key' http://127.0.0.1:32180/api/v1/system/status
```

并发压测需要真实 FreeSWITCH 和已注册的 pjsua 分机，默认不进入 CI：

```bash
OPENCC_LOADTEST_API_KEY=dev-api-key make loadtest
```

参数、场景和清理说明见 `test/load/README.md`。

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
