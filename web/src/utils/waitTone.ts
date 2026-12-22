import type { StatusTone } from '@/utils/status'

export type WaitTone = 'neutral' | 'warn' | 'danger'

/** 等待紧迫度：无配额为 neutral；<50% neutral，50%–80% warn，≥80% danger。 */
export function getWaitTone(elapsedSeconds: number, maxWaitSeconds: number): WaitTone {
  if (!maxWaitSeconds || maxWaitSeconds <= 0) return 'neutral'
  if (!Number.isFinite(elapsedSeconds) || elapsedSeconds < 0) return 'neutral'
  const ratio = elapsedSeconds / maxWaitSeconds
  if (ratio >= 0.8) return 'danger'
  if (ratio >= 0.5) return 'warn'
  return 'neutral'
}

export function waitToneToStatus(tone: WaitTone): StatusTone {
  if (tone === 'danger') return 'danger'
  if (tone === 'warn') return 'warning'
  return 'info'
}

export function waitRatio(elapsedSeconds: number, maxWaitSeconds: number): number {
  if (!maxWaitSeconds || maxWaitSeconds <= 0) return 0
  if (!Number.isFinite(elapsedSeconds) || elapsedSeconds < 0) return 0
  return Math.min(1, elapsedSeconds / maxWaitSeconds)
}
