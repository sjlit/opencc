<script setup lang="ts">
import { ref, watch } from 'vue'
import { Delete, Plus } from '@element-plus/icons-vue'

const props = withDefaults(
  defineProps<{
    modelValue?: unknown
    disabled?: boolean
    keyPlaceholder?: string
    valuePlaceholder?: string
  }>(),
  {
    modelValue: undefined,
    disabled: false,
    keyPlaceholder: '键',
    valuePlaceholder: '值',
  },
)

const emit = defineEmits<{
  (event: 'update:modelValue', value: Record<string, string> | undefined): void
}>()

interface Row {
  key: string
  value: string
}

const rows = ref<Row[]>([])

function mapValue(raw: unknown): Record<string, string> {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return {}
  const result: Record<string, string> = {}
  for (const [key, value] of Object.entries(raw as Record<string, unknown>)) {
    result[key] = value === undefined || value === null ? '' : String(value)
  }
  return result
}

function toRows(raw: unknown): Row[] {
  return Object.entries(mapValue(raw)).map(([key, value]) => ({ key, value }))
}

watch(
  () => props.modelValue,
  (value) => {
    rows.value = toRows(value)
  },
  { immediate: true, deep: true },
)

function emitRows(): void {
  if (rows.value.length === 0) {
    emit('update:modelValue', undefined)
    return
  }
  const result: Record<string, string> = {}
  let hasKey = false
  for (const row of rows.value) {
    const key = row.key.trim()
    if (key === '') continue
    hasKey = true
    result[key] = row.value
  }
  emit('update:modelValue', hasKey ? result : rows.value.length > 0 ? {} : undefined)
}

function updateKey(index: number, key: string): void {
  if (!rows.value[index]) return
  rows.value[index].key = key
  emitRows()
}

function updateValue(index: number, value: string): void {
  if (!rows.value[index]) return
  rows.value[index].value = value
  emitRows()
}

function add(): void {
  rows.value.push({ key: '', value: '' })
}

function remove(index: number): void {
  rows.value.splice(index, 1)
  emitRows()
}
</script>

<template>
  <div class="string-map">
    <div v-for="(row, index) in rows" :key="index" class="map-row">
      <el-input
        :model-value="row.key"
        size="small"
        :placeholder="keyPlaceholder"
        :disabled="disabled"
        @update:model-value="(value: string) => updateKey(index, value)"
      />
      <el-input
        :model-value="row.value"
        size="small"
        :placeholder="valuePlaceholder"
        :disabled="disabled"
        @update:model-value="(value: string) => updateValue(index, value)"
      />
      <el-button
        :icon="Delete"
        size="small"
        text
        type="danger"
        :disabled="disabled"
        @click="remove(index)"
      />
    </div>
    <el-button size="small" :icon="Plus" text type="primary" :disabled="disabled" @click="add">
      添加映射
    </el-button>
  </div>
</template>

<style scoped>
.string-map {
  display: flex;
  flex-direction: column;
  gap: 6px;
  width: 100%;
}

.map-row {
  display: flex;
  gap: 6px;
  align-items: center;
}
</style>
