# Deployment Boundaries

本文档定义当前版本的生产支持边界。README、`architecture.md`、
`stage2-design.md`、`api.md`、`flows.md` 等文档如果与本文冲突，以本文为准。

目标是把“已经支持的能力”和“明确不支持、只在开发/测试中可用的能力”分开，
避免把配置上能写的东西误当成生产承诺。

## 支持矩阵

| 能力 | 当前版本 | 说明 |
|---|---|---|
| 单 opencc + 单 FreeSWITCH 节点 | ✅ 生产支持 | 当前推荐部署形态 |
| 单 opencc + 多 FreeSWITCH 节点直连 | ⚠️ 仅开发/测试 | ACD、监控、转接不承诺跨节点 |
| 多 FreeSWITCH + Kamailio 前置 | 🚧 后续方案 | 当前 edge 模式仍属联调能力 |
| 维护窗口重启 | ✅ 支持 | 会中断通话 |
| 滚动升级不断话 | ❌ 不支持 | 非当前目标 |
| 启动接管 FreeSWITCH 存量通话 | ❌ 不支持 | 启动先挂断存量通道再开放节点 |
| ESL 重连后精确恢复状态 | ❌ 不支持 | 重连触发 clean-slate 清理，不恢复旧通话 |
| 跨节点监听 / 耳语 / 强插 | ❌ 不支持 | 不在当前范围 |
| 多 opencc 实例 active-active | ❌ 不支持 | 运行时状态在单进程内存中 |

## 重启与升级语义

当前版本只支持“维护窗口重启”。它不提供优雅下线（drain）、通话接管或无损升级。

- 收到 SIGTERM/SIGINT 后，opencc 会关闭 Runtime 中的活跃 Call；仍活跃的 leg 会被标记
  `force_close`，并向 FreeSWITCH 发送挂断。
- 重启会中断所有正在进行的通话。
- ACD 等待者、坐席登录/暂停状态、监控会话、队列和坐席的内存统计都会丢失。
- WebSocket 推送订阅、未发送事件和事件 Broker 队列都会丢失；事件无持久化、
  不补发，客户端重连后需要重新订阅并获取当前快照。
- 启动时不会接管 FreeSWITCH 上已经存在的通话：节点先进入 `recovering`，
  挂断存量 channel 并清空本地状态后才切回 `ready`。
- 启动时数据库里遗留的未完成 CDR、leg 和 queue attempt 会标记为
  `interrupted`。

维护窗口建议流程：

```text
1. 在 SIP edge/trunk 停止新呼入；
2. 通知坐席停止外呼，等待当前通话结束；
3. 确认 /api/v1/calls 没有活跃通话，或明确接受中断；
4. 停止 opencc，升级，启动；
5. 等待 /readyz 返回 ready（节点恢复完成）；
6. 检查设备注册、队列状态和坐席登录。
```

## 节点恢复与 ESL 重连语义

节点恢复采用 clean-slate 策略：**无法证明状态连续时，先清理再开放**。

触发条件：

- 进程启动；
- ESL reader 断线重连；
- 事件提交超时或设备绑定冲突等无法收敛的状态异常；
- 已就绪节点断开。

恢复过程：

1. 节点进入 `recovering`，`/readyz` 返回 `503 NODE_RECOVERING`；启用
   `/fs/xml` 时，opencc 管理的 dialplan 在恢复期间返回挂断，避免新呼叫进入；
2. 关闭该节点本地 Call，释放设备绑定、预留和 ACD assignment，排队等待者按
   `node_restart` 收口；
3. 查询 `show channels as json`，挂断该节点上的所有 channel（原因
   `ORPHAN_RECOVERY`）；
4. 持续轮询直到连续静默窗口内 channel 列表为空；期间新出现的通道继续清理；
5. 重新同步 SIP 注册；确认节点连接正常后切回 `ready`。

不会做：

- 回放断线期间丢失的 `CHANNEL_ANSWER` / `CHANNEL_BRIDGE` /
  `CHANNEL_UNBRIDGE` / hold 事件；
- 根据 `uuid_dump` 重建存活通道的 bridge/hold 状态；
- 接管 opencc 启动前已经存在的 Call。

影响：

- 短暂 ESL 重连也会挂断该节点上的活跃通话；这是当前版本的明确取舍；
- 恢复失败时节点保持 `recovering` 并持续重试，不会开放流量；
- 不要把 ESL 重连当成无损高可用。需要精确状态时，应使用维护窗口重启，
  或等通话自然结束后再操作。

## 节点与 ACD / 监控 / 转接

当前生产边界是单 FreeSWITCH 节点。

- ACD、监控、转接只保证在同一个 FreeSWITCH 节点内完成。
- `telephony.domains` 的多节点配置仅用于开发和测试，不作为生产 HA 能力。
- 不要依赖同一个 opencc 实例做跨节点 ACD 分配、跨节点监听/耳语/强插，
  或跨节点媒体转接。
- 即使配置了多个节点，ACD、监控、转接的跨节点语义也不在当前支持范围内。

后续多节点方案是在 FreeSWITCH 前面部署 Kamailio（或等价 SIP edge），
由 Kamailio 负责分机注册、呼叫接入和节点选择；opencc 仍然只做单节点媒体
控制和 ACD 调度，不直接做跨节点媒体中继。

当前的 edge 注册推送 + ACD 仍属于联调能力，不作为生产承诺。启用前必须
确认 registrar 与 ACD 节点亲和的语义一致，并解决 opencc 重启后 edge 注册
状态需要等待下一次 REGISTER 的问题。

## 明确非目标

当前版本明确不做：

- 优雅下线 / drain；
- 启动时接管 FreeSWITCH 存量通话；
- ESL 事件回放或精确状态重建；
- 跨节点 ACD、监控、转接；
- 跨节点媒体中继；
- 多 opencc 实例 active-active；
- 多实例共享 ACD、坐席或监控状态。

## 边界变更规则

任何试图把上述“非目标”变成支持能力的改动，必须先提供设计说明、
故障语义、验收测试和回滚方案，并同步更新本文档。
