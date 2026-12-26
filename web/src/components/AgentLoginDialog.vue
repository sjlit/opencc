<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'

import { loginAgent } from '@/apis/agents'
import type { AgentState, DeviceOptionItem } from '@/apis/types'
import { ownAgentLogin } from '@/apis/workbench'
import { useAuthStore } from '@/stores/auth'
import { describeError } from '@/utils/errors'

const auth = useAuthStore()

const props = withDefaults(
  defineProps<{
    modelValue: boolean
    agent: AgentState | null
    devices?: DeviceOptionItem[]
    /**
     * Self-service mode of the agent workspace: logs the current account in
     * through /me/agent/login, so no permission code is needed and the device
     * number may be typed by hand.
     */
    selfService?: boolean
  }>(),
  { devices: () => [], selfService: false },
)

const emit = defineEmits<{
  (event: 'update:modelValue', value: boolean): void
  (event: 'done'): void
}>()

const visible = computed({
  get: () => props.modelValue,
  set: (value: boolean) => emit('update:modelValue', value),
})

const deviceNumber = ref('')
const submitting = ref(false)

const enabledDevices = computed(() => props.devices.filter((device) => device.enabled))

const agentName = computed(() => {
  if (!props.agent) return '-'
  return props.agent.display_name || props.agent.username || `用户 ${props.agent.user_id}`
})

watch(
  () => props.modelValue,
  (open) => {
    if (!open) return
    deviceNumber.value =
      props.agent?.current_device_number ?? auth.user?.primary_device_number ?? ''
    if (!deviceNumber.value && enabledDevices.value.length === 1) {
      deviceNumber.value = enabledDevices.value[0].number
    }
  },
)

async function submit(): Promise<void> {
  if (!props.selfService) {
    if (!auth.canAction('monitor.agent.login')) return
    if (!props.agent) return
  }
  const number = deviceNumber.value.trim()
  if (!number) {
    ElMessage.warning('请选择登录分机')
    return
  }
  submitting.value = true
  try {
    if (props.selfService) {
      await ownAgentLogin(number)
      ElMessage.success(`已登录分机 ${number}`)
    } else {
      await loginAgent(props.agent?.user_id ?? 0, number)
      ElMessage.success(`坐席 ${agentName.value} 已登录分机 ${number}`)
    }
    emit('done')
    visible.value = false
  } catch (error) {
    ElMessage.error(describeError(error, '坐席登录失败'))
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <el-dialog
    v-model="visible"
    :title="selfService ? '登录坐席' : '坐席登录'"
    width="440px"
    destroy-on-close
    :close-on-click-modal="false"
  >
    <el-form label-width="88px" @submit.prevent="submit">
      <el-form-item v-if="!selfService" label="坐席">
        <span>{{ agentName }}</span>
        <span v-if="agent" class="muted">（用户 #{{ agent.user_id }}）</span>
      </el-form-item>
      <el-form-item label="登录分机" required>
        <el-select
          v-model="deviceNumber"
          filterable
          :allow-create="selfService"
          :default-first-option="selfService"
          placeholder="请选择分机"
          class="full-width"
        >
          <el-option
            v-for="device in enabledDevices"
            :key="device.number"
            :label="
              device.display_name ? `${device.number} - ${device.display_name}` : device.number
            "
            :value="device.number"
          />
        </el-select>
        <div v-if="enabledDevices.length === 0 && selfService" class="field-hint">
          可直接输入要登录的分机号
        </div>
        <div v-else-if="enabledDevices.length === 0" class="field-hint error-text">
          当前没有启用的分机，请先在后端配置设备
        </div>
        <div v-else class="field-hint">登录后才会参与 ACD 队列分配</div>
      </el-form-item>
    </el-form>
    <template #footer>
      <el-button @click="visible = false">取消</el-button>
      <el-button
        v-if="selfService || auth.canAction('monitor.agent.login')"
        type="primary"
        :loading="submitting"
        @click="submit"
      >确认登录</el-button>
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

.error-text {
  color: var(--oc-danger);
}
</style>
