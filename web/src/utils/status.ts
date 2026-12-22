/**
 * 状态注册表：状态值 -> 中文标签 + 业务 tone 的单一事实源。
 * tone 命名与 styles/tokens.css 的 --oc-status-* / --oc-*-text 系列对应，
 * 由 StatusTag 组件映射到 CSS 变量，业务代码不再直接使用 EP 的 tag type。
 */
export type StatusTone =
  | 'available'
  | 'busy'
  | 'ringing'
  | 'paused'
  | 'wrapup'
  | 'offline'
  | 'success'
  | 'warning'
  | 'danger'
  | 'info'
  | 'primary'

export interface StatusDef {
  label: string
  tone: StatusTone
}

export const AGENT_STATES: Record<string, StatusDef> = {
  logged_out: { label: '未登录', tone: 'offline' },
  available: { label: '可用', tone: 'available' },
  paused: { label: '暂停', tone: 'paused' },
  wrap_up: { label: '话后处理', tone: 'wrapup' },
}

export const CALL_STATES: Record<string, StatusDef> = {
  initiated: { label: '发起中', tone: 'info' },
  ringing: { label: '振铃', tone: 'ringing' },
  answered: { label: '已应答', tone: 'busy' },
  bridged: { label: '已桥接', tone: 'success' },
  ending: { label: '结束中', tone: 'warning' },
  ended: { label: '已结束', tone: 'offline' },
}

export const LEG_STATES: Record<string, StatusDef> = {
  new: { label: '新建', tone: 'info' },
  ringing: { label: '振铃', tone: 'ringing' },
  answered: { label: '已应答', tone: 'busy' },
  bridged: { label: '已桥接', tone: 'success' },
  ended: { label: '已结束', tone: 'offline' },
}

export const MONITOR_STATES: Record<string, StatusDef> = {
  starting: { label: '准备中', tone: 'info' },
  originating: { label: '呼叫班长', tone: 'warning' },
  active: { label: '监听中', tone: 'success' },
  ending: { label: '结束中', tone: 'warning' },
  ended: { label: '已结束', tone: 'offline' },
  failed: { label: '失败', tone: 'danger' },
}

export const QUEUE_RESULTS: Record<string, StatusDef> = {
  in_progress: { label: '排队中', tone: 'warning' },
  answered: { label: '已接听', tone: 'success' },
  abandoned: { label: '已放弃', tone: 'danger' },
  timeout: { label: '等待超时', tone: 'danger' },
  overflow: { label: '队列溢出', tone: 'warning' },
  canceled: { label: '已取消', tone: 'info' },
  unavailable: { label: '队列不可用', tone: 'danger' },
  node_restart: { label: '节点重启', tone: 'danger' },
  error: { label: '错误', tone: 'danger' },
  interrupted: { label: '已中断', tone: 'danger' },
}

export const FLOW_RUN_STATES: Record<string, StatusDef> = {
  running: { label: '运行中', tone: 'warning' },
  waiting: { label: '等待中', tone: 'warning' },
  handed_off: { label: '已转交', tone: 'primary' },
  completed: { label: '已完成', tone: 'success' },
  fallback_failed: { label: 'fallback 失败', tone: 'danger' },
  no_route: { label: '无路由', tone: 'danger' },
  max_steps: { label: '超过最大步数', tone: 'danger' },
  canceled: { label: '已取消', tone: 'info' },
  interrupted: { label: '已中断', tone: 'danger' },
}

export const CDR_STATES: Record<string, StatusDef> = {
  ...CALL_STATES,
  interrupted: { label: '已中断', tone: 'danger' },
}

export const DEVICE_STATES: Record<string, StatusDef> = {
  idle: { label: '空闲', tone: 'available' },
  reserved: { label: '预留', tone: 'info' },
  ringing: { label: '振铃', tone: 'ringing' },
  talking: { label: '通话中', tone: 'busy' },
  held: { label: '保持中', tone: 'warning' },
}

export function statusDef(
  table: Record<string, StatusDef>,
  value?: string | null,
): StatusDef {
  if (!value) return { label: '-', tone: 'info' }
  return table[value] ?? { label: value, tone: 'info' }
}

export function agentStatusDef(state?: string | null): StatusDef {
  return statusDef(AGENT_STATES, state)
}
export function callStatusDef(state?: string | null): StatusDef {
  return statusDef(CALL_STATES, state)
}
export function legStatusDef(state?: string | null): StatusDef {
  return statusDef(LEG_STATES, state)
}
export function monitorStatusDef(state?: string | null): StatusDef {
  return statusDef(MONITOR_STATES, state)
}
export function queueResultDef(result?: string | null): StatusDef {
  return statusDef(QUEUE_RESULTS, result)
}
export function flowRunStatusDef(status?: string | null): StatusDef {
  return statusDef(FLOW_RUN_STATES, status)
}
export function cdrStatusDef(state?: string | null): StatusDef {
  return statusDef(CDR_STATES, state)
}
export function deviceStatusDef(state?: string | null): StatusDef {
  return statusDef(DEVICE_STATES, state)
}
