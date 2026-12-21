import { describe, expect, it } from 'vitest'

import { resolveTimeRange } from './timeRange'

function isoSeconds(date: Date): string {
  return date.toISOString().replace(/\.\d{3}Z$/, 'Z')
}

describe('resolveTimeRange', () => {
  const now = new Date(2026, 11, 21, 15, 30, 45, 123)

  it('returns an empty range for all time', () => {
    expect(resolveTimeRange('all', null, now)).toEqual({})
  })

  it('resolves presets relative to local day and now', () => {
    const today = resolveTimeRange('today', null, now)
    expect(today.from).toBe(isoSeconds(new Date(2026, 11, 21, 0, 0, 0, 0)))
    expect(today.to).toBe(isoSeconds(now))

    const last24h = resolveTimeRange('last24h', null, now)
    expect(new Date(last24h.to as string).getTime() - new Date(last24h.from as string).getTime()).toBe(
      24 * 3600 * 1000,
    )

    const last7d = resolveTimeRange('last7d', null, now)
    expect(new Date(last7d.to as string).getTime() - new Date(last7d.from as string).getTime()).toBe(
      7 * 24 * 3600 * 1000,
    )
  })

  it('accepts custom ranges and rejects invalid ones', () => {
    const from = new Date('2026-12-01T00:00:00Z')
    const to = new Date('2026-12-02T00:00:00Z')
    expect(resolveTimeRange('custom', [from, to], now)).toEqual({
      from: '2026-12-01T00:00:00Z',
      to: '2026-12-02T00:00:00Z',
    })

    expect(resolveTimeRange('custom', null, now).error).toBeTruthy()
    expect(resolveTimeRange('custom', [to, from], now).error).toBeTruthy()
    expect(resolveTimeRange('custom', ['bad', to], now).error).toBeTruthy()
  })
})
