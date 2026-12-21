import type { AgentState } from '@/apis/types'

export type TagType = 'primary' | 'success' | 'info' | 'warning' | 'danger'

const ACD_STATE_LABELS: Record<string, string> = {
  logged_out: '未登录',
  available: '可用',
  paused: '暂停',
  wrap_up: '话后处理',
}

const ACD_STATE_TAGS: Record<string, TagType> = {
  logged_out: 'info',
  available: 'success',
  paused: 'warning',
  wrap_up: 'primary',
}

export function acdStateLabel(state?: string): string {
  if (!state) return '-'
  return ACD_STATE_LABELS[state] ?? state
}

export function acdStateTagType(state?: string): TagType {
  if (!state) return 'info'
  return ACD_STATE_TAGS[state] ?? 'info'
}

function isFutureTimestamp(value: string | undefined, nowMs: number): boolean {
  if (!value) return false
  const parsed = Date.parse(value)
  return Number.isFinite(parsed) && parsed > nowMs
}

/** True while the agent owns a ringing/talking ACD assignment. */
export function agentIsBusy(agent: Pick<AgentState, 'assignment'>): boolean {
  return Boolean(agent.assignment)
}

/**
 * True when the agent can actually receive a new ACD offer right now.
 * `acd_state=available` alone is not enough: an agent keeps that state while
 * assigned to a call and while in wrap-up/cooldown windows.
 */
export function agentIsReady(
  agent: Pick<AgentState, 'acd_state' | 'assignment' | 'wrap_up_until' | 'next_eligible_at'>,
  nowMs: number = Date.now(),
): boolean {
  if (agent.acd_state !== 'available') return false
  if (agent.assignment) return false
  if (isFutureTimestamp(agent.wrap_up_until, nowMs)) return false
  if (isFutureTimestamp(agent.next_eligible_at, nowMs)) return false
  return true
}

const CALL_STATE_LABELS: Record<string, string> = {
  initiated: '发起中',
  ringing: '振铃',
  answered: '已应答',
  bridged: '已桥接',
  ending: '结束中',
  ended: '已结束',
}

const CALL_STATE_TAGS: Record<string, TagType> = {
  initiated: 'info',
  ringing: 'warning',
  answered: 'primary',
  bridged: 'success',
  ending: 'warning',
  ended: 'info',
}

export function callStateLabel(state?: string): string {
  if (!state) return '-'
  return CALL_STATE_LABELS[state] ?? state
}

export function callStateTagType(state?: string): TagType {
  if (!state) return 'info'
  return CALL_STATE_TAGS[state] ?? 'info'
}

const LEG_STATE_LABELS: Record<string, string> = {
  new: '新建',
  ringing: '振铃',
  answered: '已应答',
  bridged: '已桥接',
  ended: '已结束',
}

const LEG_STATE_TAGS: Record<string, TagType> = {
  new: 'info',
  ringing: 'warning',
  answered: 'primary',
  bridged: 'success',
  ended: 'info',
}

export function legStateLabel(state?: string): string {
  if (!state) return '-'
  return LEG_STATE_LABELS[state] ?? state
}

export function legStateTagType(state?: string): TagType {
  if (!state) return 'info'
  return LEG_STATE_TAGS[state] ?? 'info'
}

const LEG_ROLE_LABELS: Record<string, string> = {
  caller: '主叫',
  callee: '被叫',
  agent: '坐席',
  supervisor: '班长',
}

export function legRoleLabel(role?: string): string {
  if (!role) return '-'
  return LEG_ROLE_LABELS[role] ?? role
}

export function directionLabel(direction?: string): string {
  if (!direction) return '-'
  if (direction === 'inbound') return '呼入'
  if (direction === 'outbound') return '呼出'
  return direction
}

const CALL_END_REASON_LABELS: Record<string, string> = {
  normal: '正常结束',
  busy: '忙',
  no_answer: '无应答',
  canceled: '已取消',
  failed: '失败',
  timeout: '超时',
  shutdown: '服务关闭',
  max_duration: '超过最大时长',
  interrupted: '中断',
  stale_cleanup: '超时清理',
}

export function callEndReasonLabel(reason?: string): string {
  if (!reason) return '-'
  return CALL_END_REASON_LABELS[reason] ?? reason
}

const MONITOR_STATE_LABELS: Record<string, string> = {
  starting: '准备中',
  originating: '呼叫班长',
  active: '监听中',
  ending: '结束中',
  ended: '已结束',
  failed: '失败',
}

const MONITOR_STATE_TAGS: Record<string, TagType> = {
  starting: 'info',
  originating: 'warning',
  active: 'success',
  ending: 'warning',
  ended: 'info',
  failed: 'danger',
}

export function monitorStateLabel(state?: string): string {
  if (!state) return '-'
  return MONITOR_STATE_LABELS[state] ?? state
}

export function monitorStateTagType(state?: string): TagType {
  if (!state) return 'info'
  return MONITOR_STATE_TAGS[state] ?? 'info'
}

const MONITOR_MODE_LABELS: Record<string, string> = {
  listen: '监听',
  whisper: '耳语',
  barge: '强插',
}

export function monitorModeLabel(mode?: string): string {
  if (!mode) return '-'
  return MONITOR_MODE_LABELS[mode] ?? mode
}

const WHISPER_SIDE_LABELS: Record<string, string> = {
  target: '仅被监听方',
  peer: '仅对端',
}

export function whisperSideLabel(side?: string): string {
  if (!side) return '-'
  return WHISPER_SIDE_LABELS[side] ?? side
}

const QUEUE_STRATEGY_LABELS: Record<string, string> = {
  longest_idle_agent: '最长空闲优先',
  round_robin: '轮询',
}

export function queueStrategyLabel(strategy?: string): string {
  if (!strategy) return '-'
  return QUEUE_STRATEGY_LABELS[strategy] ?? strategy
}

export function deviceStateLabel(state?: string): string {
  switch (state) {
    case 'idle':
      return '空闲'
    case 'reserved':
      return '预留'
    case 'ringing':
      return '振铃'
    case 'talking':
      return '通话中'
    case 'held':
      return '保持中'
    default:
      return state || '-'
  }
}

const CDR_STATE_LABELS: Record<string, string> = {
  initiated: '发起中',
  ringing: '振铃',
  answered: '已应答',
  bridged: '已桥接',
  ending: '结束中',
  ended: '已结束',
  interrupted: '已中断',
}

const CDR_STATE_TAGS: Record<string, TagType> = {
  initiated: 'info',
  ringing: 'warning',
  answered: 'primary',
  bridged: 'success',
  ending: 'warning',
  ended: 'info',
  interrupted: 'danger',
}

export function cdrStateLabel(state?: string): string {
  if (!state) return '-'
  return CDR_STATE_LABELS[state] ?? CALL_STATE_LABELS[state] ?? state
}

export function cdrStateTagType(state?: string): TagType {
  if (!state) return 'info'
  return CDR_STATE_TAGS[state] ?? CALL_STATE_TAGS[state] ?? 'info'
}

const QUEUE_RESULT_LABELS: Record<string, string> = {
  in_progress: '排队中',
  answered: '已接听',
  abandoned: '已放弃',
  timeout: '等待超时',
  overflow: '队列溢出',
  canceled: '已取消',
  unavailable: '队列不可用',
  node_restart: '节点重启',
  error: '错误',
  interrupted: '已中断',
}

const QUEUE_RESULT_TAGS: Record<string, TagType> = {
  in_progress: 'warning',
  answered: 'success',
  abandoned: 'danger',
  timeout: 'warning',
  overflow: 'warning',
  canceled: 'info',
  unavailable: 'danger',
  node_restart: 'danger',
  error: 'danger',
  interrupted: 'info',
}

export function queueResultLabel(result?: string): string {
  if (!result) return '-'
  return QUEUE_RESULT_LABELS[result] ?? result
}

export function queueResultTagType(result?: string): TagType {
  if (!result) return 'info'
  return QUEUE_RESULT_TAGS[result] ?? 'info'
}

const FLOW_RUN_STATUS_LABELS: Record<string, string> = {
  running: '运行中',
  waiting: '等待中',
  handed_off: '已转交',
  completed: '已完成',
  fallback_failed: 'fallback 失败',
  no_route: '无路由',
  max_steps: '超过最大步数',
  canceled: '已取消',
  interrupted: '已中断',
}

const FLOW_RUN_STATUS_TAGS: Record<string, TagType> = {
  running: 'warning',
  waiting: 'warning',
  handed_off: 'primary',
  completed: 'success',
  fallback_failed: 'danger',
  no_route: 'danger',
  max_steps: 'danger',
  canceled: 'info',
  interrupted: 'danger',
}

export function flowRunStatusLabel(status?: string): string {
  if (!status) return '-'
  return FLOW_RUN_STATUS_LABELS[status] ?? status
}

export function flowRunStatusTagType(status?: string): TagType {
  if (!status) return 'info'
  return FLOW_RUN_STATUS_TAGS[status] ?? 'info'
}

const TRUNK_MODE_LABELS: Record<string, string> = {
  peer: 'IP 白名单',
  register: 'FS 注册到线路',
  remote_register: '外部网关注册到 FS',
}

export function trunkModeLabel(mode?: string): string {
  if (!mode) return '-'
  return TRUNK_MODE_LABELS[mode] ?? mode
}

const FLOW_RESULT_LABELS: Record<string, string> = {
  '@success': '成功',
  '@error': '错误',
  '@timeout': '超时',
  '@overflow': '溢出',
  '@hangup': '挂机',
  '@canceled': '取消',
}

export function flowResultLabel(result?: string): string {
  if (!result) return '-'
  return FLOW_RESULT_LABELS[result] ?? result
}
