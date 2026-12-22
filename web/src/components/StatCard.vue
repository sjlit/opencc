<script setup lang="ts">
import type { StatusTone } from '@/utils/status'

withDefaults(
  defineProps<{
    label: string
    value: string | number
    sub?: string
    tone?: StatusTone
    dense?: boolean
  }>(),
  { tone: undefined, dense: false },
)
</script>

<template>
  <el-card shadow="never" class="stat-card" :class="{ 'stat-card--dense': dense }">
    <div class="stat-card__label">{{ label }}</div>
    <div class="stat-card__value" :class="tone ? `stat-card__value--${tone}` : undefined">
      <slot name="value">{{ value }}</slot>
    </div>
    <div v-if="sub || $slots.sub" class="stat-card__sub">
      <slot name="sub">{{ sub }}</slot>
    </div>
  </el-card>
</template>

<style scoped>
.stat-card__label {
  color: var(--oc-text-3);
  font-size: var(--oc-fs-sm);
}
.stat-card__value {
  margin-top: var(--oc-space-2);
  font-size: var(--oc-fs-display);
  font-weight: 600;
  line-height: 1.2;
  color: var(--oc-text-1);
  font-variant-numeric: tabular-nums;
}
.stat-card--dense .stat-card__value {
  font-size: 24px;
}
.stat-card__sub {
  margin-top: 6px;
  color: var(--oc-text-3);
  font-size: var(--oc-fs-xs);
  font-variant-numeric: tabular-nums;
}
.stat-card__value--success,
.stat-card__value--available {
  color: var(--oc-success-text);
}
.stat-card__value--warning,
.stat-card__value--paused,
.stat-card__value--ringing {
  color: var(--oc-warning-text);
}
.stat-card__value--danger {
  color: var(--oc-danger-text);
}
.stat-card__value--primary,
.stat-card__value--busy {
  color: var(--oc-primary-text);
}
.stat-card__value--wrapup {
  color: var(--oc-status-wrapup);
}
</style>
