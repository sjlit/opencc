<script setup lang="ts">
import { computed } from 'vue'

import { getWaitTone, waitRatio } from '@/utils/waitTone'

const props = withDefaults(
  defineProps<{
    elapsedSeconds: number
    maxWaitSeconds: number
    showExceededLabel?: boolean
  }>(),
  { showExceededLabel: false },
)

const ratio = computed(() => waitRatio(props.elapsedSeconds, props.maxWaitSeconds))
const tone = computed(() => getWaitTone(props.elapsedSeconds, props.maxWaitSeconds))
const exceeded = computed(
  () => props.maxWaitSeconds > 0 && props.elapsedSeconds >= props.maxWaitSeconds,
)
const percent = computed(() => Math.round(ratio.value * 100))
</script>

<template>
  <div class="wait-progress" :class="`wait-progress--${tone}`">
    <div class="wait-progress__track" role="progressbar" :aria-valuenow="percent" aria-valuemin="0" aria-valuemax="100">
      <div class="wait-progress__bar" :style="{ width: `${percent}%` }" />
    </div>
    <span v-if="showExceededLabel && exceeded" class="wait-progress__label">已超 SLA</span>
  </div>
</template>

<style scoped>
.wait-progress {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 72px;
}
.wait-progress__track {
  flex: 1;
  height: 4px;
  border-radius: 2px;
  background: var(--oc-border);
  overflow: hidden;
}
.wait-progress__bar {
  height: 100%;
  border-radius: 2px;
  background: var(--oc-text-3);
  transition: width 0.3s linear;
}
.wait-progress--warn .wait-progress__bar {
  background: var(--oc-warning);
}
.wait-progress--danger .wait-progress__bar {
  background: var(--oc-danger);
}
.wait-progress__label {
  color: var(--oc-danger-text);
  font-size: var(--oc-fs-xs);
  font-weight: 600;
  white-space: nowrap;
}
</style>
