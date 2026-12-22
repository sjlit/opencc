import type { ResolvedTheme } from '@/utils/theme'

export interface ChartPalette {
  primary: string
  success: string
  warning: string
  danger: string
  violet: string
  muted: string
  text: string
  textSecondary: string
  border: string
  tooltipBg: string
  tooltipText: string
}

const LIGHT: ChartPalette = {
  primary: '#2563eb',
  success: '#16a34a',
  warning: '#d97706',
  danger: '#dc2626',
  violet: '#7c3aed',
  muted: '#64748b',
  text: '#0f172a',
  textSecondary: '#64748b',
  border: '#e2e8f0',
  tooltipBg: '#ffffff',
  tooltipText: '#0f172a',
}

const DARK: ChartPalette = {
  primary: '#3b82f6',
  success: '#22c55e',
  warning: '#f59e0b',
  danger: '#f87171',
  violet: '#a78bfa',
  muted: '#94a3b8',
  text: '#e6edf3',
  textSecondary: '#8b98a8',
  border: '#26303d',
  tooltipBg: '#1a212c',
  tooltipText: '#e6edf3',
}

export function getChartPalette(resolved: ResolvedTheme): ChartPalette {
  return resolved === 'dark' ? DARK : LIGHT
}

export function chartThemeOption(resolved: ResolvedTheme): Record<string, unknown> {
  const p = getChartPalette(resolved)
  return {
    textStyle: { color: p.text, fontFamily: 'inherit' },
    axisPointer: { lineStyle: { color: p.muted } },
    tooltip: {
      backgroundColor: p.tooltipBg,
      borderColor: p.border,
      textStyle: { color: p.tooltipText },
    },
    legend: { textStyle: { color: p.textSecondary } },
  }
}
