<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'

import { transferCall } from '@/apis/calls'
import type { CallInfo, TransferRequest } from '@/apis/types'
import { describeError } from '@/utils/errors'

const props = defineProps<{
  modelValue: boolean
  call: CallInfo | null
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
  leg_preference: 'a' as 'a' | 'b' | 'both',
})

watch(
  () => props.modelValue,
  (open) => {
    if (!open) return
    form.target = ''
    form.transfer_mode = 'device'
    form.context = 'default'
    form.leg_preference = 'a'
  },
)

async function submit(): Promise<void> {
  if (!props.call) return
  const target = form.target.trim()
  if (!target) {
    ElMessage.warning(form.transfer_mode === 'device' ? '请输入目标分机号' : '请输入转接目标')
    return
  }
  const body: TransferRequest = {
    target,
    transfer_mode: form.transfer_mode,
    leg_preference: form.leg_preference,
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
            opencc 将呼叫目标分机，应答后与当前通话桥接（盲转）
          </template>
          <template v-else>
            使用 FreeSWITCH uuid_transfer 交给外部 dialplan，目标是否可达由拨号方案负责
          </template>
        </div>
      </el-form-item>

      <el-form-item v-if="form.transfer_mode === 'dialplan'" label="Context">
        <el-input v-model="form.context" placeholder="default" />
      </el-form-item>

      <el-form-item label="Leg 偏好">
        <el-select v-model="form.leg_preference" class="full-width">
          <el-option label="A leg（主叫侧）" value="a" />
          <el-option label="B leg（被叫侧）" value="b" />
          <el-option label="both（双侧）" value="both" />
        </el-select>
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
      <el-button type="primary" :loading="submitting" @click="submit">提交转接</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.full-width {
  width: 100%;
}

.muted {
  color: var(--oc-text-3);
  font-size: 12px;
}

.field-hint {
  margin-top: 4px;
  color: var(--oc-text-3);
  font-size: 12px;
  line-height: 1.4;
}
</style>
