<script setup lang="ts">
/**
 * A 12-key keypad. Each key is sent on its own so a slow request never holds
 * back the next digit; the parent owns the request and the call state.
 */
withDefaults(
  defineProps<{
    disabled?: boolean
    /** Digits sent during this call, shown above the keys. */
    typed?: string
  }>(),
  { disabled: false, typed: '' },
)

const emit = defineEmits<{
  (event: 'send', digit: string): void
}>()

const KEYS = ['1', '2', '3', '4', '5', '6', '7', '8', '9', '*', '0', '#'] as const
</script>

<template>
  <div class="dtmf">
    <div class="dtmf__display" aria-live="polite">{{ typed || '按键将发送给对方' }}</div>
    <div class="dtmf__keys">
      <el-button
        v-for="key in KEYS"
        :key="key"
        size="large"
        :disabled="disabled"
        :aria-label="`发送按键 ${key}`"
        @click="emit('send', key)"
      >{{ key }}</el-button>
    </div>
  </div>
</template>

<style scoped>
.dtmf {
  margin-top: var(--oc-space-4);
}

.dtmf__display {
  min-height: 24px;
  margin-bottom: var(--oc-space-3);
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: var(--oc-fs-lg);
  letter-spacing: 0.2em;
  color: var(--oc-text-2);
  text-align: center;
  word-break: break-all;
}

.dtmf__keys {
  display: grid;
  grid-template-columns: repeat(6, minmax(0, 1fr));
  gap: var(--oc-space-2);
  max-width: 480px;
  margin: 0 auto;
}

.dtmf__keys :deep(.el-button) {
  width: 100%;
  margin-left: 0;
  font-variant-numeric: tabular-nums;
}

@media (max-width: 640px) {
  .dtmf__keys {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }
}
</style>
