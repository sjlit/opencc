import { beforeEach, describe, expect, it } from 'vitest'

import { THEME_STORAGE_KEY, isThemeMode, readStoredThemeMode, resolveTheme } from '@/utils/theme'
import { getWaitTone, waitRatio } from '@/utils/waitTone'
import { agentStatusDef, queueResultDef, statusDef } from '@/utils/status'

describe('theme resolution', () => {
  beforeEach(() => {
    localStorage.clear()
  })

  it('defaults to system when nothing stored', () => {
    expect(readStoredThemeMode()).toBe('system')
  })

  it('reads a stored explicit mode', () => {
    localStorage.setItem(THEME_STORAGE_KEY, 'dark')
    expect(readStoredThemeMode()).toBe('dark')
    expect(isThemeMode('light')).toBe(true)
    expect(isThemeMode('sepia')).toBe(false)
  })

  it('ignores invalid stored values', () => {
    localStorage.setItem(THEME_STORAGE_KEY, 'sepia')
    expect(readStoredThemeMode()).toBe('system')
  })

  it('resolves explicit modes regardless of system preference', () => {
    expect(resolveTheme('light', true)).toBe('light')
    expect(resolveTheme('dark', false)).toBe('dark')
  })

  it('follows the system preference in system mode', () => {
    expect(resolveTheme('system', true)).toBe('dark')
    expect(resolveTheme('system', false)).toBe('light')
  })
})

describe('wait tone thresholds', () => {
  it('is neutral below half of the quota', () => {
    expect(getWaitTone(10, 100)).toBe('neutral')
    expect(getWaitTone(0, 0)).toBe('neutral')
    expect(getWaitTone(50, 0)).toBe('neutral')
  })

  it('warns at 50% and escalates to danger at 80%', () => {
    expect(getWaitTone(50, 100)).toBe('warn')
    expect(getWaitTone(79, 100)).toBe('warn')
    expect(getWaitTone(80, 100)).toBe('danger')
    expect(getWaitTone(200, 100)).toBe('danger')
  })

  it('clamps the ratio to [0, 1]', () => {
    expect(waitRatio(25, 100)).toBeCloseTo(0.25)
    expect(waitRatio(500, 100)).toBe(1)
    expect(waitRatio(-5, 100)).toBe(0)
    expect(waitRatio(10, 0)).toBe(0)
  })
})

describe('status registry', () => {
  it('maps agent states to distinct tones', () => {
    expect(agentStatusDef('available')).toEqual({ label: '可用', tone: 'available' })
    expect(agentStatusDef('wrap_up').tone).toBe('wrapup')
    expect(agentStatusDef('logged_out').tone).toBe('offline')
  })

  it('falls back for unknown and missing values', () => {
    expect(queueResultDef('timeout').tone).toBe('danger')
    expect(statusDef({ a: { label: 'A', tone: 'info' } }, 'missing')).toEqual({
      label: 'missing',
      tone: 'info',
    })
    expect(statusDef({}, undefined)).toEqual({ label: '-', tone: 'info' })
  })
})
