import { describe, expect, it } from 'vitest'

import type { QueryPolicy } from '@/apis/types'
import { setSystemTimezone } from './systemTime'
import {
  buildShortcuts,
  disabledDate,
  formatSpanSeconds,
  resolveDefaultWindow,
  resolvePreset,
  toRFC3339,
  validateWindow,
} from './timeRange'

const cdrPolicy: QueryPolicy = {
  default_preset: 'last24h',
  default_span_seconds: 24 * 3600,
  max_span_seconds: 31 * 24 * 3600,
  max_lookback_seconds: 180 * 24 * 3600,
  presets: ['today', 'last24h', 'last7d', 'last30d'],
}

const auditPolicy: QueryPolicy = {
  default_preset: 'last7d',
  default_span_seconds: 7 * 24 * 3600,
  max_span_seconds: 30 * 24 * 3600,
  max_lookback_seconds: 90 * 24 * 3600,
  presets: ['last24h', 'last7d', 'last30d'],
}

function isoSeconds(date: Date): string {
  const pad = (n: number) => String(n).padStart(2, '0')
  const off = -date.getTimezoneOffset()
  const sign = off >= 0 ? '+' : '-'
  const abs = Math.abs(off)
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}${sign}${pad(Math.floor(abs / 60))}:${pad(abs % 60)}`
}

describe('timeRange', () => {
  setSystemTimezone('Asia/Shanghai')
  const now = new Date(2026, 11, 21, 15, 30, 45, 123)

  it('resolves presets relative to local day and now', () => {
    const today = resolvePreset('today', now)
    expect(today.from).toBe(isoSeconds(new Date(2026, 11, 21, 0, 0, 0, 0)))
    expect(today.to).toBe(isoSeconds(now))

    const last24h = resolvePreset('last24h', now)
    expect(new Date(last24h.to).getTime() - new Date(last24h.from).getTime()).toBe(
      24 * 3600 * 1000,
    )

    const last7d = resolvePreset('last7d', now)
    expect(new Date(last7d.to).getTime() - new Date(last7d.from).getTime()).toBe(
      7 * 24 * 3600 * 1000,
    )

    const yesterday = resolvePreset('yesterday', now)
    expect(yesterday.from).toBe(isoSeconds(new Date(2026, 11, 20, 0, 0, 0, 0)))
    expect(yesterday.to).toBe(isoSeconds(new Date(2026, 11, 21, 0, 0, 0, 0)))
  })

  it('resolves the default window from the policy', () => {
    const value = resolveDefaultWindow(cdrPolicy, now)
    expect(value).toEqual(resolvePreset('last24h', now))
    expect(toRFC3339(now)).toBe(isoSeconds(now))
  })

  it('validates span, lookback and ordering', () => {
    const valid = { from: toRFC3339(now.getTime() - 3600_000), to: toRFC3339(now) }
    expect(validateWindow(cdrPolicy, valid, now)).toEqual({ ok: true })

    const tooLarge = {
      from: toRFC3339(now.getTime() - 40 * 86400_000),
      to: toRFC3339(now),
    }
    expect(validateWindow(cdrPolicy, tooLarge, now)).toMatchObject({ ok: false })

    const tooOld = {
      from: toRFC3339(now.getTime() - 200 * 86400_000),
      to: toRFC3339(now.getTime() - 199 * 86400_000),
    }
    expect(validateWindow(cdrPolicy, tooOld, now)).toMatchObject({ ok: false })

    const reversed = { from: valid.to, to: valid.from }
    expect(validateWindow(cdrPolicy, reversed, now)).toMatchObject({ ok: false })

    const future = {
      from: toRFC3339(now.getTime() + 3600_000),
      to: toRFC3339(now.getTime() + 7200_000),
    }
    expect(validateWindow(cdrPolicy, future, now)).toMatchObject({ ok: false })
  })

  it('builds shortcuts filtered by the policy', () => {
    const shortcuts = buildShortcuts(cdrPolicy, now)
    expect(shortcuts.map((item) => item.text)).toEqual([
      '今天',
      '最近 24 小时',
      '最近 7 天',
      '最近 30 天',
    ])
    const [from, to] = shortcuts[1].value()
    expect(to.getTime() - from.getTime()).toBe(24 * 3600 * 1000)

    const auditShortcuts = buildShortcuts(auditPolicy, now)
    expect(auditShortcuts.map((item) => item.text)).toEqual(['最近 24 小时', '最近 7 天', '最近 30 天'])
  })

  it('disables dates outside the lookback and future dates', () => {
    const disabled = disabledDate(cdrPolicy, now)
    expect(disabled(new Date(2026, 11, 21))).toBe(false)
    expect(disabled(new Date(2026, 11, 22))).toBe(true)
    expect(disabled(new Date(2026, 0, 1))).toBe(true)
  })

  it('formats span seconds', () => {
    expect(formatSpanSeconds(31 * 86400)).toBe('31 天')
    expect(formatSpanSeconds(3600)).toBe('1 小时')
  })
})
