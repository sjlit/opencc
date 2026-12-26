<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'

import type { AgentState, DispositionCode } from '@/apis/types'
import { listOwnDispositionCodes, ownAgentWrapUp } from '@/apis/workbench'
import { ApiError } from '@/apis/request'
import { formatSecondsClock, secondsUntil } from '@/utils/format'
import { describeError } from '@/utils/errors'

const props = withDefaults(
  defineProps<{
    agent: AgentState | null
    now: number
    /** The wrap-up timer already ran out and the outcome of the last call is being filed late. */
    late?: boolean
    busy?: boolean
  }>(),
  { late: false, busy: false },
)

const emit = defineEmits<{
  (event: 'saved', agent: AgentState): void
  (event: 'cancel'): void
}>()

const callId = computed(() => props.agent?.wrap_up_call_id || props.agent?.last_call_id || '')
const queueName = computed(() => props.agent?.wrap_up_queue_name || props.agent?.last_queue_name || '')

const codes = ref<DispositionCode[]>([])
const codesLoading = ref(false)
const code = ref('')
const note = ref('')
const submitting = ref(false)
const formError = ref('')

const selected = computed(() => codes.value.find((item) => item.code === code.value))
const noteRequired = computed(() => Boolean(selected.value?.require_note))

const remaining = computed(() => {
  if (props.late) return 0
  return secondsUntil(props.agent?.wrap_up_until, props.now)
})

async function loadCodes(): Promise<void> {
  codesLoading.value = true
  try {
    const response = await listOwnDispositionCodes(queueName.value)
    codes.value = response.items
    if (code.value && !response.items.some((item) => item.code === code.value)) code.value = ''
  } catch (error) {
    ElMessage.error(describeError(error, '加载结果码失败'))
  } finally {
    codesLoading.value = false
  }
}

watch(callId, () => {
  code.value = ''
  note.value = ''
  formError.value = ''
  void loadCodes()
}, { immediate: true })

async function submit(finish: boolean): Promise<void> {
  if (submitting.value) return
  if (noteRequired.value && !note.value.trim()) {
    formError.value = '该结果码需要填写备注'
    return
  }
  submitting.value = true
  formError.value = ''
  try {
    // The server resolves the call (the wrap-up's, else the latest one), so
    // this also works while the realtime channel is down.
    const response = await ownAgentWrapUp({
      code: code.value || undefined,
      note: note.value.trim() || undefined,
      finish,
    })
    ElMessage.success(finish ? (props.late ? '小结已保存' : '话后处理已完成') : '小结已保存')
    if (finish) {
      code.value = ''
      note.value = ''
    }
    emit('saved', response.agent)
  } catch (error) {
    if (error instanceof ApiError && error.code === 'DISPOSITION_REQUIRED') {
      formError.value = '该队列要求选择结果码'
      return
    }
    ElMessage.error(describeError(error, '保存小结失败'))
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <el-card shadow="never" class="wrap-up">
    <div class="wrap-up__head">
      <div>
        <div class="wrap-up__title">
          {{ late ? '补录小结' : '话后处理' }}
          <span v-if="queueName" class="muted">· {{ queueName }}</span>
        </div>
        <div class="wrap-up__hint">
          <template v-if="late">话后处理已结束，仍可为刚才的通话补录结果码</template>
          <template v-else-if="remaining > 0">
            剩余 {{ formatSecondsClock(remaining) }}，倒计时结束后自动恢复为可用
          </template>
          <template v-else>话后处理期间不会分配新来电</template>
        </div>
      </div>
    </div>

    <el-form label-position="top" class="wrap-up__form" @submit.prevent="submit(!late)">
      <el-form-item label="结果码">
        <el-select
          v-model="code"
          filterable
          clearable
          :loading="codesLoading"
          placeholder="选择结果码"
          class="full-width"
        >
          <el-option
            v-for="item in codes"
            :key="item.id"
            :label="item.label ? `${item.label}（${item.code}）` : item.code"
            :value="item.code"
          />
        </el-select>
        <div v-if="!codesLoading && codes.length === 0" class="field-hint">
          该队列没有配置结果码，可直接填写备注
        </div>
      </el-form-item>
      <el-form-item :label="noteRequired ? '备注（必填）' : '备注'">
        <el-input
          v-model="note"
          type="textarea"
          :rows="4"
          maxlength="2000"
          show-word-limit
          placeholder="通话要点、客户诉求、后续跟进事项…"
        />
      </el-form-item>
      <el-alert v-if="formError" :title="formError" type="warning" show-icon :closable="false" />
    </el-form>

    <div class="wrap-up__actions">
      <el-button v-if="late" :disabled="submitting" @click="emit('cancel')">取消</el-button>
      <el-button v-else :loading="submitting" :disabled="busy" @click="submit(false)">仅保存</el-button>
      <el-button
        type="primary"
        :loading="submitting"
        :disabled="busy"
        @click="submit(true)"
      >{{ late ? '保存小结' : '完成话后' }}</el-button>
    </div>
  </el-card>
</template>

<style scoped>
.wrap-up {
  margin-bottom: var(--oc-space-4);
  border-color: color-mix(in srgb, var(--oc-status-wrapup) 35%, var(--oc-border));
}

.wrap-up__title {
  font-size: var(--oc-fs-lg);
  font-weight: 600;
  color: var(--oc-text-1);
}

.wrap-up__hint {
  margin-top: 4px;
  font-size: var(--oc-fs-sm);
  color: var(--oc-text-3);
}

.wrap-up__form {
  margin-top: var(--oc-space-4);
}

.wrap-up__actions {
  display: flex;
  justify-content: flex-end;
  gap: var(--oc-space-2);
}

.wrap-up__actions :deep(.el-button + .el-button) {
  margin-left: 0;
}

.full-width {
  width: 100%;
}

.muted {
  color: var(--oc-text-3);
  font-size: var(--oc-fs-sm);
  font-weight: 400;
}

.field-hint {
  margin-top: 4px;
  font-size: var(--oc-fs-xs);
  color: var(--oc-text-3);
}
</style>
