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
