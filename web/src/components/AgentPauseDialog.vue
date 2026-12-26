<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'

import { pauseAgent } from '@/apis/agents'
import type { AgentState } from '@/apis/types'
import { ownAgentPause } from '@/apis/workbench'
import { useAuthStore } from '@/stores/auth'
import { describeError } from '@/utils/errors'

const auth = useAuthStore()

const props = withDefaults(
  defineProps<{
    modelValue: boolean
    agent: AgentState | null
    /** Self-service mode of the agent workspace: pauses the current account. */
    selfService?: boolean
  }>(),
  { selfService: false },
)

const emit = defineEmits<{
  (event: 'update:modelValue', value: boolean): void
  (event: 'done'): void
}>()

const visible = computed({
  get: () => props.modelValue,
  set: (value: boolean) => emit('update:modelValue', value),
})

const PRESET_REASONS = [
  { label: '休息', value: 'break' },
  { label: '会议', value: 'meeting' },
  { label: '培训', value: 'training' },
  { label: '就餐', value: 'meal' },
  { label: '其他', value: 'other' },
]

const reason = ref('break')
const submitting = ref(false)

const agentName = computed(() => {
  if (!props.agent) return '-'
  return props.agent.display_name || props.agent.username || `用户 ${props.agent.user_id}`
})

watch(
  () => props.modelValue,
  (open) => {
    if (open) reason.value = 'break'
  },
)

async function submit(): Promise<void> {
  if (!props.selfService) {
    if (!auth.canAction('monitor.agent.pause')) return
    if (!props.agent) return
  }
  submitting.value = true
  try {
    if (props.selfService) {
      await ownAgentPause(reason.value)
      ElMessage.success('已暂停，暂停期间不会分配新来电')
    } else {
      await pauseAgent(props.agent?.user_id ?? 0, reason.value.trim())
      ElMessage.success(`坐席 ${agentName.value} 已暂停`)
    }
    emit('done')
    visible.value = false
  } catch (error) {
    ElMessage.error(describeError(error, '暂停坐席失败'))
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <el-dialog
    v-model="visible"
    :title="selfService ? '暂停接单' : '暂停坐席'"
    width="440px"
    destroy-on-close
    :close-on-click-modal="false"
  >
    <el-form label-width="84px" @submit.prevent="submit">
      <el-form-item v-if="!selfService" label="坐席">
        <span>{{ agentName }}</span>
        <span v-if="agent" class="muted">（用户 #{{ agent.user_id }}）</span>
      </el-form-item>
      <el-form-item label="暂停原因">
        <el-select
          v-model="reason"
          filterable
          allow-create
          default-first-option
          clearable
          placeholder="选择或输入暂停原因"
          class="full-width"
        >
          <el-option
            v-for="item in PRESET_REASONS"
            :key="item.value"
            :label="item.label"
            :value="item.value"
          />
        </el-select>
        <div class="field-hint">暂停期间不参与 ACD 分配，不影响直接转接与呼入</div>
      </el-form-item>
    </el-form>
    <template #footer>
      <el-button @click="visible = false">取消</el-button>
      <el-button
        v-if="selfService || auth.canAction('monitor.agent.pause')"
        type="primary"
        :loading="submitting"
        @click="submit"
      >确认暂停</el-button>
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
}
</style>
