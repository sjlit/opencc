<script setup lang="ts">
import { computed } from 'vue'
import { Delete, Plus } from '@element-plus/icons-vue'

import ScalarField from './ScalarField.vue'

const props = withDefaults(
  defineProps<{
    modelValue?: unknown
    disabled?: boolean
  }>(),
  {
    modelValue: undefined,
    disabled: false,
  },
)

const emit = defineEmits<{
  (event: 'update:modelValue', value: unknown[]): void
}>()

const items = computed<unknown[]>(() => (Array.isArray(props.modelValue) ? props.modelValue : []))

function update(index: number, value: unknown): void {
  const next = [...items.value]
  next[index] = value
  emit('update:modelValue', next)
}

function remove(index: number): void {
  const next = [...items.value]
  next.splice(index, 1)
  emit('update:modelValue', next)
}

function add(): void {
  emit('update:modelValue', [...items.value, ''])
}
</script>

<template>
  <div class="scalar-list">
    <div v-for="(item, index) in items" :key="index" class="scalar-list-row">
      <ScalarField
        :model-value="item"
        :disabled="disabled"
        @update:model-value="(value) => update(index, value)"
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
      添加项
    </el-button>
  </div>
</template>

<style scoped>
.scalar-list {
  display: flex;
  flex-direction: column;
  gap: 6px;
  width: 100%;
}

.scalar-list-row {
  display: flex;
  align-items: flex-start;
  gap: 6px;
}
</style>
