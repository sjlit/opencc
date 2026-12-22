<script setup lang="ts">
import { onActivated, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import * as echarts from 'echarts/core'
import { BarChart, LineChart } from 'echarts/charts'
import {
  GridComponent,
  LegendComponent,
  TooltipComponent,
} from 'echarts/components'
import { CanvasRenderer } from 'echarts/renderers'

import { useThemeStore } from '@/stores/theme'
import { chartThemeOption } from '@/utils/chartTheme'

echarts.use([BarChart, LineChart, GridComponent, LegendComponent, TooltipComponent, CanvasRenderer])
echarts.registerTheme('opencc-light', chartThemeOption('light'))
echarts.registerTheme('opencc-dark', chartThemeOption('dark'))

const theme = useThemeStore()

const props = withDefaults(
  defineProps<{
    option: Record<string, unknown>
    height?: number
  }>(),
  { height: 280 },
)

const container = ref<HTMLDivElement | null>(null)
let chart: echarts.ECharts | null = null
let observer: ResizeObserver | null = null

function render(): void {
  if (!chart || !props.option) return
  chart.setOption(props.option as never, true)
}

function handleResize(): void {
  chart?.resize()
}

function initChart(): void {
  const el = container.value
  if (!el) return
  chart?.dispose()
  chart = echarts.init(el, theme.resolved === 'dark' ? 'opencc-dark' : 'opencc-light')
  render()
}

onMounted(() => {
  initChart()
  const el = container.value
  if (typeof ResizeObserver !== 'undefined') {
    observer = new ResizeObserver(handleResize)
    if (el) observer.observe(el)
  } else {
    window.addEventListener('resize', handleResize)
  }
})

// KeepAlive 切回时容器刚重新挂载，尺寸可能与离页前不同，强制重排。
onActivated(() => {
  chart?.resize()
})

watch(
  () => props.option,
  () => render(),
  { deep: true },
)

watch(
  () => theme.resolved,
  () => initChart(),
)

onBeforeUnmount(() => {
  observer?.disconnect()
  observer = null
  window.removeEventListener('resize', handleResize)
  chart?.dispose()
  chart = null
})
</script>

<template>
  <div ref="container" class="report-chart" :style="{ height: `${height}px` }" />
</template>

<style scoped>
.report-chart {
  width: 100%;
  min-height: 160px;
}
</style>
