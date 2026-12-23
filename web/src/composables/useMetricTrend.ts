import { ref, watch, type Ref } from 'vue'

export interface MetricTrendPoint {
  tick: number
  waiting: number
  activeCalls: number
  available: number
}

export interface MetricTrendSample {
  waiting: number
  activeCalls: number
  available: number
}

/**
 * 前端环形缓冲：随 now 时钟（通常 useNow 的 1s 心跳）采样大盘指标，
 * 保留最近 maxPoints 个点供 Sparkline / 趋势图使用。页面停用时 now 停止心跳，
 * 采样随之暂停；缓冲仅内存态，刷新后重新积累。
 */
export function useMetricTrend(sample: () => MetricTrendSample, now: Ref<number>, maxPoints = 60) {
  const points = ref<MetricTrendPoint[]>([])
  let seq = 0

  function push(): void {
    seq += 1
    points.value = [...points.value, { tick: seq, ...sample() }].slice(-maxPoints)
  }

  push()
  watch(now, push)
  return points
}
