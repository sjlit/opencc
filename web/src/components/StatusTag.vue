<script setup lang="ts">
import type { StatusTone } from '@/utils/status'

withDefaults(
  defineProps<{
    tone: StatusTone
    label: string
    dot?: boolean
    pulse?: boolean
  }>(),
  { dot: true, pulse: false },
)
</script>

<template>
  <span class="status-tag" :class="`status-tag--${tone}`">
    <span v-if="dot" class="status-tag__dot" :class="{ 'is-pulse': pulse }" aria-hidden="true" />
    <span>{{ label }}</span>
  </span>
</template>

<style scoped>
.status-tag {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 24px;
  padding: 0 8px;
  border-radius: var(--oc-radius-sm);
  font-size: var(--oc-fs-xs);
  font-weight: 500;
  line-height: 1;
  white-space: nowrap;
}

.status-tag__dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
  flex-shrink: 0;
}

.status-tag__dot.is-pulse {
  animation: status-pulse 1.6s ease-in-out infinite;
}

@keyframes status-pulse {
  0%,
  100% {
    opacity: 1;
  }
  50% {
    opacity: 0.35;
  }
}

.status-tag--available,
.status-tag--success {
  color: var(--oc-success-text);
  background: var(--oc-success-soft);
}
.status-tag--busy,
.status-tag--primary {
  color: var(--oc-primary-text);
  background: var(--oc-primary-soft);
}
.status-tag--warning,
.status-tag--paused,
.status-tag--ringing {
  color: var(--oc-warning-text);
  background: var(--oc-warning-soft);
}
.status-tag--danger {
  color: var(--oc-danger-text);
  background: var(--oc-danger-soft);
}
.status-tag--wrapup {
  color: var(--oc-status-wrapup);
  background: color-mix(in srgb, var(--oc-status-wrapup) 14%, var(--oc-surface));
}
.status-tag--info,
.status-tag--offline {
  color: var(--oc-info-text);
  background: var(--oc-info-soft);
}

@media (prefers-reduced-motion: reduce) {
  .status-tag__dot.is-pulse {
    animation: none;
  }
}
</style>
