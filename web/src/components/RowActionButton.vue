<script setup lang="ts">
import type { Component } from 'vue'

withDefaults(
  defineProps<{
    icon: Component
    label: string
    type?: 'primary' | 'danger' | 'info' | 'warning' | 'success'
    loading?: boolean
    disabled?: boolean
  }>(),
  { type: 'primary', loading: false, disabled: false },
)

const emit = defineEmits<{ click: [event: MouseEvent] }>()
</script>

<template>
  <el-tooltip :content="label" placement="top">
    <el-button
      link
      :type="type"
      :icon="icon"
      :loading="loading"
      :disabled="disabled"
      :aria-label="label"
      @click="emit('click', $event)"
    />
  </el-tooltip>
</template>
