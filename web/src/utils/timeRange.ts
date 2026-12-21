import dayjs from 'dayjs'

export type TimeRangePreset = 'all' | 'today' | 'last24h' | 'last7d' | 'custom'

export interface ResolvedTimeRange {
  from?: string
  to?: string
  error?: string
}

function toRFC3339(value: Date | string | number): string {
  const parsed = new Date(value)
  if (Number.isNaN(parsed.getTime())) return ''
  return parsed.toISOString().replace(/\.\d{3}Z$/, 'Z')
}

/**
 * Converts a UI time range preset into RFC3339 query values.
 * Without an explicit upper bound, the range ends at `now`.
 */
export function resolveTimeRange(
  preset: TimeRangePreset,
  custom?: readonly [Date | string, Date | string] | null,
  now: Date = new Date(),
): ResolvedTimeRange {
  const nowValue = dayjs(now)
  switch (preset) {
    case 'all':
      return {}
    case 'today':
      return {
        from: toRFC3339(nowValue.startOf('day').toDate()),
        to: toRFC3339(now),
      }
    case 'last24h':
      return {
        from: toRFC3339(nowValue.subtract(24, 'hour').toDate()),
        to: toRFC3339(now),
      }
    case 'last7d':
      return {
        from: toRFC3339(nowValue.subtract(7, 'day').toDate()),
        to: toRFC3339(now),
      }
    case 'custom': {
      if (!custom || custom.length !== 2) {
        return { error: '请选择自定义时间范围' }
      }
      const from = toRFC3339(custom[0])
      const to = toRFC3339(custom[1])
      if (!from || !to) {
        return { error: '自定义时间范围不合法' }
      }
      if (new Date(from).getTime() > new Date(to).getTime()) {
        return { error: '开始时间不能晚于结束时间' }
      }
      return { from, to }
    }
    default:
      return {}
  }
}
