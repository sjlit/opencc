<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'

import { startOwnConsult, transferOwnDevice } from '@/apis/workbench'
import { describeError } from '@/utils/errors'
import type { WorkbenchCall } from '../workbenchState'

const props = defineProps<{
  modelValue: boolean
  call: WorkbenchCall | null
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
  transfer_type: 'blind' as 'blind' | 'consult',
  transfer_mode: 'device' as 'device' | 'dialplan',
  context: 'default',
})

watch(
  () => props.modelValue,
  (open) => {
    if (!open) return
    form.target = ''
    form.transfer_type = 'blind'
    form.transfer_mode = 'device'
    form.context = 'default'
  },
)

async function submit(): Promise<void> {
  const target = form.target.trim()
  if (!target) {
    ElMessage.warning(form.transfer_type === 'consult' || form.transfer_mode === 'device' ? '请输入目标分机号' : '请输入转接目标')
    return
  }
  submitting.value = true
  try {
    if (form.transfer_type === 'consult') {
      await startOwnConsult({ target })
      ElMessage.success('咨询呼叫已发起，客户保持等待')
    } else {
      await transferOwnDevice({
        target,
        transfer_mode: form.transfer_mode,
        context: form.transfer_mode === 'dialplan' ? form.context.trim() || 'default' : undefined,
      })
      ElMessage.success('转接请求已提交')
    }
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
    width="480px"
    destroy-on-close
    :close-on-click-modal="false"
  >
    <el-form label-width="88px" @submit.prevent="submit">
      <el-form-item label="当前通话">
        <span v-if="call">{{ call.caller || '未知号码' }}</span>
        <span v-if="call?.queueName" class="muted">（{{ call.queueName }}）</span>
      </el-form-item>
      <el-form-item label="转接类型">
        <el-radio-group v-model="form.transfer_type">
          <el-radio value="blind">盲转</el-radio>
          <el-radio value="consult">咨询转接</el-radio>
        </el-radio-group>
      </el-form-item>
      <template v-if="form.transfer_type === 'blind'">
        <el-form-item label="转接方式">
          <el-radio-group v-model="form.transfer_mode">
            <el-radio value="device">转到分机</el-radio>
            <el-radio value="dialplan">走拨号方案</el-radio>
          </el-radio-group>
        </el-form-item>
        <el-form-item :label="form.transfer_mode === 'device' ? '目标分机' : '目标号码'" required>
          <el-input
            v-model="form.target"
            :placeholder="form.transfer_mode === 'device' ? '例如 1003' : '拨号方案目的地'"
            @keyup.enter="submit"
          />
          <div class="field-hint">
            <template v-if="form.transfer_mode === 'device'">
              对方接听后与客户通话，你的分机随之释放
            </template>
            <template v-else>由 FreeSWITCH 拨号方案决定转接目标，是否可达由拨号方案负责</template>
          </div>
        </el-form-item>
        <el-form-item v-if="form.transfer_mode === 'dialplan'" label="Context">
          <el-input v-model="form.context" placeholder="default" />
        </el-form-item>
      </template>
      <template v-else>
        <el-form-item label="目标分机" required>
          <el-input v-model="form.target" placeholder="例如 1003" @keyup.enter="submit" />
          <div class="field-hint">
            先呼叫目标分机，客户保持等待；对方接听后可在通话面板完成转接或取消咨询
          </div>
        </el-form-item>
      </template>
    </el-form>
    <template #footer>
      <el-button @click="visible = false">取消</el-button>
      <el-button type="primary" :loading="submitting" @click="submit">提交转接</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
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
