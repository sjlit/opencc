<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'

import { listDeviceOptions } from '@/apis/options'
import { createMonitor } from '@/apis/monitors'
import type {
  CreateMonitorRequest,
  DeviceOptionItem,
  MonitorMode,
  MonitorState,
  WhisperSide,
} from '@/apis/types'
import { useAuthStore } from '@/stores/auth'
import { describeError } from '@/utils/errors'

const props = withDefaults(
  defineProps<{
    modelValue: boolean
    targetCallId?: string
    targetDeviceNumber?: string
    node?: string
    title?: string
  }>(),
  {
    targetCallId: '',
    targetDeviceNumber: '',
    node: '',
    title: '创建监听会话',
  },
)

const emit = defineEmits<{
  (event: 'update:modelValue', value: boolean): void
  (event: 'created', monitor: MonitorState): void
}>()

const auth = useAuthStore()

const modes: Array<{ value: MonitorMode; label: string; permission: string }> = [
  { value: 'listen', label: '监听', permission: 'monitor.listen' },
  { value: 'whisper', label: '耳语', permission: 'monitor.whisper' },
  { value: 'barge', label: '强插', permission: 'monitor.barge' },
]
const allowedModes = computed(() => modes.filter((item) => auth.canAction(item.permission)))

const visible = computed({
  get: () => props.modelValue,
  set: (value: boolean) => emit('update:modelValue', value),
})

const devices = ref<DeviceOptionItem[]>([])
const devicesLoading = ref(false)
const deviceError = ref('')
const submitting = ref(false)

const form = reactive({
  supervisor_device_number: '',
  targetType: 'device' as 'device' | 'call',
  target_device_number: '',
  target_call_id: '',
  node: '',
  mode: 'listen' as MonitorMode,
  whisper_side: 'target' as WhisperSide,
  dtmf_control: true,
  timeout_seconds: 30,
})

const fixedTarget = computed(() => Boolean(props.targetCallId || props.targetDeviceNumber))
const fixedTargetText = computed(() => {
  if (props.targetCallId) {
    return `通话 ${props.targetCallId}${props.node ? ` @ ${props.node}` : ''}`
  }
  if (props.targetDeviceNumber) return `分机 ${props.targetDeviceNumber}`
  return ''
})

function resetForm(): void {
  form.supervisor_device_number = auth.user?.primary_device_number ?? ''
  form.targetType = props.targetCallId ? 'call' : 'device'
  form.target_device_number = props.targetDeviceNumber
  form.target_call_id = props.targetCallId
  form.node = props.node
  form.mode = allowedModes.value[0]?.value ?? 'listen'
  form.whisper_side = 'target'
  form.dtmf_control = true
  form.timeout_seconds = 30
}

async function loadDevices(): Promise<void> {
  devicesLoading.value = true
  deviceError.value = ''
  try {
    devices.value = (await listDeviceOptions({ enabled: true })).filter((device) => device.enabled)
  } catch (error) {
    deviceError.value = describeError(error)
  } finally {
    devicesLoading.value = false
  }
}

watch(
  () => props.modelValue,
  (open) => {
    if (open) {
      resetForm()
      void loadDevices()
    }
  },
)

async function submit(): Promise<void> {
  const selectedMode = modes.find((item) => item.value === form.mode)
  if (!selectedMode || !auth.canAction(selectedMode.permission)) {
    ElMessage.warning('当前账号没有该监听操作权限')
    return
  }
  const supervisor = form.supervisor_device_number.trim()
  if (!supervisor) {
    ElMessage.warning('请选择或输入班长分机号')
    return
  }
  const body: CreateMonitorRequest = {
    supervisor_device_number: supervisor,
    mode: form.mode,
    dtmf_control: form.dtmf_control,
    timeout_seconds: form.timeout_seconds,
  }
  if (form.mode === 'whisper') body.whisper_side = form.whisper_side

  if (fixedTarget.value) {
    if (props.targetCallId) {
      body.target_call_id = props.targetCallId
      if (props.node) body.node = props.node
    } else if (props.targetDeviceNumber) {
      body.target_device_number = props.targetDeviceNumber
    }
  } else if (form.targetType === 'device') {
    const target = form.target_device_number.trim()
    if (!target) {
      ElMessage.warning('请输入被监听分机号')
      return
    }
    body.target_device_number = target
  } else {
    const callId = form.target_call_id.trim()
    if (!callId) {
      ElMessage.warning('请输入目标 Call ID')
      return
    }
    body.target_call_id = callId
    if (form.node.trim()) body.node = form.node.trim()
  }

  submitting.value = true
  try {
    const response = await createMonitor(body)
    ElMessage.success('监听请求已提交，等待班长接听')
    emit('created', response.monitor)
    visible.value = false
  } catch (error) {
    ElMessage.error(describeError(error, '创建监听会话失败'))
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <el-dialog
    v-model="visible"
    :title="title"
    width="560px"
    destroy-on-close
    :close-on-click-modal="false"
  >
    <el-form label-width="120px" @submit.prevent="submit">
      <el-form-item label="班长分机" required>
        <el-select
          v-model="form.supervisor_device_number"
          filterable
          allow-create
          default-first-option
          clearable
          :loading="devicesLoading"
          placeholder="选择或输入班长分机号"
          class="full-width"
        >
          <el-option
            v-for="device in devices"
            :key="device.number"
            :label="device.display_name ? `${device.number} - ${device.display_name}` : device.number"
            :value="device.number"
          />
        </el-select>
        <div v-if="deviceError" class="field-hint error-text">{{ deviceError }}（可直接输入分机号）</div>
        <div v-else class="field-hint">默认使用当前账号绑定的分机；可选其他已启用分机</div>
      </el-form-item>

      <el-form-item label="监听目标" required>
        <template v-if="fixedTarget">
          <el-tag type="info" class="fixed-target">{{ fixedTargetText }}</el-tag>
        </template>
        <template v-else>
          <div class="target-block">
            <el-radio-group v-model="form.targetType">
              <el-radio value="device">按分机号</el-radio>
              <el-radio value="call">按 Call ID</el-radio>
            </el-radio-group>
            <el-input
              v-if="form.targetType === 'device'"
              v-model="form.target_device_number"
              placeholder="被监听分机号，例如 1002"
              class="target-input"
            />
            <template v-else>
              <el-input
                v-model="form.target_call_id"
                placeholder="被监听的通话 Call ID"
                class="target-input"
              />
              <el-input
                v-model="form.node"
                placeholder="节点（可选，多节点同名时必填）"
                class="target-input"
              />
            </template>
          </div>
        </template>
      </el-form-item>

      <el-form-item label="初始模式">
        <el-alert
          v-if="allowedModes.length === 0"
          title="当前账号没有监听、耳语或强插权限"
          type="warning"
          show-icon
          :closable="false"
        />
        <el-radio-group v-else v-model="form.mode">
          <el-radio-button
            v-for="item in allowedModes"
            :key="item.value"
            :value="item.value"
          >
            {{ item.label }}
          </el-radio-button>
        </el-radio-group>
      </el-form-item>

      <el-form-item v-if="form.mode === 'whisper'" label="耳语方向">
        <el-radio-group v-model="form.whisper_side">
          <el-radio value="target">仅被监听方（坐席）</el-radio>
          <el-radio value="peer">仅对端（客户）</el-radio>
        </el-radio-group>
      </el-form-item>

      <el-form-item label="允许 DTMF 切换">
        <el-switch v-model="form.dtmf_control" />
        <span class="field-hint inline">班长可按 0/1/2/3 切换模式，* 结束监听</span>
      </el-form-item>

      <el-form-item label="振铃超时">
        <el-input-number v-model="form.timeout_seconds" :min="5" :max="120" :step="5" />
        <span class="field-hint inline">秒</span>
      </el-form-item>
    </el-form>

    <template #footer>
      <el-button @click="visible = false">取消</el-button>
      <el-button type="primary" :loading="submitting" :disabled="allowedModes.length === 0" @click="submit">提交</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.full-width {
  width: 100%;
}

.field-hint {
  margin-top: 4px;
  color: var(--oc-text-3);
  font-size: 12px;
  line-height: 1.4;
}

.field-hint.inline {
  margin-top: 0;
  margin-left: 10px;
}

.target-block {
  width: 100%;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.target-input {
  width: 100%;
}

.fixed-target {
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
}
</style>
