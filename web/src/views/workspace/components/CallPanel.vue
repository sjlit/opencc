<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Grid, Microphone, Mute, PhoneFilled, Promotion, VideoPause } from '@element-plus/icons-vue'

import type { ConsultView } from '@/apis/types'
import { formatSecondsClock } from '@/utils/format'
import { customerWaitSeconds, talkSeconds, type WorkbenchCall } from '../workbenchState'
import DtmfPad from './DtmfPad.vue'

const props = defineProps<{
  call: WorkbenchCall
  now: number
  /** A call action is in flight. */
  busy: boolean
  /** Active consult transfer on this call, if any. */
  consult?: ConsultView | null
}>()

const emit = defineEmits<{
  (event: 'toggle-hold'): void
  (event: 'toggle-mute'): void
  (event: 'transfer'): void
  (event: 'hangup'): void
  (event: 'dtmf', digit: string): void
  (event: 'complete-consult'): void
  (event: 'cancel-consult'): void
}>()

const consultStateLabel = computed(() => {
  switch (props.consult?.state) {
    case 'ringing': return '正在呼叫咨询对象'
    case 'talking': return '咨询通话中，客户等待中'
    case 'completing': return '正在完成转接'
    case 'canceling': return '正在取消咨询'
    case 'starting': return '正在发起咨询'
    default: return props.consult?.state ?? ''
  }
})
const consultCanComplete = computed(() => props.consult?.state === 'talking')
const consultCanCancel = computed(() =>
  props.consult?.state === 'ringing' || props.consult?.state === 'talking',
)

const clock = computed(() => formatSecondsClock(talkSeconds(props.call, props.now)))
const waited = computed(() => formatSecondsClock(customerWaitSeconds(props.call, props.now)))

const keypadOpen = ref(false)
const typed = ref('')
watch(
  () => props.call.callId,
  () => {
    keypadOpen.value = false
    typed.value = ''
  },
)

function sendDigit(digit: string): void {
  typed.value = (typed.value + digit).slice(-24)
  emit('dtmf', digit)
}
</script>

<template>
  <el-card shadow="never" class="call-panel">
    <div class="call-panel__head">
      <div class="call-panel__who">
        <div class="call-panel__number">{{ call.caller || '未知号码' }}</div>
        <div class="call-panel__meta">
          <el-tag v-if="call.queueName" type="warning" effect="plain">{{ call.queueName }}</el-tag>
          <el-tag v-else type="info" effect="plain">直接呼入</el-tag>
          <span v-if="call.source === 'acd'" class="muted">客户等待 {{ waited }}</span>
        </div>
      </div>
      <div class="call-panel__timer" :class="{ 'is-held': call.held }">
        <span class="call-panel__clock">{{ clock }}</span>
        <span class="muted">{{ call.held ? '对方已保持' : call.muted ? '已静音' : '通话中' }}</span>
      </div>
    </div>

    <div v-if="consult" class="consult-panel" :class="{ 'is-error': consult.last_error }">
      <div class="consult-panel__info">
        <span class="consult-panel__title">咨询 {{ consult.target_device_number }}</span>
        <el-tag size="small" type="warning" effect="plain">{{ consultStateLabel }}</el-tag>
        <span v-if="consult.last_error" class="consult-panel__error">{{ consult.last_error }}</span>
      </div>
      <div class="consult-panel__actions">
        <el-button
          size="small"
          type="primary"
          :disabled="busy || !consultCanComplete"
          @click="emit('complete-consult')"
        >完成转接</el-button>
        <el-button
          size="small"
          :disabled="busy || !consultCanCancel"
          @click="emit('cancel-consult')"
        >取消咨询</el-button>
      </div>
    </div>

    <div class="call-panel__actions">
      <el-button
        size="large"
        :type="call.held ? 'primary' : 'default'"
        :icon="VideoPause"
        :disabled="busy"
        @click="emit('toggle-hold')"
      >{{ call.held ? '取消保持' : '保持' }}</el-button>
      <el-button
        size="large"
        :type="call.muted ? 'primary' : 'default'"
        :icon="call.muted ? Mute : Microphone"
        :disabled="busy"
        @click="emit('toggle-mute')"
      >{{ call.muted ? '取消静音' : '静音' }}</el-button>
      <el-button
        size="large"
        :type="keypadOpen ? 'primary' : 'default'"
        :icon="Grid"
        :aria-expanded="keypadOpen"
        @click="keypadOpen = !keypadOpen"
      >按键</el-button>
      <el-button size="large" :icon="Promotion" :disabled="busy || Boolean(consult)" @click="emit('transfer')">转接</el-button>
      <el-button size="large" type="danger" :icon="PhoneFilled" :disabled="busy" @click="emit('hangup')">
        挂断
      </el-button>
    </div>

    <DtmfPad v-if="keypadOpen" :typed="typed" @send="sendDigit" />
  </el-card>
</template>

<style scoped>
.call-panel {
  margin-bottom: var(--oc-space-4);
  border-color: color-mix(in srgb, var(--oc-status-busy) 35%, var(--oc-border));
}

.call-panel__head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: var(--oc-space-4);
}

.call-panel__who {
  min-width: 0;
}

.call-panel__number {
  font-size: var(--oc-fs-display);
  font-weight: 600;
  line-height: 1.2;
  color: var(--oc-text-1);
  word-break: break-all;
  font-variant-numeric: tabular-nums;
}

.call-panel__meta {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--oc-space-2);
  margin-top: var(--oc-space-3);
  font-size: var(--oc-fs-sm);
}

.call-panel__timer {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  flex-shrink: 0;
  font-size: var(--oc-fs-sm);
  text-align: right;
}

.call-panel__clock {
  font-size: var(--oc-fs-xl);
  font-weight: 600;
  color: var(--oc-primary-text);
  font-variant-numeric: tabular-nums;
}

.call-panel__timer.is-held .call-panel__clock {
  color: var(--oc-warning-text);
}

.consult-panel {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--oc-space-3);
  flex-wrap: wrap;
  padding: var(--oc-space-3);
  margin-top: var(--oc-space-4);
  border: 1px solid color-mix(in srgb, var(--oc-warning-text) 35%, var(--oc-border));
  border-radius: var(--oc-radius-card);
  background: var(--oc-warning-soft);
}

.consult-panel.is-error {
  border-color: color-mix(in srgb, var(--oc-danger-text, var(--oc-warning-text)) 45%, var(--oc-border));
}

.consult-panel__info {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--oc-space-2);
}

.consult-panel__title {
  font-weight: 600;
  color: var(--oc-text-1);
}

.consult-panel__error {
  color: var(--oc-warning-text);
  font-size: var(--oc-fs-xs);
}

.consult-panel__actions {
  display: flex;
  gap: var(--oc-space-2);
}

.call-panel__actions {
  display: grid;
  grid-template-columns: repeat(5, minmax(0, 1fr));
  gap: var(--oc-space-3);
  margin-top: var(--oc-space-5);
}

.call-panel__actions :deep(.el-button) {
  width: 100%;
  margin-left: 0;
}

.muted {
  color: var(--oc-text-3);
  font-size: var(--oc-fs-sm);
}

@media (max-width: 720px) {
  .call-panel__actions {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }
}
</style>
