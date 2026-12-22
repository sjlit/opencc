import dayjs from 'dayjs'

import type { QueryPolicy } from '@/apis/types'

export type TimeRangePreset = 'today' | 'yesterday' | 'last24h' | 'last7d' | 'last30d'

export interface TimeWindowValue {
  from: string
  to: string
}

export type TimeRangeValidation = { ok: true } | { ok: false; error: string }

export interface TimeRangeShortcut {
  text: string
  value: () => [Date, Date]
}

export const TIME_RANGE_PRESET_LABELS: Record<TimeRangePreset, string> = {
  today: '今天',
  yesterday: '昨天',
  last24h: '最近 24 小时',
  last7d: '最近 7 天',
  last30d: '最近 30 天',
}

const TIME_RANGE_PRESETS = Object.keys(TIME_RANGE_PRESET_LABELS) as TimeRangePreset[]

export function isTimeRangePreset(value: string): value is TimeRangePreset {
  return (TIME_RANGE_PRESETS as string[]).includes(value)
}

export function toRFC3339(value: Date | string | number): string {
  const parsed = new Date(value)
  if (Number.isNaN(parsed.getTime())) return ''
  return parsed.toISOString().replace(/\.\d{3}Z$/, 'Z')
}

function presetDates(preset: TimeRangePreset, now: Date): [Date, Date] {
  const current = dayjs(now)
  switch (preset) {
    case 'today':
      return [current.startOf('day').toDate(), now]
    case 'yesterday':
      return [current.subtract(1, 'day').startOf('day').toDate(), current.startOf('day').toDate()]
    case 'last24h':
      return [current.subtract(24, 'hour').toDate(), now]
    case 'last7d':
      return [current.subtract(7, 'day').toDate(), now]
    case 'last30d':
      return [current.subtract(30, 'day').toDate(), now]
    default:
      return [now, now]
  }
}

export function resolvePreset(preset: TimeRangePreset, now: Date = new Date()): TimeWindowValue {
  const [from, to] = presetDates(preset, now)
  return { from: toRFC3339(from), to: toRFC3339(to) }
}

export function resolveDefaultWindow(policy: QueryPolicy, now: Date = new Date()): TimeWindowValue {
  if (isTimeRangePreset(policy.default_preset)) {
    return resolvePreset(policy.default_preset, now)
  }
  return {
    from: toRFC3339(new Date(now.getTime() - policy.default_span_seconds * 1000)),
    to: toRFC3339(now),
  }
}

export function formatSpanSeconds(seconds: number): string {
  if (seconds <= 0) return '-'
  if (seconds % 86400 === 0) return `${seconds / 86400} 天`
  if (seconds % 3600 === 0) return `${seconds / 3600} 小时`
  if (seconds % 60 === 0) return `${seconds / 60} 分钟`
  return `${seconds} 秒`
}

function presetFitsPolicy(policy: QueryPolicy, preset: TimeRangePreset, now: Date): boolean {
  const [from, to] = presetDates(preset, now)
  const fromMs = from.getTime()
  const toMs = to.getTime()
  if (toMs <= fromMs) return false
  if (policy.max_span_seconds > 0 && toMs - fromMs > policy.max_span_seconds * 1000) return false
  if (
    policy.max_lookback_seconds > 0 &&
    fromMs < now.getTime() - policy.max_lookback_seconds * 1000
  ) {
    return false
  }
  return true
}

export function buildShortcuts(policy: QueryPolicy, now: Date = new Date()): TimeRangeShortcut[] {
  return policy.presets
    .filter(isTimeRangePreset)
    .filter((preset) => presetFitsPolicy(policy, preset, now))
    .map((preset) => ({
      text: TIME_RANGE_PRESET_LABELS[preset],
      value: () => presetDates(preset, new Date()),
    }))
}

export function validateWindow(
  policy: QueryPolicy,
  value: TimeWindowValue,
  now: Date = new Date(),
): TimeRangeValidation {
  const from = new Date(value.from)
  const to = new Date(value.to)
  if (Number.isNaN(from.getTime()) || Number.isNaN(to.getTime())) {
    return { ok: false, error: '时间范围不合法' }
  }
  const fromMs = from.getTime()
  const toMs = to.getTime()
  if (fromMs >= toMs) {
    return { ok: false, error: '开始时间必须早于结束时间' }
  }
  if (fromMs > now.getTime()) {
    return { ok: false, error: '开始时间不能晚于当前时间' }
  }
  if (policy.max_span_seconds > 0 && toMs - fromMs > policy.max_span_seconds * 1000) {
    return {
      ok: false,
      error: `查询范围不能超过 ${formatSpanSeconds(policy.max_span_seconds)}`,
    }
  }
  if (
    policy.max_lookback_seconds > 0 &&
    fromMs < now.getTime() - policy.max_lookback_seconds * 1000
  ) {
    return {
      ok: false,
      error: `最早只能查询 ${formatSpanSeconds(policy.max_lookback_seconds)}前的数据`,
    }
  }
  return { ok: true }
}

export function disabledDate(policy: QueryPolicy, now: Date = new Date()) {
  const today = dayjs(now).startOf('day')
  const minDay =
    policy.max_lookback_seconds > 0
      ? dayjs(now.getTime() - policy.max_lookback_seconds * 1000).startOf('day')
      : null
  return (date: Date): boolean => {
    const day = dayjs(date).startOf('day')
    if (day.isAfter(today, 'day')) return true
    if (minDay && day.isBefore(minDay, 'day')) return true
    return false
  }
}
