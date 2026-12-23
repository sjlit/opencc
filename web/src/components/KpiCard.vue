<script setup lang="ts">
import { computed } from 'vue'
import { ArrowDown, ArrowUp } from '@element-plus/icons-vue'

import Sparkline from './Sparkline.vue'

export interface KpiMetric {
  label: string
  value: string | number
  tone?: 'success' | 'warning' | 'primary' | 'violet' | 'danger' | 'muted'
}

const props = withDefaults(
  defineProps<{
    label: string
    value: string | number
    unit?: string
    sub?: string
    tone?: 'success' | 'warning' | 'danger' | 'primary' | 'violet' | 'muted'
    spark?: number[]
    /** 与采样窗口首点相比的变化量；为零/未传时不显示角标。 */
    deltaValue?: number
    /** 变化的正负向好坏语义；deltaTone 可直接覆盖着色。 */
    deltaGoodWhen?: 'up' | 'down'
    deltaTone?: 'good' | 'bad' | 'neutral'
    /** 底部构成数据，优先于 spark/sub 展示。 */
    metrics?: KpiMetric[]
    /** 底部占比条百分比（0–100），与 metrics 可并存。 */
    barPct?: number
    alert?: boolean
  }>(),
  {
    tone: 'primary',
    unit: undefined,
    sub: undefined,
    spark: undefined,
    deltaValue: undefined,
    deltaGoodWhen: undefined,
    deltaTone: undefined,
    metrics: undefined,
    barPct: undefined,
    alert: false,
  },
)

const deltaClass = computed(() => {
  if (props.deltaTone) return `kpi__delta--${props.deltaTone}`
  const goodWhenUp = props.deltaGoodWhen !== 'down'
  const rising = (props.deltaValue ?? 0) > 0
  return rising === goodWhenUp ? 'kpi__delta--good' : 'kpi__delta--bad'
})

const showSpark = computed(() => Boolean(props.spark && props.spark.length > 1))
const showFooter = computed(
  () => Boolean(props.metrics?.length) || props.barPct !== undefined || showSpark.value || props.sub,
)
</script>

<template>
  <div class="kpi" :class="[`kpi--${tone}`, { 'kpi--alert': alert }]">
    <div class="kpi__top">
      <span class="kpi__icon"><slot name="icon" /></span>
      <span class="kpi__label">{{ label }}</span>
      <span v-if="alert" class="kpi__badge">告警</span>
      <span v-if="deltaValue" class="kpi__delta num" :class="deltaClass">
        <el-icon><ArrowUp v-if="deltaValue > 0" /><ArrowDown v-else /></el-icon>
        {{ Math.abs(deltaValue) }}
      </span>
    </div>
    <div class="kpi__value-row">
      <span class="kpi__value num">{{ value }}</span>
      <span v-if="unit" class="kpi__unit">{{ unit }}</span>
    </div>
    <div v-if="showFooter" class="kpi__foot">
      <div v-if="barPct !== undefined" class="kpi__bar" role="img" :aria-label="`${label}占比 ${barPct}%`">
        <i :style="{ width: `${Math.max(0, Math.min(100, barPct))}%` }" />
      </div>
      <template v-if="metrics?.length">
        <span v-for="metric in metrics" :key="metric.label" class="kpi__metric">
          <span class="kpi__dot" :class="`kpi__dot--${metric.tone ?? 'muted'}`" />
          {{ metric.label }} <b class="num">{{ metric.value }}</b>
        </span>
      </template>
      <Sparkline v-if="showSpark" :data="spark" :height="26" class="kpi__spark" />
      <span v-else-if="!metrics?.length && barPct === undefined && sub" class="kpi__subtext">
        {{ sub }}
      </span>
    </div>
  </div>
</template>

<style scoped>
.kpi {
  position: relative;
  min-height: 112px;
  padding: 12px 14px;
  border-radius: var(--oc-radius-card);
  background: var(--oc-surface);
  border: 1px solid var(--oc-border);
  box-shadow: var(--oc-shadow-card);
  overflow: hidden;
  display: flex;
  flex-direction: column;
}
.kpi::before {
  content: '';
  position: absolute;
  inset: 0 auto 0 0;
  width: 3px;
  background: currentColor;
}
.kpi--success { color: var(--oc-success-text); }
.kpi--warning { color: var(--oc-warning-text); }
.kpi--danger { color: var(--oc-danger-text); }
.kpi--primary { color: var(--oc-primary-text); }
.kpi--violet { color: var(--oc-status-wrapup); }
.kpi--muted { color: var(--oc-text-3); }

.kpi__top {
  display: flex;
  align-items: center;
  gap: 8px;
  color: var(--oc-text-2);
}
.kpi__icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  flex-shrink: 0;
  border-radius: var(--oc-radius-sm);
  background: color-mix(in srgb, currentColor 14%, var(--oc-surface));
}
.kpi__label {
  font-size: var(--oc-fs-sm);
  font-weight: 500;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.kpi__badge {
  margin-left: auto;
  padding: 2px 8px;
  border-radius: 999px;
  font-size: var(--oc-fs-xs);
  font-weight: 600;
  color: var(--oc-danger-text);
  background: var(--oc-danger-soft);
  white-space: nowrap;
}
.kpi__delta {
  margin-left: auto;
  display: inline-flex;
  align-items: center;
  gap: 1px;
  padding: 2px 8px;
  border-radius: 999px;
  font-size: var(--oc-fs-xs);
  font-weight: 600;
  white-space: nowrap;
}
.kpi__badge + .kpi__delta { margin-left: 0; }
.kpi__delta--good { color: var(--oc-success-text); background: var(--oc-success-soft); }
.kpi__delta--bad { color: var(--oc-danger-text); background: var(--oc-danger-soft); }
.kpi__delta--neutral { color: var(--oc-info-text); background: var(--oc-info-soft); }

.kpi__value-row {
  display: flex;
  align-items: baseline;
  gap: 4px;
  margin-top: 7px;
}
.kpi__value {
  font-size: 29px;
  font-weight: 650;
  line-height: 1.1;
  color: var(--oc-text-1);
}
.kpi__unit {
  font-size: var(--oc-fs-sm);
  color: var(--oc-text-3);
}
.kpi__foot {
  margin-top: auto;
  padding-top: 8px;
  border-top: 1px solid var(--oc-border);
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px 14px;
}
.kpi__metric {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: var(--oc-fs-xs);
  color: var(--oc-text-3);
  white-space: nowrap;
}
.kpi__metric b {
  font-size: var(--oc-fs-sm);
  font-weight: 650;
  color: var(--oc-text-1);
}
.kpi__dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  flex-shrink: 0;
}
.kpi__dot--success { background: var(--oc-success); }
.kpi__dot--warning { background: var(--oc-warning); }
.kpi__dot--primary { background: var(--oc-primary); }
.kpi__dot--violet { background: var(--oc-status-wrapup); }
.kpi__dot--danger { background: var(--oc-danger); }
.kpi__dot--muted { background: var(--oc-text-3); }
.kpi__bar {
  flex: 1;
  min-width: 36px;
  height: 6px;
  border-radius: 3px;
  background: var(--oc-border);
  overflow: hidden;
}
.kpi__bar > i {
  display: block;
  height: 100%;
  border-radius: 3px;
  background: currentColor;
  transition: width 0.4s ease;
}
.kpi__spark {
  margin-left: auto;
  width: clamp(56px, 32%, 92px);
  flex-shrink: 1;
}
.kpi__subtext {
  font-size: var(--oc-fs-xs);
  color: var(--oc-text-3);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.kpi--alert {
  border-color: var(--oc-danger);
  background: color-mix(in srgb, var(--oc-danger) 6%, var(--oc-surface));
  animation: kpi-alert-pulse 1.6s ease-in-out infinite;
}
@keyframes kpi-alert-pulse {
  0%, 100% { box-shadow: var(--oc-shadow-card); }
  50% { box-shadow: 0 0 0 3px var(--oc-danger-soft), var(--oc-shadow-card); }
}
@media (prefers-reduced-motion: reduce) {
  .kpi--alert { animation: none; }
  .kpi__bar > i { transition: none; }
}
</style>
