import dayjs from 'dayjs'

export function formatDateTime(value?: string | null): string {
  if (!value) return '-'
  const parsed = dayjs(value)
  return parsed.isValid() ? parsed.format('YYYY-MM-DD HH:mm:ss') : '-'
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
