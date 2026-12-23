<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'

import type { QueryPolicy } from '@/apis/types'
import { instantToWallDate } from '@/utils/systemTime'
import {
  buildShortcuts,
  disabledDate,
  formatSpanSeconds,
  toRFC3339,
  validateWindow,
  type TimeWindowValue,
} from '@/utils/timeRange'

const props = defineProps<{
  modelValue: TimeWindowValue | null
  policy: QueryPolicy
}>()

const emit = defineEmits<{
  'update:modelValue': [value: TimeWindowValue]
  change: [value: TimeWindowValue]
}>()

function parseValue(value: TimeWindowValue | null): [Date, Date] | null {
  if (!value) return null
  const from = instantToWallDate(value.from)
  const to = instantToWallDate(value.to)
  if (Number.isNaN(from.getTime()) || Number.isNaN(to.getTime())) return null
  return [from, to]
}

function asDates(value: unknown): [Date, Date] | null {
  if (!Array.isArray(value) || value.length !== 2) return null
  const from = new Date(value[0] as Date)
  const to = new Date(value[1] as Date)
  if (Number.isNaN(from.getTime()) || Number.isNaN(to.getTime())) return null
  return [from, to]
}

function sameDates(left: [Date, Date] | null, right: [Date, Date] | null): boolean {
  if (!left || !right) return left === right
  return left[0].getTime() === right[0].getTime() && left[1].getTime() === right[1].getTime()
}

const dates = ref<[Date, Date] | null>(parseValue(props.modelValue))

watch(
  () => props.modelValue,
  (value) => {
    const next = parseValue(value)
    if (sameDates(next, dates.value)) return
    dates.value = next
  },
)

const shortcuts = computed(() => buildShortcuts(props.policy))
const maxSpanLabel = computed(() => formatSpanSeconds(props.policy.max_span_seconds))

function disabledDateFn(date: Date): boolean {
  return disabledDate(props.policy)(date)
}

function handleChange(value: unknown): void {
  const range = asDates(value)
  if (!range) {
    dates.value = parseValue(props.modelValue)
    return
  }
  const candidate: TimeWindowValue = {
    from: toRFC3339(range[0]),
    to: toRFC3339(range[1]),
  }
  const validation = validateWindow(props.policy, candidate)
  if (!validation.ok) {
    ElMessage.warning(validation.error)
    dates.value = parseValue(props.modelValue)
    return
  }
  emit('update:modelValue', candidate)
  emit('change', candidate)
}
</script>

<template>
  <div class="time-range-picker">
    <el-date-picker
      v-model="dates"
      type="datetimerange"
      :shortcuts="shortcuts"
      :disabled-date="disabledDateFn"
      range-separator="至"
      start-placeholder="开始时间"
      end-placeholder="结束时间"
      :clearable="false"
      class="filter-daterange"
      @change="handleChange"
    />
    <span class="time-range-picker__hint">最多 {{ maxSpanLabel }}</span>
  </div>
</template>

<style scoped>
.time-range-picker {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  max-width: 100%;
}

.time-range-picker__hint {
  color: var(--oc-text-3);
  font-size: 12px;
  white-space: nowrap;
}
</style>
