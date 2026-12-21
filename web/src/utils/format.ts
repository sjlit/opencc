import dayjs from 'dayjs'

export function formatDateTime(value?: string | null): string {
  if (!value) return '-'
  const parsed = dayjs(value)
  if (!parsed.isValid() || parsed.year() <= 1) return '-'
  return parsed.format('YYYY-MM-DD HH:mm:ss')
}

export function formatTime(value?: string | null): string {
  if (!value) return '-'
  const parsed = dayjs(value)
  if (!parsed.isValid() || parsed.year() <= 1) return '-'
  return parsed.format('HH:mm:ss')
}

/** Formats a duration in seconds as a compact Chinese/clock string. */
export function formatDuration(totalSeconds?: number | null): string {
  if (totalSeconds == null || !Number.isFinite(totalSeconds)) return '-'
  const seconds = Math.max(0, Math.floor(totalSeconds))
  if (seconds < 60) return `${seconds}秒`
  const hours = Math.floor(seconds / 3600)
  const minutes = Math.floor((seconds % 3600) / 60)
  const rest = seconds % 60
  if (hours > 0) {
    return `${hours}小时${String(minutes).padStart(2, '0')}分${String(rest).padStart(2, '0')}秒`
  }
  return `${minutes}分${String(rest).padStart(2, '0')}秒`
}

export function formatSecondsClock(totalSeconds?: number | null): string {
  if (totalSeconds == null || !Number.isFinite(totalSeconds)) return '-'
  const seconds = Math.max(0, Math.floor(totalSeconds))
  const hours = Math.floor(seconds / 3600)
  const minutes = Math.floor((seconds % 3600) / 60)
  const rest = seconds % 60
  if (hours > 0) {
    return `${hours}:${String(minutes).padStart(2, '0')}:${String(rest).padStart(2, '0')}`
  }
  return `${String(minutes).padStart(2, '0')}:${String(rest).padStart(2, '0')}`
}

/** Seconds elapsed since an RFC3339 timestamp, never negative. */
export function secondsSince(value?: string | null, now = Date.now()): number {
  if (!value) return 0
  const parsed = dayjs(value)
  if (!parsed.isValid() || parsed.year() <= 1) return 0
  return Math.max(0, Math.floor((now - parsed.valueOf()) / 1000))
}

/** Remaining seconds before a deadline; 0 once the deadline has passed. */
export function secondsUntil(value?: string | null, now = Date.now()): number {
  if (!value) return 0
  const parsed = dayjs(value)
  if (!parsed.isValid() || parsed.year() <= 1) return 0
  return Math.max(0, Math.ceil((parsed.valueOf() - now) / 1000))
}

export function formatUptime(totalSeconds: number): string {
  if (!Number.isFinite(totalSeconds) || totalSeconds < 0) return '-'
  const seconds = Math.floor(totalSeconds)
  const days = Math.floor(seconds / 86400)
  const hours = Math.floor((seconds % 86400) / 3600)
  const minutes = Math.floor((seconds % 3600) / 60)
  const rest = seconds % 60
  const parts: string[] = []
  if (days > 0) parts.push(`${days}天`)
  if (days > 0 || hours > 0) parts.push(`${hours}小时`)
  if (days > 0 || hours > 0 || minutes > 0) parts.push(`${minutes}分钟`)
  parts.push(`${rest}秒`)
  return parts.join(' ')
}

const ROLE_LABELS: Record<string, string> = {
  admin: '管理员',
  supervisor: '主管',
  agent: '坐席',
}

export function roleLabel(role?: string): string {
  if (!role) return '-'
  return ROLE_LABELS[role] ?? role
}

export function formatDurationMs(ms?: number | null): string {
  if (ms == null || !Number.isFinite(ms)) return '-'
  const value = Math.max(0, Math.round(ms))
  if (value < 1000) return `${value}ms`
  return formatDuration(Math.floor(value / 1000))
}

export function formatSize(bytes?: number | null): string {
  if (bytes == null || !Number.isFinite(bytes) || bytes < 0) return '-'
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
  return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`
}
