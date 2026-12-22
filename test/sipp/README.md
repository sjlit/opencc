# SIPp 真实信令压测

该场景用真实 SIP 信令验证 FreeSWITCH + opencc：

- 首次 `INVITE` 收到 `407 Proxy Authentication Required`；
- 发送 `ACK` 并带 Digest 认证重发 `INVITE`；
- 收到 `200 OK` 后 `ACK`，保持 8 秒；
- 发送 `BYE` 并等待 `200 OK`；
- 通过 `-rtp_echo` 同时打开 RTP 媒体端口。

它和 `test/load` 的分工：

- `test/load`：验证 opencc API、flow、ACD、CDR 的业务链路；
- `test/sipp`：验证真实 SIP 注册/认证/INVITE/ACK/BYE/RTP 信令路径。

## 前置条件

1. FreeSWITCH 和 opencc 正常运行；
2. SIPp 使用的设备已存在，例如 `15626585645`：
   - `devices` 表有该号码；
   - FreeSWITCH directory 密码与 `SIPP_PASS` 一致；
   - 不需要预先注册，SIPp 会直接走 `INVITE + 407` 认证。
3. 创建一个持续足够长的 flow 并挂到 `9999`：

```bash
TOKEN=$(curl -s -X POST http://127.0.0.1:32180/api/v1/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"admin12345"}' | jq -r .data.access_token)

curl -X POST http://127.0.0.1:32180/api/v1/flows \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"flow_id":"sipp-test","name":"sipp signaling test","start":"sleep","nodes":[
    {"id":"sleep","runnable":"sleep","arguments":{"seconds":15},"transitions":[{"result":"@success","next":"hangup"}]},
    {"id":"hangup","runnable":"hangup","arguments":{"cause":"NORMAL_CLEARING"}}]}'

curl -X POST http://127.0.0.1:32180/api/v1/inbound-routes \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"destination":"9999","flow_id":"sipp-test","flow_version":0}'
```

`sipp-test` 已存在时会返回 409，可忽略；需要修改 flow 时创建新版本并更新路由。

## 安装 SIPp

Debian/Ubuntu：

```bash
sudo apt-get install sip-tester
```

没有 root 时可以在 `/tmp` 解包运行（本机验证用的方式）：

```bash
cd /tmp/opencode
apt-get download sip-tester libgsl27 libgslcblas0 libwolfssl42t64 libsctp1
mkdir -p sipp-root
for deb in sip-tester_*.deb libgsl27_*.deb libgslcblas0_*.deb libwolfssl42t64_*.deb libsctp1_*.deb; do
  dpkg-deb -x "$deb" sipp-root
done
export SIPP_BIN=/tmp/opencode/sipp-root/usr/bin/sipp
export LD_LIBRARY_PATH=/tmp/opencode/sipp-root/usr/lib/x86_64-linux-gnu
```

## 运行

先跑 1 路确认认证和 media 正常：

```bash
SIPP_PASS='Pwd#15626585645' \
SIPP_CALLS=1 SIPP_CONCURRENCY=1 SIPP_RATE=1 \
SIPP_BIN="${SIPP_BIN:-sipp}" \
scripts/run-sipp.sh
```

50 并发、10 呼/秒：

```bash
SIPP_PASS='Pwd#15626585645' \
SIPP_CALLS=50 SIPP_CONCURRENCY=50 SIPP_RATE=10 \
SIPP_BIN="${SIPP_BIN:-sipp}" \
scripts/run-sipp.sh
```

关键参数：

- `-m 50`：总呼叫数；
- `-l 50`：最大并发；
- `-r 10`：每秒发起 10 路；
- 场景内 `pause 8000`：每路保持 8 秒，flow 的 `sleep` 必须大于该值；
- `-rtp_echo`：SIPp 回声 RTP，避免 FreeSWITCH 收不到媒体。

## 预期结果

SIPp 统计屏幕：

```text
Total Calls created   | 50
Successful call       | 50
Failed call           | 0
```

同时检查：

```bash
ssh root@192.168.9.199 'podman exec vos fs_cli -x "show channels count"'
# 0 total

mysql ... -e "SELECT state, COUNT(*) FROM cdr_calls WHERE caller='15626585645' GROUP BY state;"
# ended 50+ 
```

opencc 日志中应能看到 `flow started ... flow_id=sipp-test`，以及每条呼叫的 CDR。

## 清理

测试完成后删除测试路由和 flow 版本：

```bash
curl -X DELETE http://127.0.0.1:32180/api/v1/inbound-routes/9999 \
  -H "Authorization: Bearer $TOKEN"
curl -X DELETE http://127.0.0.1:32180/api/v1/flows/sipp-test/versions/1 \
  -H "Authorization: Bearer $TOKEN"
```

如果不再需要，可在数据库中删除测试 flow 行。

## 注意

- 场景固定请求 `sip:9999@[remote_ip]:[remote_port]`，From/Contact 使用 `[service]`，由 `-s` 指定；
- 认证使用 `-au/-ap`，场景中的 `[authentication]` 会自动生成 `Proxy-Authorization`；
- 首次 `407` 的 ACK 必须复用原始 `Via` 分支，场景使用 `[last_Via:]`，否则 FreeSWITCH 会持续重发 407；
- `-trace_stat` 输出 CSV，`-trace_err` 输出异常消息，便于失败时排查；
- 该场景不执行 `REGISTER`，验证的是 `INVITE` 认证路径；需要注册压力时另加 REGISTER 场景。

## 外呼网关场景（50 设备）

该场景模拟 50 个 SIP 设备通过 opencc 外呼到两组点对点网关：

```text
SIPp B1..B50 (18100..18149, 端口 5100..5149)
  每个设备按 80/20 选择被叫：
    91234 (80%) -> outbound route sipp-out-a -> trunk sipp-gw
    92234 (20%) -> outbound route sipp-out-r -> trunk sipp-gw-r
        |
        v
FreeSWITCH / opencc outbound route
        |
        +--> SIPp A answer UAS 192.168.6.76:5080
        |      等待 5~15s -> 200 OK -> 保持 60s -> BYE
        |
        +--> SIPp R reject UAS 192.168.6.76:5081
               等待 5~15s -> 486 Busy Here
```

两个网关分别固定接听/拒绝，80/20 由设备侧的被叫号码决定，避免 SIPp
条件分支和随机数在同一批进程中相关。

### 前置配置

创建设备 `18100`~`18149`（幂等，409 可忽略）：

```bash
TOKEN=$(curl -s -X POST http://127.0.0.1:32180/api/v1/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"admin12345"}' | jq -r .data.access_token)

for i in $(seq 0 49); do
  n=$((18100+i))
  curl -s -o /dev/null -X POST http://127.0.0.1:32180/api/v1/devices \
    -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
    -d "{\"number\":\"$n\",\"display_name\":\"sipp $n\",\"password\":\"Pwd#$n\",\"call_timeout\":30,\"user_context\":\"default\",\"caller_id_name\":\"$n\",\"caller_id_number\":\"$n\",\"enabled\":true}"
done
```

创建两个 peer trunk：

```bash
curl -X POST http://127.0.0.1:32180/api/v1/trunks \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"sipp-gw","trunk_mode":"peer","profile":"default","gateway_name":"sipp-gw","proxy":"192.168.6.76:5080","transport":"udp","from_domain":"ssa.dialme.cn","enabled":true}'

curl -X POST http://127.0.0.1:32180/api/v1/trunks \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"sipp-gw-r","trunk_mode":"peer","profile":"default","gateway_name":"sipp-gw-r","proxy":"192.168.6.76:5081","transport":"udp","from_domain":"ssa.dialme.cn","enabled":true}'
```

创建两个 outbound route：

```bash
curl -X POST http://127.0.0.1:32180/api/v1/outbound-routes \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"sipp-out-a","priority":10,"match_prefix":"91","strip_digits":2,"trunk_name":"sipp-gw","caller_id_mode":"device","enabled":true}'

curl -X POST http://127.0.0.1:32180/api/v1/outbound-routes \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"sipp-out-r","priority":10,"match_prefix":"92","strip_digits":2,"trunk_name":"sipp-gw-r","caller_id_mode":"device","enabled":true}'
```

确认两个 gateway 已加载：

```bash
ssh root@192.168.9.199 \
  'podman exec vos fs_cli -x "sofia status" | grep sipp-gw'
```

### 运行

终端 1，接听网关：

```bash
SIPP_BIN=/tmp/opencode/sipp-root/usr/bin/sipp \
LD_LIBRARY_PATH=/tmp/opencode/sipp-root/usr/lib/x86_64-linux-gnu \
scripts/run-sipp-gateway.sh
```

终端 2，拒绝网关：

```bash
SIPP_BIN=/tmp/opencode/sipp-root/usr/bin/sipp \
LD_LIBRARY_PATH=/tmp/opencode/sipp-root/usr/lib/x86_64-linux-gnu \
scripts/run-sipp-gateway-reject.sh
```

终端 3，50 个设备各发起 10 路外呼：

```bash
SIPP_BIN=/tmp/opencode/sipp-root/usr/bin/sipp \
LD_LIBRARY_PATH=/tmp/opencode/sipp-root/usr/lib/x86_64-linux-gnu \
SIPP_DEVICE_COUNT=50 SIPP_CALLS=10 SIPP_STAGGER=0.2 \
scripts/run-sipp-device-fleet.sh
```

fleet 脚本会为每个设备生成 `decisions-<number>.csv`，每 10 路包含
8 个 `91234` 和 2 个 `92234`，并按设备索引旋转拒绝位置，保证总量约 80/20
且拒绝不会集中在同一时刻。

参数说明：

- 每个设备一个 SIPp 进程，独立本地端口、REGISTER Contact 和 RTP 端口段；
- `-l 1`：每个设备同时最多 1 路呼叫；
- 50 个进程 => 约 50 路总并发；
- 接听 call 约 65~75 秒，拒绝 call 约 5~15 秒；
- `SIPP_CALLS=10` 时 50 个设备合计约 500 路，时间约 10 分钟；
- `SIPP_STAGGER` 用于错开启动，避免 50 个 REGISTER/INVITE 同时冲击 FreeSWITCH。

### 预期结果

fleet 结束输出：

```text
fleet done: processes_failed=0 completed=500 answered=400 rejected=100
```

- `completed` 是 SIPp 场景完成数（486 也算完成）；
- `answered` / `rejected` 来自场景内自定义 counter，分别对应 200 和 486 分支；
- 不要看 SIPp 的 `FailedCall`，它统计的是脚本异常/超时，不是 SIP 486。

同时检查：

```bash
# 50 条注册
ssh root@192.168.9.199 \
  'podman exec vos fs_cli -x "show registrations as json"'

# 稳态约 80 条通道（约 40 路已接听，每路 2 条 leg）
ssh root@192.168.9.199 \
  'podman exec vos fs_cli -x "show channels count"'

# CDR 按被叫区分接听/拒绝
mysql ... -e "SELECT callee, COUNT(*) FROM cdr_calls
  WHERE caller BETWEEN '18100' AND '18149' GROUP BY callee;"
```

### 清理

删除 outbound route 和 trunk（设备按需保留）：

```bash
for route in sipp-out-a sipp-out-r; do
  curl -X DELETE "http://127.0.0.1:32180/api/v1/outbound-routes/$route" \
    -H "Authorization: Bearer $TOKEN"
done
for trunk in sipp-gw sipp-gw-r; do
  curl -X DELETE "http://127.0.0.1:32180/api/v1/trunks/$trunk" \
    -H "Authorization: Bearer $TOKEN"
done
```

停止 SIPp 进程后，可用 FreeSWITCH `flush_inbound_reg` 或等待注册过期清理 50 条注册。

### 注意

- SIPp 3.7 不支持 `[last_*.value]`，接听网关的 BYE 通过 `ereg` 提取主叫 tag，
  用 `[$1]`/`[$2]` 构造 From/To；
- `SEQUENTIAL` 是 SIPp injection 文件的第一行，缺少会报
  `Unknown file type`；
- 每个设备每通呼叫都会重新 REGISTER，便于保持注册状态，但会增加注册信令；
- FreeSWITCH 会向注册设备发送 MWI NOTIFY，SIPp 会丢弃并在 `*-err.log` 中记录，
  不影响呼叫。

## 呼入排队场景（50 坐席）

该场景用 50 个 SIPp UAS 模拟坐席，用 60 路 SIPp caller 模拟呼入排队：

```text
SIPp caller 18200:5200 (60 并发)
  INVITE 9999
        |
        v
flow queue-inbound -> queue sipp-inbound (50 个 agent user)
        |
        v
SIPp agent UAS 18100..18149:5100..5149
  收 INVITE -> 180 -> 200 -> 收 ACK
  保持 30s -> BYE
```

### 前置配置

1. 保留 `18100`~`18149` 设备；
2. 创建 50 个 agent user：
   - username `sipp-18100` ~ `sipp-18149`
   - `role=agent`
   - `primary_device_number=181xx`
   - `acd_enabled=true`
3. 创建 caller 设备 `18200`；
4. 创建队列 `sipp-inbound`，成员填 50 个 agent user_id；
5. 创建 flow：

```json
{
  "flow_id": "queue-inbound",
  "name": "inbound queue test",
  "start": "queue",
  "nodes": [
    {"id":"queue","runnable":"queue","arguments":{"queue_name":"sipp-inbound"},"transitions":[
      {"result":"@timeout","next":"hangup"},
      {"result":"@overflow","next":"hangup"},
      {"result":"@error","next":"hangup"}]},
    {"id":"hangup","runnable":"hangup","arguments":{"cause":"NORMAL_CLEARING"}}
  ]
}
```

6. inbound route：`9999 -> queue-inbound`。

### 运行顺序

**先注册 50 个坐席设备**：

```bash
SIPP_BIN=/tmp/opencode/sipp-root/usr/bin/sipp \
LD_LIBRARY_PATH=/tmp/opencode/sipp-root/usr/lib/x86_64-linux-gnu \
scripts/run-sipp-agent-register-fleet.sh
```

注册进程退出后，注册仍然有效（Expires 3600）。**再启动 50 个 UAS 占用相同端口**：

```bash
SIPP_BIN=/tmp/opencode/sipp-root/usr/bin/sipp \
LD_LIBRARY_PATH=/tmp/opencode/sipp-root/usr/lib/x86_64-linux-gnu \
SIPP_UAS_CALLS=30 \
scripts/run-sipp-agent-uas-fleet.sh
```

然后逐个调用 agent login：

```text
POST /api/v1/users/{user_id}/agent/login
{"device_number":"181xx"}
```

确认：

```bash
GET /api/v1/queues/sipp-inbound/state
# agents.available = 50
```

caller 账号 `18200` 只需单独注册一次：

```bash
SIPP_BIN=... LD_LIBRARY_PATH=... \
./sipp -sf test/sipp/agent-register.xml 192.168.9.199:5060 \
  -i 192.168.6.76 -p 5200 -s 18200 -au 18200 -ap 'Pwd#18200' -m 1
```

最后启动 60 路 caller（示例运行 5 分钟）：

```bash
SIPP_BIN=/tmp/opencode/sipp-root/usr/bin/sipp \
LD_LIBRARY_PATH=/tmp/opencode/sipp-root/usr/lib/x86_64-linux-gnu \
SIPP_CALLER=18200 SIPP_CALLER_PASSWORD='Pwd#18200' \
SIPP_CALLS=1000 SIPP_CONCURRENCY=60 SIPP_RATE=10 \
timeout -s INT 300 scripts/run-sipp-caller-queue.sh
```

### 预期结果

- 50 个坐席全部 `busy`；
- `waiting_calls` 在 10~30 左右波动；
- 每通坐席通话约 30 秒，wrap-up 5 秒；
- caller 进入队列时立即收到 200，随后等待坐席 BYE；
- 结束后 `cdr_queue_attempts` 有 answered/timeout 记录。

### 注意

- agent 可以先 login 再注册；未注册时登录成功但记为 `not_ready`（不可被分配），注册后自动可选；
- 注册和 UAS 使用相同本地端口，因此注册进程必须先退出，UAS 再绑定；
- caller 的 200 是队列应答，不是坐席接听；caller 场景要一直等到 BYE；
- 坐席 UAS 在 30 秒超时后主动 BYE，并处理 caller 提前 BYE 的情况；
- 该场景数据按约定保留，不自动清理 queue/route/users/devices；
- 测试结束可以停止 UAS；注册和 agent login 属于运行时状态，复用前重新注册并登录。

## 异常与流程场景（P0）

这些场景用于验证“呼叫接不通/提前挂断/坐席异常”等路径。默认仍然复用
`sipp-inbound` 队列和 18100~18149 坐席设备。

### 队列超时

把所有坐席 logout 或 pause，临时把队列等待时间调短：

```bash
# 先 GET /api/v1/queues/sipp-inbound，删除响应里的 domain 后修改
# max_wait_seconds，再 PUT 回去；测试后恢复 180。
SIPP_BIN=/usr/bin/sipp SIPP_CALLER=18200 SIPP_CALLER_PASSWORD='Pwd#18200' \
SIPP_CALLS=3 SIPP_CONCURRENCY=3 SIPP_RATE=3 \
SIPP_OUT_DIR=/tmp/opencc-caller-timeout \
scripts/run-sipp-caller-queue.sh
```

预期：

- caller 收到排队放音，`max_wait_seconds` 到点后收到 BYE；
- `cdr_queue_attempts.result = timeout`；
- `QueueState.Stats.Timeout` 增加，结束后 `show channels count = 0`。

### 主叫排队中放弃

`caller-abandon.xml` 在收到 200 后 3 秒主动发 BYE：

```bash
SIPP_SCENARIO=test/sipp/caller-abandon.xml \
SIPP_CALLER=18200 SIPP_CALLER_PASSWORD='Pwd#18200' \
SIPP_CALLS=3 SIPP_CONCURRENCY=3 SIPP_RATE=3 \
SIPP_OUT_DIR=/tmp/opencc-caller-abandon \
scripts/run-sipp-caller-queue.sh
```

预期：`cdr_queue_attempts.result = abandoned`，不产生 answered，waiting/assigned 立即回落。
只登录 18100 并运行 `noanswer` UAS 时，同一个场景可以覆盖“坐席振铃期间主叫挂断”。

### 坐席振铃超时 / 拒绝 / 慢接听

用 mixed fleet 指定每个坐席的行为：

```bash
# 18100 一直不接，18101 正常接听，验证默认 30s 振铃超时后重试到下一个坐席
SIPP_AGENTS='18100=noanswer,18101=answer' \
SIPP_UAS_CALLS=10 SIPP_OUT_DIR=/tmp/opencc-uas-retry \
scripts/run-sipp-agent-uas-mixed.sh

# 18100 直接 486，18101 正常接听
SIPP_AGENTS='18100=reject,18101=answer' \
SIPP_UAS_CALLS=10 SIPP_OUT_DIR=/tmp/opencc-uas-reject \
scripts/run-sipp-agent-uas-mixed.sh

# 18100 振铃 12 秒后接听（默认 ring_timeout=30s）
SIPP_AGENTS='18100=slow,18101=answer' \
SIPP_UAS_CALLS=10 SIPP_OUT_DIR=/tmp/opencc-uas-slow \
scripts/run-sipp-agent-uas-mixed.sh
```

预期：

- noanswer：约 30 秒后该坐席收到 CANCEL，队列立即改派下一个可用坐席；
- reject：约 1 秒内收到 486，队列改派下一个坐席；
- slow：12 秒内接听成功，不触发 ring timeout；
- 日志出现 `queue agent failed` / `connect failed`，但 caller 最终 answered；
- 失败坐席进入短时间 cool-down，不会被连续重试；
- 结束后 `show channels count = 0`。

### DTMF IVR 菜单

新建 `9998` 入口和 `menu-inbound` flow：

```json
{
  "flow_id": "menu-inbound",
  "name": "inbound menu test",
  "start": "menu",
  "nodes": [
    {"id":"menu","runnable":"input",
     "arguments":{"sound":"silence_stream://1000","min":1,"max":1,"tries":3,"timeout_ms":5000},
     "transitions":[
       {"result":"1","next":"queue"},
       {"result":"9","next":"hangup"},
       {"result":"@timeout","next":"hangup"},
       {"result":"@invalid","next":"hangup"},
       {"result":"@error","next":"hangup"}]},
    {"id":"queue","runnable":"queue","arguments":{"queue_name":"sipp-inbound"},"transitions":[
      {"result":"@timeout","next":"hangup"},
      {"result":"@overflow","next":"hangup"},
      {"result":"@error","next":"hangup"}]},
    {"id":"hangup","runnable":"hangup","arguments":{"cause":"NORMAL_CLEARING"}}
  ]
}
```

按 `1` 进队列，按 `9` 直接挂断；三次都不按键（约 15 秒）走 `@timeout` 挂断。
FreeSWITCH `default.xml` 需要把 9998 转入 opencc context，例如：

```xml
<extension name="opencc_test">
  <condition field="destination_number" expression="^999[789]$">
    <action application="transfer" data="${destination_number} XML opencc"/>
  </condition>
</extension>
```

`caller-info-dtmf.xml` 在收到 200 后用 SIP INFO 发送 `Signal=1`：

```bash
SIPP_SCENARIO=test/sipp/caller-info-dtmf.xml \
SIPP_CALLER=18200 SIPP_CALLER_PASSWORD='Pwd#18200' \
SIPP_CALLS=1 SIPP_CONCURRENCY=1 SIPP_RATE=1 \
SIPP_OUT_DIR=/tmp/opencc-caller-dtmf \
scripts/run-sipp-caller-queue.sh
```

预期：`flow started ... flow_id=menu-inbound`，菜单节点 result=1，随后进入队列；
按 9 使用 `caller-info-dtmf-9.xml`，应直接 hangup、不产生 queue enqueue；
不发按键使用 `caller-menu-timeout.xml`，菜单 result=@timeout 后 hangup。

### RFC2833 DTMF（需要 CAP_NET_RAW）

`play_dtmf` 通过 raw socket 发送 RFC2833 RTP 事件，需要 root 或 capability：

```bash
sudo setcap cap_net_raw+ep /usr/bin/sipp
getcap /usr/bin/sipp
# /usr/bin/sipp cap_net_raw=ep
```

然后：

```bash
SIPP_SCENARIO=test/sipp/caller-dtmf-rfc2833.xml \
SIPP_CALLER=18200 SIPP_CALLER_PASSWORD='Pwd#18200' \
SIPP_CALLS=1 SIPP_CONCURRENCY=1 SIPP_RATE=1 \
SIPP_OUT_DIR=/tmp/opencc-caller-rfc2833 \
scripts/run-sipp-caller-queue.sh
```

按 9 使用 `caller-dtmf-rfc2833-9.xml`。

> 本机 SIPp 3.7.2 的 `play_dtmf` 实际固定使用 telephone-event payload type 96，
> 即使第三个参数写成 101 也一样。SDP 必须 offer `a=rtpmap:96 telephone-event/8000`，
> 否则 FreeSWITCH 会按 101 协商、忽略 96 事件。抓包确认事件包 payload 以
> `01 0a ...`（digit 1）或 `09 ...`（digit 9）开头。
>
> 没有 CAP_NET_RAW 时使用 SIP INFO 场景（`caller-info-dtmf*.xml`）。
> 如果 FreeSWITCH profile 关闭了 INFO DTMF，需要在 profile 中启用。

### 通话控制 API

`agent-call-control.xml` 作为被叫，处理 hold/unhold 两次 re-INVITE，然后等待 API 挂断：

```bash
SIPP_AGENTS='18101=control' \
SIPP_UAS_CALLS=5 SIPP_OUT_DIR=/tmp/opencc-uas-control \
scripts/run-sipp-agent-uas-mixed.sh
```

然后：

```bash
call_id=$(curl -s -X POST http://127.0.0.1:32180/api/v1/calls \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"endpoint":"user/18101","device_number":"18101","leg_role":"agent","timeout_seconds":20}' \
  | jq -r .data.call_id)

curl -X POST .../calls/$call_id/hold
curl -X POST .../calls/$call_id/unhold
curl -X POST .../calls/$call_id/mute
curl -X POST .../calls/$call_id/unmute
curl -X POST .../calls/$call_id/hangup
```

预期：hold/unhold 各产生一次 re-INVITE，`LegInfo.Held` 在 1/0 之间变化，
mute/unmute 走 `uuid_audio`，hangup 后 channels 归零。
设备级转接必须显式指定 `"transfer_mode":"device"`：

```bash
curl -X POST .../calls/$call_id/transfer \
  -H 'Content-Type: application/json' \
  -d '{"target":"18100","transfer_mode":"device"}'
```

不指定时走 dialplan；`opencc` context 没有普通分机 extension，目标可能无法接通。

### 混合异常压测

13 个正常接听、1 个 486、1 个 noanswer，外加一部分 caller 排队中放弃：

```bash
SIPP_AGENTS='18100=answer,...,18112=answer,18113=reject,18114=noanswer' \
SIPP_UAS_CALLS=10 SIPP_OUT_DIR=/tmp/opencc-uas-mixed \
scripts/run-sipp-agent-uas-mixed.sh

# 正常 caller
SIPP_CALLER=18200 SIPP_CALLER_PASSWORD='Pwd#18200' SIPP_CALLER_PORT=5200 \
SIPP_CALLS=24 SIPP_CONCURRENCY=20 SIPP_RATE=4 \
SIPP_OUT_DIR=/tmp/opencc-mixed-normal scripts/run-sipp-caller-queue.sh &

# 排队中放弃的 caller，使用另一个本地端口
SIPP_SCENARIO=test/sipp/caller-abandon.xml \
SIPP_CALLER=18200 SIPP_CALLER_PASSWORD='Pwd#18200' SIPP_CALLER_PORT=5201 \
SIPP_CALLS=6 SIPP_CONCURRENCY=6 SIPP_RATE=1 \
SIPP_OUT_DIR=/tmp/opencc-mixed-abandon scripts/run-sipp-caller-queue.sh &
```

预期：answered/abandoned 都有，waiting 最终归零，无 stuck assignment，
所有 caller 都有终态，CDR attempts 与 QueueState 一致。
