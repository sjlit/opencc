<script setup lang="ts">
import { computed } from 'vue'

const props = withDefaults(
  defineProps<{
    data: number[]
    height?: number
  }>(),
  { height: 36 },
)

const points = computed(() => {
  const data = props.data.length > 0 ? props.data : [0]
  const max = Math.max(...data, 1)
  const min = Math.min(...data, 0)
  const range = max - min || 1
  const stepX = data.length > 1 ? 100 / (data.length - 1) : 100
  return data.map((value, index) => ({
    x: +(index * stepX).toFixed(2),
    y: +(30 - ((value - min) / range) * 26).toFixed(2),
  }))
})

const linePath = computed(() =>
  points.value.map((point, index) => `${index === 0 ? 'M' : 'L'}${point.x},${point.y}`).join(' '),
)
const areaPath = computed(() =>
  points.value.length > 0 ? `${linePath.value} L100,32 L0,32 Z` : '',
)
</script>

<template>
  <svg
    class="sparkline"
    viewBox="0 0 100 32"
    preserveAspectRatio="none"
    :style="{ height: `${height}px` }"
    aria-hidden="true"
  >
    <path :d="areaPath" class="sparkline__area" />
    <path :d="linePath" class="sparkline__line" fill="none" />
  </svg>
</template>

<style scoped>
.sparkline {
  width: 100%;
  display: block;
  color: var(--oc-primary);
}
.sparkline__line {
  stroke: currentColor;
  stroke-width: 2;
  stroke-linejoin: round;
  stroke-linecap: round;
  vector-effect: non-scaling-stroke;
}
.sparkline__area {
  fill: currentColor;
  opacity: 0.14;
}
.tone-success { color: var(--oc-success); }
.tone-warning { color: var(--oc-warning); }
.tone-danger { color: var(--oc-danger); }
.tone-primary { color: var(--oc-primary); }
.tone-violet { color: var(--oc-status-wrapup); }
.tone-muted { color: var(--oc-text-3); }
</style>
