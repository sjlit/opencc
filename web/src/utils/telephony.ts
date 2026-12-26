import type { AgentState } from '@/apis/types'
import {
  agentStatusDef,
  callStatusDef,
  cdrStatusDef,
  deviceStatusDef,
  flowRunStatusDef,
  legStatusDef,
  monitorStatusDef,
  queueResultDef,
  type StatusTone,
} from '@/utils/status'

export type TagType = 'primary' | 'success' | 'info' | 'warning' | 'danger'
export type { StatusTone }

function toneToTagType(tone: StatusTone): TagType {
  switch (tone) {
    case 'available':
    case 'success':
      return 'success'
    case 'busy':
    case 'primary':
    case 'wrapup':
      return 'primary'
    case 'ringing':
    case 'paused':
    case 'warning':
      return 'warning'
    case 'danger':
      return 'danger'
    default:
      return 'info'
  }
}

export function acdStateLabel(state?: string): string {
  return agentStatusDef(state).label
}
export function acdStateTagType(state?: string): TagType {
  return toneToTagType(agentStatusDef(state).tone)
}
export function acdStateTone(state?: string): StatusTone {
  return agentStatusDef(state).tone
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

export function callStateLabel(state?: string): string {
  return callStatusDef(state).label
}
export function callStateTagType(state?: string): TagType {
  return toneToTagType(callStatusDef(state).tone)
}
export function callStateTone(state?: string): StatusTone {
  return callStatusDef(state).tone
}

export function legStateLabel(state?: string): string {
  return legStatusDef(state).label
}
export function legStateTagType(state?: string): TagType {
  return toneToTagType(legStatusDef(state).tone)
}
export function legStateTone(state?: string): StatusTone {
  return legStatusDef(state).tone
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

export function monitorStateLabel(state?: string): string {
  return monitorStatusDef(state).label
}
export function monitorStateTagType(state?: string): TagType {
  return toneToTagType(monitorStatusDef(state).tone)
}
export function monitorStateTone(state?: string): StatusTone {
  return monitorStatusDef(state).tone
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
  fewest_calls: '最少接听优先',
  least_talk_time: '最短累计通话优先',
  random: '随机分配',
}

export function queueStrategyLabel(strategy?: string): string {
  if (!strategy) return '-'
  return QUEUE_STRATEGY_LABELS[strategy] ?? strategy
}

export function deviceStateLabel(state?: string): string {
  return deviceStatusDef(state).label
}

export function cdrStateLabel(state?: string): string {
  return cdrStatusDef(state).label
}
export function cdrStateTagType(state?: string): TagType {
  return toneToTagType(cdrStatusDef(state).tone)
}
export function cdrStateTone(state?: string): StatusTone {
  return cdrStatusDef(state).tone
}

export function queueResultLabel(result?: string): string {
  return queueResultDef(result).label
}
export function queueResultTagType(result?: string): TagType {
  return toneToTagType(queueResultDef(result).tone)
}
export function queueResultTone(result?: string): StatusTone {
  return queueResultDef(result).tone
}

export function flowRunStatusLabel(status?: string): string {
  return flowRunStatusDef(status).label
}
export function flowRunStatusTagType(status?: string): TagType {
  return toneToTagType(flowRunStatusDef(status).tone)
}
export function flowRunStatusTone(status?: string): StatusTone {
  return flowRunStatusDef(status).tone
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
