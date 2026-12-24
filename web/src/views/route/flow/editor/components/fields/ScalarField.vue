<script setup lang="ts">
import { ref, watch } from 'vue'

const props = withDefaults(
  defineProps<{
    modelValue?: unknown
    disabled?: boolean
    placeholder?: string
    multiline?: boolean
  }>(),
  {
    modelValue: undefined,
    disabled: false,
    placeholder: '',
    multiline: false,
  },
)

const emit = defineEmits<{
  (event: 'update:modelValue', value: unknown): void
}>()

type ScalarType = 'string' | 'number' | 'bool'

const NUMBER_RE = /^-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?$/

const valueType = ref<ScalarType>('string')
const text = ref('')
const numberInvalid = ref(false)

function syncFromValue(value: unknown): void {
  if (typeof value === 'number') {
    valueType.value = 'number'
    text.value = String(value)
  } else if (typeof value === 'boolean') {
    valueType.value = 'bool'
    text.value = value ? 'true' : 'false'
  } else {
    const str = value === undefined || value === null ? '' : String(value)
    // Clearing a number input emits null/empty while the user is still in
    // number mode; keep the selected type so retyping stays numeric.
    if (!(valueType.value === 'number' && str === '')) {
      valueType.value = 'string'
    }
    text.value = str
  }
  numberInvalid.value = false
}

watch(() => props.modelValue, syncFromValue, { immediate: true, deep: true })

function updateText(next: string): void {
  text.value = next
  if (valueType.value === 'string') {
    emit('update:modelValue', next)
    return
  }
  if (valueType.value === 'number') {
    const trimmed = next.trim()
    if (trimmed === '') {
      numberInvalid.value = false
      emit('update:modelValue', undefined)
      return
    }
    if (NUMBER_RE.test(trimmed)) {
      numberInvalid.value = false
      emit('update:modelValue', Number(trimmed))
    } else {
      numberInvalid.value = true
    }
  }
}

function updateType(next: ScalarType): void {
  valueType.value = next
  numberInvalid.value = false
  if (next === 'string') {
    emit('update:modelValue', text.value)
  } else if (next === 'number') {
    const trimmed = text.value.trim()
    if (NUMBER_RE.test(trimmed)) {
      emit('update:modelValue', Number(trimmed))
    } else {
      text.value = '0'
      emit('update:modelValue', 0)
    }
  } else {
    const truthy = text.value.trim() === 'true' || text.value.trim() === '1'
    text.value = truthy ? 'true' : 'false'
    emit('update:modelValue', truthy)
  }
}

function updateBool(value: boolean): void {
  text.value = value ? 'true' : 'false'
  emit('update:modelValue', value)
}
</script>

<template>
  <div class="scalar-field">
    <el-select
      :model-value="valueType"
      class="scalar-type"
      size="small"
      :disabled="disabled"
      @change="updateType"
    >
      <el-option label="文本" value="string" />
      <el-option label="数字" value="number" />
      <el-option label="布尔" value="bool" />
    </el-select>
    <el-switch
      v-if="valueType === 'bool'"
      :model-value="text === 'true'"
      :disabled="disabled"
      @change="(value: string | number | boolean) => updateBool(Boolean(value))"
    />
    <el-input
      v-else
      :model-value="text"
      size="small"
      class="scalar-input"
      :type="multiline ? 'textarea' : 'text'"
      :autosize="multiline ? { minRows: 2, maxRows: 6 } : undefined"
      :placeholder="placeholder"
      :disabled="disabled"
      @update:model-value="updateText"
    />
    <div v-if="numberInvalid" class="error-text scalar-error">请输入合法数字</div>
  </div>
</template>

<style scoped>
.scalar-field {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  width: 100%;
}

.scalar-type {
  width: 82px;
  flex: 0 0 auto;
}

.scalar-input {
  flex: 1;
  min-width: 0;
}

.scalar-error {
  flex-basis: 100%;
  margin-top: 2px;
}
</style>
