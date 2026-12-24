<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { Delete, Plus } from '@element-plus/icons-vue'

import { originateCall } from '@/apis/calls'
import { listDeviceOptions } from '@/apis/options'
import type { DeviceOptionItem, NodeSummary, OriginateRequest, OriginateResponse } from '@/apis/types'
import { useAuthStore } from '@/stores/auth'
import { describeError } from '@/utils/errors'

const props = defineProps<{
  modelValue: boolean
  nodes: NodeSummary[]
}>()

const emit = defineEmits<{
  (event: 'update:modelValue', value: boolean): void
  (event: 'created', response: OriginateResponse): void
}>()

const auth = useAuthStore()

const visible = computed({
  get: () => props.modelValue,
  set: (value: boolean) => emit('update:modelValue', value),
})

const devices = ref<DeviceOptionItem[]>([])
const devicesLoading = ref(false)
const submitting = ref(false)
const quickDeviceNumber = ref('')

const form = reactive({
  node: '',
  endpoint: '',
  device_number: '',
  leg_role: 'callee',
  caller_id_number: '',
  timeout_seconds: 30,
  vars: [] as Array<{ key: string; value: string }>,
})

const enabledDevices = computed(() => devices.value.filter((device) => device.enabled))

function resetForm(): void {
  form.node = props.nodes.length === 1 ? props.nodes[0].name : ''
  form.endpoint = ''
  form.device_number = ''
  form.leg_role = 'callee'
  form.caller_id_number = ''
  form.timeout_seconds = 30
  form.vars = []
  quickDeviceNumber.value = ''
}

async function loadDevices(): Promise<void> {
  devicesLoading.value = true
  try {
    devices.value = await listDeviceOptions({ limit: 200 })
  } catch {
    devices.value = []
  } finally {
    devicesLoading.value = false
  }
}

function applyDevice(number: string): void {
  const device = devices.value.find((item) => item.number === number)
  if (!device) return
  const domain = auth.user?.domain ?? ''
  form.endpoint = domain ? `user/${device.number}@${domain}` : `user/${device.number}`
  if (!form.device_number.trim()) form.device_number = device.number
}

function addVar(): void {
  form.vars.push({ key: '', value: '' })
}

function removeVar(index: number): void {
  form.vars.splice(index, 1)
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
  if (!auth.canAction('monitor.call.originate')) return
  const endpoint = form.endpoint.trim()
  if (!endpoint) {
    ElMessage.warning('请输入 endpoint')
    return
  }
  if (props.nodes.length > 1 && !form.node.trim()) {
    ElMessage.warning('当前配置了多个节点，请选择 node')
    return
  }
  const vars: Record<string, string> = {}
  for (const row of form.vars) {
    const key = row.key.trim()
    const value = row.value
    if (!key && !value) continue
    if (!key || !value) {
      ElMessage.warning('变量名和变量值不能只填一项')
      return
    }
    if (!/^[A-Za-z0-9_]+$/.test(key)) {
      ElMessage.warning(`变量名 ${key} 不合法，只能包含字母、数字和下划线`)
      return
    }
    if (key in vars) {
      ElMessage.warning(`变量 ${key} 重复`)
      return
    }
    vars[key] = value
  }
  if (!Number.isFinite(form.timeout_seconds) || form.timeout_seconds < 0) {
    ElMessage.warning('超时时间不能为负数')
    return
  }

  const body: OriginateRequest = {
    endpoint,
    timeout_seconds: Math.floor(form.timeout_seconds),
  }
  if (form.node.trim()) body.node = form.node.trim()
  if (form.device_number.trim()) body.device_number = form.device_number.trim()
  if (form.leg_role) body.leg_role = form.leg_role
  if (form.caller_id_number.trim()) body.caller_id_number = form.caller_id_number.trim()
  if (Object.keys(vars).length > 0) body.vars = vars

  submitting.value = true
  try {
    const response = await originateCall(body)
    ElMessage.success(`呼叫已提交（节点 ${response.node || '-'}，Call ID ${response.call_id || '-'}）`)
    emit('created', response)
    visible.value = false
  } catch (error) {
    ElMessage.error(describeError(error, '发起呼叫失败'))
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <el-dialog
    v-model="visible"
    title="发起呼叫"
    width="620px"
    destroy-on-close
    :close-on-click-modal="false"
  >
    <el-alert
      type="info"
      :closable="false"
      show-icon
      title="发起呼叫是异步命令：提交成功后需等待 Call 出现在列表，状态以 FreeSWITCH 事件为准。"
      class="dialog-alert"
    />

    <el-form label-width="104px" @submit.prevent="submit">
      <el-form-item label="节点" :required="nodes.length > 1">
        <el-select
          v-model="form.node"
          filterable
          allow-create
          clearable
          placeholder="选择节点（多节点必填）"
          class="full-width"
        >
          <el-option
            v-for="node in nodes"
            :key="node.name"
            :label="`${node.name}${node.connected ? '' : '（未连接）'}`"
            :value="node.name"
          />
        </el-select>
        <div v-if="nodes.length === 1" class="field-hint">当前域仅配置一个节点，已自动填入</div>
        <div v-else-if="nodes.length === 0" class="field-hint">
          未获取到节点列表，可直接输入已配置的节点名
        </div>
      </el-form-item>

      <el-form-item label="快速填入分机">
        <el-select
          v-model="quickDeviceNumber"
          filterable
          clearable
          :loading="devicesLoading"
          placeholder="选择分机后自动生成 endpoint"
          class="full-width"
          @change="(value: string) => applyDevice(value)"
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
      </el-form-item>

      <el-form-item label="Endpoint" required>
        <el-input
          v-model="form.endpoint"
          placeholder="例如 user/1001@test.local 或 sofia/gateway/gw1/13800138000"
        />
        <div class="field-hint">FreeSWITCH origination endpoint 语法</div>
      </el-form-item>

      <el-form-item label="关联分机">
        <el-input
          v-model="form.device_number"
          placeholder="可选；关联后该分机忙时返回 EXTENSION_BUSY"
        />
      </el-form-item>

      <el-form-item label="Leg 角色">
        <el-select v-model="form.leg_role" class="full-width">
          <el-option label="callee（被叫）" value="callee" />
          <el-option label="agent（坐席）" value="agent" />
        </el-select>
      </el-form-item>

      <el-form-item label="主叫号码">
        <el-input v-model="form.caller_id_number" placeholder="可选，caller_id_number" />
      </el-form-item>

      <el-form-item label="振铃超时">
        <el-input-number v-model="form.timeout_seconds" :min="0" :max="600" :step="5" />
        <span class="field-hint inline">秒（0 表示使用 FreeSWITCH 默认值）</span>
      </el-form-item>

      <el-form-item label="附加变量">
        <div class="vars-block">
          <div v-for="(row, index) in form.vars" :key="index" class="var-row">
            <el-input v-model="row.key" placeholder="变量名（字母/数字/_）" />
            <el-input v-model="row.value" placeholder="变量值" />
            <el-button :icon="Delete" circle plain type="danger" @click="removeVar(index)" />
          </div>
          <el-button size="small" :icon="Plus" @click="addVar">添加变量</el-button>
        </div>
      </el-form-item>
    </el-form>

    <template #footer>
      <el-button @click="visible = false">取消</el-button>
      <el-button v-if="auth.canAction('monitor.call.originate')" type="primary" :loading="submitting" @click="submit">提交呼叫</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.dialog-alert {
  margin-bottom: 16px;
}

.full-width {
  width: 100%;
}

.field-hint {
  margin-top: 4px;
  color: var(--oc-text-3);
  font-size: 12px;
}

.field-hint.inline {
  margin-top: 0;
  margin-left: 10px;
}

.vars-block {
  width: 100%;
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 8px;
}

.var-row {
  width: 100%;
  display: flex;
  align-items: center;
  gap: 8px;
}
</style>
