<script setup lang="ts">
import { computed, ref } from 'vue'
import { CloseBold, PhoneFilled } from '@element-plus/icons-vue'

import { formatSecondsClock, secondsSince } from '@/utils/format'
import { customerWaitSeconds, type WorkbenchCall } from '../workbenchState'

const props = defineProps<{
  call: WorkbenchCall
  now: number
  /** An answer/reject request is in flight. */
  busy: boolean
}>()

const emit = defineEmits<{
  (event: 'answer'): void
  (event: 'reject'): void
}>()

const answerButton = ref<{ $el?: HTMLElement } | null>(null)

const waited = computed(() => formatSecondsClock(customerWaitSeconds(props.call, props.now)))
const ringing = computed(() => formatSecondsClock(secondsSince(props.call.offeredAt, props.now)))

function focusAnswer(): void {
  answerButton.value?.$el?.focus()
}
</script>

<template>
  <el-dialog
    :model-value="true"
    title="来电"
    width="420px"
    align-center
    append-to-body
    destroy-on-close
    :show-close="false"
    :close-on-click-modal="false"
    :close-on-press-escape="false"
    class="incoming-call"
    @opened="focusAnswer"
  >
    <div class="incoming">
      <span class="incoming__icon" aria-hidden="true">
        <el-icon :size="40"><PhoneFilled /></el-icon>
      </span>
      <div class="incoming__number">{{ call.caller || '未知号码' }}</div>
      <div class="incoming__meta">
        <el-tag v-if="call.queueName" type="warning" effect="plain">{{ call.queueName }}</el-tag>
        <el-tag v-else type="info" effect="plain">直接呼入</el-tag>
        <span>客户已等待 {{ waited }}</span>
      </div>
      <div class="incoming__ring">振铃 {{ ringing }}</div>
    </div>
    <template #footer>
      <div class="incoming__actions">
        <el-button size="large" :icon="CloseBold" :disabled="busy" @click="emit('reject')">拒接</el-button>
        <el-button
          ref="answerButton"
          type="primary"
          size="large"
          :icon="PhoneFilled"
          :loading="busy"
          @click="emit('answer')"
        >接听</el-button>
      </div>
    </template>
  </el-dialog>
</template>

<style scoped>
.incoming {
  display: flex;
  flex-direction: column;
  align-items: center;
  padding: var(--oc-space-4) 0 var(--oc-space-2);
  text-align: center;
}

.incoming__icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 76px;
  height: 76px;
  margin-bottom: var(--oc-space-4);
  border-radius: 50%;
  color: var(--oc-primary);
  background: var(--oc-primary-soft);
  animation: incoming-pulse 1.6s ease-in-out infinite;
}

.incoming__number {
  font-size: var(--oc-fs-display);
  font-weight: 600;
  line-height: 1.2;
  color: var(--oc-text-1);
  font-variant-numeric: tabular-nums;
}

.incoming__meta {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  justify-content: center;
  gap: var(--oc-space-2);
  margin-top: var(--oc-space-3);
  font-size: var(--oc-fs-base);
  color: var(--oc-text-2);
}

.incoming__ring {
  margin-top: var(--oc-space-2);
  font-size: var(--oc-fs-sm);
  color: var(--oc-text-3);
  font-variant-numeric: tabular-nums;
}

.incoming__actions {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: var(--oc-space-3);
}

.incoming__actions :deep(.el-button) {
  width: 100%;
  margin-left: 0;
}

@keyframes incoming-pulse {
  0%,
  100% {
    transform: scale(1);
  }
  50% {
    transform: scale(1.08);
  }
}

@media (prefers-reduced-motion: reduce) {
  .incoming__icon {
    animation: none;
  }
}
</style>
