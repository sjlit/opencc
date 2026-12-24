<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'

import { transferCall } from '@/apis/calls'
import type { CallInfo, LegInfo, TransferRequest } from '@/apis/types'
import { useAuthStore } from '@/stores/auth'
import { describeError } from '@/utils/errors'

const auth = useAuthStore()

const props = defineProps<{
  modelValue: boolean
  call: CallInfo | null
  sourceLeg: LegInfo | null
}>()

const emit = defineEmits<{
  (event: 'update:modelValue', value: boolean): void
  (event: 'done'): void
}>()

const visible = computed({
  get: () => props.modelValue,
  set: (value: boolean) => emit('update:modelValue', value),
})

const submitting = ref(false)
const form = reactive({
  target: '',
  transfer_mode: 'device' as 'device' | 'dialplan',
  context: 'default',
})

watch(
  () => props.modelValue,
  (open) => {
    if (!open) return
    form.target = ''
    form.transfer_mode = 'device'
    form.context = 'default'
  },
)

function legLabel(leg: LegInfo | null): string {
  if (!leg) return '-'
  const parts: string[] = []
  if (leg.leg_role) parts.push(leg.leg_role)
  if (leg.device_number) parts.push(leg.device_number)
  else if (leg.username) parts.push(leg.username)
  return `${parts.length > 0 ? parts.join(' / ') : 'leg'}（${leg.leg_id}）`
}

async function submit(): Promise<void> {
  if (!auth.canAction('monitor.call.transfer')) return
  if (!props.call || !props.sourceLeg) {
    ElMessage.warning('请选择要转接的 leg')
    return
  }
  const target = form.target.trim()
  if (!target) {
    ElMessage.warning(form.transfer_mode === 'device' ? '请输入目标分机号' : '请输入转接目标')
    return
  }
  const body: TransferRequest = {
    target,
    transfer_mode: form.transfer_mode,
    source_leg_id: props.sourceLeg.leg_id,
  }
  if (form.transfer_mode === 'dialplan') {
    body.context = form.context.trim() || 'default'
  }

  submitting.value = true
  try {
    await transferCall(props.call.call_id, props.call.node, body)
    ElMessage.success('转接请求已提交，等待事件更新')
    emit('done')
    visible.value = false
  } catch (error) {
    ElMessage.error(describeError(error, '转接失败'))
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <el-dialog
    v-model="visible"
    title="转接通话"
    width="520px"
    destroy-on-close
    :close-on-click-modal="false"
  >
    <el-form label-width="100px" @submit.prevent="submit">
      <el-form-item label="当前通话">
        <span v-if="call">
          {{ call.caller || '-' }} → {{ call.callee || '-' }}
          <span class="muted">（{{ call.call_id }}）</span>
        </span>
      </el-form-item>

      <el-form-item label="源 Leg">
        <span class="mono">{{ legLabel(sourceLeg) }}</span>
        <div class="field-hint">
          device 模式会保留对端 leg 并释放源 leg；dialplan 模式直接对该源 leg 执行 uuid_transfer。
        </div>
      </el-form-item>

      <el-form-item label="转接方式">
        <el-radio-group v-model="form.transfer_mode">
          <el-radio value="device">转接到分机</el-radio>
          <el-radio value="dialplan">走拨号方案</el-radio>
        </el-radio-group>
      </el-form-item>

      <el-form-item :label="form.transfer_mode === 'device' ? '目标分机' : '目标号码'" required>
        <el-input
          v-model="form.target"
          :placeholder="form.transfer_mode === 'device' ? '例如 1002' : '拨号方案目的地'"
        />
        <div class="field-hint">
          <template v-if="form.transfer_mode === 'device'">
            opencc 将呼叫目标分机，应答后与对端 leg 桥接并释放源 leg（盲转）
          </template>
          <template v-else>
            使用 FreeSWITCH uuid_transfer 交给外部 dialplan，目标是否可达由拨号方案负责
          </template>
        </div>
      </el-form-item>

      <el-form-item v-if="form.transfer_mode === 'dialplan'" label="Context">
        <el-input v-model="form.context" placeholder="default" />
      </el-form-item>

      <el-alert
        v-if="call"
        type="info"
        :closable="false"
        show-icon
        :title="`目标 domain 默认与当前 Call 一致：${call.domain || '-'}；当前版本不支持跨 domain 转接。`"
      />
    </el-form>

    <template #footer>
      <el-button @click="visible = false">取消</el-button>
      <el-button v-if="auth.canAction('monitor.call.transfer')" type="primary" :loading="submitting" @click="submit">提交转接</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.muted {
  color: var(--oc-text-3);
  font-size: 12px;
}

.mono {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 12px;
  word-break: break-all;
}

.field-hint {
  margin-top: 4px;
  color: var(--oc-text-3);
  font-size: 12px;
  line-height: 1.4;
}
</style>
