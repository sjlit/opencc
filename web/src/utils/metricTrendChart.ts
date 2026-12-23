import type { MetricTrendPoint } from '@/composables/useMetricTrend'
import type { ChartPalette } from '@/utils/chartTheme'

/** 排队等待 / 活跃通话 / 可用坐席实时趋势图（最近 N 秒采样点）。 */
export function buildTrendOption(p: ChartPalette, trend: MetricTrendPoint[]): Record<string, unknown> {
  return {
    tooltip: { trigger: 'axis' },
    legend: { data: ['排队等待', '活跃通话', '可用坐席'] },
    grid: { left: 36, right: 16, top: 36, bottom: 28 },
    xAxis: {
      type: 'category',
      boundaryGap: false,
      data: trend.map((point) => `T+${point.tick}s`),
      axisLabel: { show: false },
    },
    yAxis: { type: 'value', minInterval: 1 },
    series: [
      {
        name: '排队等待',
        type: 'line',
        smooth: true,
        symbol: 'none',
        data: trend.map((point) => point.waiting),
        itemStyle: { color: p.warning },
        lineStyle: { width: 2 },
        areaStyle: { opacity: 0.16 },
      },
      {
        name: '活跃通话',
        type: 'line',
        smooth: true,
        symbol: 'none',
        data: trend.map((point) => point.activeCalls),
        itemStyle: { color: p.primary },
        lineStyle: { width: 2 },
        areaStyle: { opacity: 0.12 },
      },
      {
        name: '可用坐席',
        type: 'line',
        smooth: true,
        symbol: 'none',
        data: trend.map((point) => point.available),
        itemStyle: { color: p.success },
        lineStyle: { width: 2, type: 'dashed' },
      },
    ],
  }
}
