import { describe, expect, it } from 'vitest'

import { formatDateTime, formatDurationMs, formatUptime, roleLabel } from './format'

describe('format helpers', () => {
  it('formats uptime in days, hours, minutes and seconds', () => {
    expect(formatUptime(0)).toBe('0秒')
    expect(formatUptime(59)).toBe('59秒')
    expect(formatUptime(61)).toBe('1分钟 1秒')
    expect(formatUptime(3661)).toBe('1小时 1分钟 1秒')
    expect(formatUptime(90061)).toBe('1天 1小时 1分钟 1秒')
  })

  it('handles invalid uptime input', () => {
    expect(formatUptime(-1)).toBe('-')
    expect(formatUptime(Number.NaN)).toBe('-')
  })

  it('formats dates and labels roles', () => {
    expect(formatDateTime()).toBe('-')
    expect(formatDateTime('not-a-date')).toBe('-')
    expect(formatDateTime('2026-12-21T10:00:00+08:00')).toBe('2026-12-21 10:00:00')
    expect(roleLabel('admin')).toBe('管理员')
    expect(roleLabel('supervisor')).toBe('主管')
    expect(roleLabel('agent')).toBe('坐席')
    expect(roleLabel('custom')).toBe('custom')
    expect(roleLabel()).toBe('-')
  })

  it('formats durations in milliseconds', () => {
    expect(formatDurationMs(undefined)).toBe('-')
    expect(formatDurationMs(250)).toBe('250ms')
    expect(formatDurationMs(1500)).toBe('1秒')
    expect(formatDurationMs(65000)).toBe('1分05秒')
  })
})
