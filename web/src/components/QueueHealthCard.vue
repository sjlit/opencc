<script setup lang="ts">
import { computed } from 'vue'

import { formatDuration } from '@/utils/format'

export interface QueueHealthData {
  name: string
  strategyLabel?: string
  enabled?: boolean
  waiting: number
  longestWaitSeconds: number
  maxWaitSeconds: number
  available: number
  busy: number
  paused: number
  wrapUp: number
  loggedOut: number
  /** 已登录但未就绪（设备未注册等），为 0 时不展示分段。 */
  notReady?: number
  total: number
  answered: number
  abandoned: number
  /** 累计计数口径文案，如「运行时累计」或报表当日口径。 */
  statsLabel?: string
}

const props = defineProps<{ queue: QueueHealthData }>()

const segments = computed(() => {
  const total = Math.max(props.queue.total, 1)
  const raw = [
    { label: '可用', value: props.queue.available, className: 'seg-available' },
    { label: '占用', value: props.queue.busy, className: 'seg-busy' },
    { label: '暂停', value: props.queue.paused, className: 'seg-paused' },
    { label: '话后', value: props.queue.wrapUp, className: 'seg-wrapup' },
    ...(props.queue.notReady ? [{ label: '未就绪', value: props.queue.notReady, className: 'seg-notready' }] : []),
    { label: '未登录', value: props.queue.loggedOut, className: 'seg-offline' },
  ]
  return raw.map((item) => ({ ...item, pct: (item.value / total) * 100 }))
})

const danger = computed(
  () =>
    props.queue.maxWaitSeconds > 0 &&
    props.queue.longestWaitSeconds / props.queue.maxWaitSeconds >= 0.8,
)
</script>

<template>
  <div class="queue-card" :class="{ 'queue-card--danger': danger }">
    <div class="queue-card__head">
      <span class="queue-card__name">{{ queue.name }}</span>
      <span v-if="queue.enabled === false" class="queue-card__badge queue-card__badge--muted">已禁用</span>
      <span v-else-if="danger" class="queue-card__badge">超时风险</span>
      <span v-if="queue.strategyLabel" class="queue-card__strategy">{{ queue.strategyLabel }}</span>
    </div>

    <div class="queue-card__metrics">
      <div>
        <div class="queue-card__metric-label">等待人数</div>
        <div class="queue-card__big num" :class="{ 'is-danger': danger }">{{ queue.waiting }}</div>
      </div>
      <div>
        <div class="queue-card__metric-label">最长等待</div>
        <div class="queue-card__big queue-card__big--small num">
          {{ formatDuration(queue.longestWaitSeconds) }}
        </div>
      </div>
    </div>

    <div class="queue-card__bar" role="img" :aria-label="segments.map((s) => `${s.label} ${s.value}`).join('，')">
      <span
        v-for="segment in segments"
        :key="segment.label"
        class="queue-card__seg"
        :class="segment.className"
        :style="{ width: `${segment.pct}%` }"
      />
    </div>
    <div class="queue-card__legend">
      <span v-for="segment in segments" :key="segment.label" class="queue-card__legend-item">
        <span class="queue-card__dot" :class="segment.className" />
        {{ segment.label }} {{ segment.value }}
      </span>
    </div>
    <div class="queue-card__stats muted">
      {{ queue.statsLabel ?? '运行时累计' }}应答 <span class="num">{{ queue.answered }}</span> · 放弃
      <span class="num">{{ queue.abandoned }}</span>
    </div>
  </div>
</template>

<style scoped>
.queue-card {
  height: 100%;
  padding: 14px;
  border-radius: var(--oc-radius-card);
  border: 1px solid var(--oc-border);
  background: var(--oc-surface-2);
  box-sizing: border-box;
}
.queue-card--danger {
  border-color: var(--oc-danger);
  animation: queue-alert-pulse 1.6s ease-in-out infinite;
}
@keyframes queue-alert-pulse {
  0%, 100% { box-shadow: none; }
  50% { box-shadow: 0 0 0 3px var(--oc-danger-soft); }
}
@media (prefers-reduced-motion: reduce) {
  .queue-card--danger { animation: none; }
}
.queue-card__head {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 12px;
}
.queue-card__name {
  font-weight: 600;
  color: var(--oc-text-1);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.queue-card__badge {
  padding: 2px 8px;
  border-radius: 999px;
  font-size: var(--oc-fs-xs);
  font-weight: 600;
  color: var(--oc-danger-text);
  background: var(--oc-danger-soft);
  white-space: nowrap;
}
.queue-card__badge--muted {
  color: var(--oc-info-text);
  background: var(--oc-info-soft);
}
.queue-card__strategy {
  margin-left: auto;
  font-size: var(--oc-fs-xs);
  color: var(--oc-text-3);
  white-space: nowrap;
}
.queue-card__stats {
  margin-top: 8px;
  font-size: var(--oc-fs-xs);
}
.queue-card__stats.muted {
  color: var(--oc-text-3);
}
.queue-card__metrics {
  display: flex;
  gap: 20px;
  flex-wrap: wrap;
}
.queue-card__metric-label {
  font-size: var(--oc-fs-xs);
  color: var(--oc-text-3);
}
.queue-card__big {
  margin-top: 2px;
  font-size: 28px;
  font-weight: 650;
  line-height: 1.2;
  color: var(--oc-text-1);
}
.queue-card__big--small {
  font-size: 17px;
  padding-top: 7px;
}
.queue-card__big.is-danger {
  color: var(--oc-danger-text);
}
.queue-card__bar {
  display: flex;
  height: 8px;
  margin-top: 14px;
  border-radius: 4px;
  overflow: hidden;
  background: var(--oc-border);
}
.queue-card__seg {
  height: 100%;
  transition: width 0.4s ease;
}
.seg-available { background: var(--oc-success); }
.seg-busy { background: var(--oc-primary); }
.seg-paused { background: var(--oc-warning); }
.seg-wrapup { background: var(--oc-status-wrapup); }
.seg-notready { background: var(--oc-border-strong); }
.seg-offline { background: var(--oc-text-3); }
.queue-card__legend {
  display: flex;
  flex-wrap: wrap;
  gap: 6px 12px;
  margin-top: 8px;
  font-size: var(--oc-fs-xs);
  color: var(--oc-text-2);
}
.queue-card__legend-item {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}
.queue-card__dot {
  width: 8px;
  height: 8px;
  border-radius: 2px;
}
</style>
