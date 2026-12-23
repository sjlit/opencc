# P2-17 并发压测 / P3-16 CDR 写入压测

这些测试带 `load` build tag，默认不进入 CI。呼叫测试需要一个运行中的 opencc、
真实 FreeSWITCH 和至少两个已注册的 pjsua 分机；CDR 写入压测只需要一个
MySQL 或 PostgreSQL 实例。

## 环境变量

```text
OPENCC_LOADTEST_URL=http://127.0.0.1:32180
OPENCC_LOADTEST_USERNAME=admin
OPENCC_LOADTEST_PASSWORD=admin12345
OPENCC_LOADTEST_DOMAIN=test.local
OPENCC_LOADTEST_NODE=fs1
OPENCC_LOADTEST_DRIVER=mysql
# 队列测试用的两个已注册坐席设备（默认 1001,1002）
OPENCC_LOADTEST_AGENTS=1001,1002

# 可选：做 CDR 断言
OPENCC_LOADTEST_DSN=opencc:opencc_dev_2026@tcp(192.168.9.199:3306)/opencc?charset=utf8mb4&parseTime=true

# 负载参数
OPENCC_LOADTEST_COUNT=50
OPENCC_LOADTEST_CONCURRENCY=20
OPENCC_LOADTEST_RATE=10

# CDR 写入压测（TestP316CDRWrite）
OPENCC_LOADTEST_CDR_COUNT=10000
OPENCC_LOADTEST_CDR_RATE=1000
```

## 运行

```bash
# smoke
OPENCC_LOADTEST_USERNAME=admin OPENCC_LOADTEST_PASSWORD=admin12345 \
OPENCC_LOADTEST_COUNT=10 \
OPENCC_LOADTEST_RATE=5 \
OPENCC_LOADTEST_CONCURRENCY=5 \
go test -tags load -count=1 -run TestP217SimpleCalls -v ./test/load

# 50 路
OPENCC_LOADTEST_USERNAME=admin OPENCC_LOADTEST_PASSWORD=admin12345 \
OPENCC_LOADTEST_COUNT=50 \
OPENCC_LOADTEST_RATE=10 \
OPENCC_LOADTEST_CONCURRENCY=20 \
go test -tags load -count=1 -run TestP217SimpleCalls -v ./test/load

# 100 路
OPENCC_LOADTEST_USERNAME=admin OPENCC_LOADTEST_PASSWORD=admin12345 \
OPENCC_LOADTEST_COUNT=100 \
OPENCC_LOADTEST_RATE=20 \
OPENCC_LOADTEST_CONCURRENCY=30 \
go test -tags load -count=1 -run TestP217SimpleCalls -v ./test/load

# 队列/坐席忙（需要两个 pjsua 分机已注册）
OPENCC_LOADTEST_USERNAME=admin OPENCC_LOADTEST_PASSWORD=admin12345 \
go test -tags load -count=1 -run TestP217QueueAgentBusy -v ./test/load

# CDR 写入压测（不需要呼叫）
OPENCC_LOADTEST_DSN='opencc:opencc_dev_2026@tcp(192.168.9.199:3306)/opencc?charset=utf8mb4&parseTime=true' \
OPENCC_LOADTEST_CDR_COUNT=10000 \
OPENCC_LOADTEST_CDR_RATE=1000 \
go test -tags load -count=1 -run TestP316CDRWrite -v ./test/load
```

或：

```bash
OPENCC_LOADTEST_USERNAME=admin OPENCC_LOADTEST_PASSWORD=admin12345 make loadtest
OPENCC_LOADTEST_DSN='...' make cdr-loadtest
```

## 测试做了什么

- `TestP217SimpleCalls`
  - 创建/复用 `p217-simple` flow：`sleep 5s -> hangup`
  - 临时覆盖 inbound route `9999`，结束后恢复原路由
  - 通过 `POST /api/v1/calls` 发起 `loopback/9999` 呼叫
  - 检查 HTTP 接受率、最大活跃呼叫、主动等待 active calls/channels 归零
  - 配置 `OPENCC_LOADTEST_DSN` 时检查 `cdr_calls` 已完成且无 `in_progress`

- `TestP217QueueAgentBusy`
  - 创建/复用 `p217-queue` flow 和 `p217-support` 队列
  - 登录两个 pjsua 坐席
  - 发起 4 个排队 caller，确认 `assigned=2`、`waiting=2`
  - 结束后清理队列、恢复路由、登出坐席

- `TestP316CDRWrite`
  - 用独立 node 写入 1w calls / 2w legs，按 `OPENCC_LOADTEST_CDR_RATE` 限速灌入
  - 断言 Writer 无丢弃、数据库行数一致，并输出 drain 速率
  - 结束后按 node 清理测试数据

## 注意

- 测试会临时覆盖 `9999` inbound route；正常结束后会恢复。测试失败时也会在
  `t.Cleanup` 中尝试恢复。
- `TestP217QueueAgentBusy` 会调用 FreeSWITCH `hupall` 清理测试通道，仅适合
  测试环境。
- 重复转接的并发竞态由 `internal/telephony/TestConnectConcurrentSameCall`
  覆盖；真实分机转接需要额外临时分机，未放进默认 load 测试。
- CDR 断言会检查 `initiated/ringing/answered/bridged/ending` 以及兼容用的
  `in_progress` 是否为 0，避免只看旧的 `in_progress` 字段。
