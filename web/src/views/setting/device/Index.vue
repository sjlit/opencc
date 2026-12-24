<script setup lang="ts">
defineOptions({ name: 'setting-device' })

const auth = useAuthStore()
import { useAuthStore } from '@/stores/auth'
import { computed, onMounted, reactive, ref } from 'vue'

import { useRefreshOnActivated } from '@/composables/useRefreshOnActivated'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Delete, EditPen, Plus, Refresh, Search } from '@element-plus/icons-vue'

import { createDevice, deleteDevice, getDevice, listDevices, updateDevice, type DeviceListQuery } from '@/apis/devices'
import type { DeviceConfig } from '@/apis/types'
import TablePagination from '@/components/TablePagination.vue'
import RowActionButton from '@/components/RowActionButton.vue'
import { usePagedList } from '@/composables/usePagedList'
import { runConfigWrite } from '@/utils/configMutation'
import { deviceStateLabel } from '@/utils/telephony'

const keyword = ref('')
const enabledFilter = ref('')

const {
  items: devices,
  total,
  page,
  pageSize,
  loading,
  errorMessage,
  load,
  search,
  reset,
  setPage,
  setPageSize,
  afterDelete,
} = usePagedList<DeviceConfig, DeviceListQuery>((query) => listDevices(query), {
  initialFilters: () => ({}),
  errorMessage: '加载设备列表失败',
  pageSize: 20,
})

const dialogVisible = ref(false)
const submitting = ref(false)
const editingNumber = ref<string | null>(null)
const canSubmit = computed(() =>
  editingNumber.value ? auth.canAction('setting.device.edit') : auth.canAction('setting.device.create'),
)
const form = reactive({
  number: '',
  display_name: '',
  password: '',
  call_timeout: 30,
  user_context: 'default',
  caller_id_name: '',
  caller_id_number: '',
  enabled: true,
  revision: 0,
})

function resetForm(): void {
  editingNumber.value = null
  form.number = ''
  form.display_name = ''
  form.password = ''
  form.call_timeout = 30
  form.user_context = 'default'
  form.caller_id_name = ''
  form.caller_id_number = ''
  form.enabled = true
  form.revision = 0
}

function fillDevice(device: DeviceConfig): void {
  editingNumber.value = device.number
  form.number = device.number
  form.display_name = device.display_name
  form.password = ''
  form.call_timeout = device.call_timeout
  form.user_context = device.user_context
  form.caller_id_name = device.caller_id_name ?? ''
  form.caller_id_number = device.caller_id_number ?? ''
  form.enabled = device.enabled
  form.revision = device.revision
}

function openCreate(): void {
  resetForm()
  dialogVisible.value = true
}

function openEdit(device: DeviceConfig): void {
  fillDevice(device)
  dialogVisible.value = true
}

function buildFilters(): DeviceListQuery {
  return {
    q: keyword.value.trim() || undefined,
    enabled: enabledFilter.value === 'enabled' ? true : enabledFilter.value === 'disabled' ? false : undefined,
  }
}

function handleSearch(): void {
  void search(buildFilters())
}

function handleReset(): void {
  keyword.value = ''
  enabledFilter.value = ''
  void reset()
}

async function reloadCurrentDevice(): Promise<void> {
  await load()
  if (editingNumber.value) {
    try {
      fillDevice(await getDevice(editingNumber.value))
    } catch {
      // keep the current dialog values when the row disappeared
    }
  }
}

async function submit(): Promise<void> {
  const number = form.number.trim()
  if (!number) {
    ElMessage.warning('请输入分机号')
    return
  }
  if (!editingNumber.value && !form.password) {
    ElMessage.warning('新建设备必须填写密码')
    return
  }
  if (!Number.isFinite(form.call_timeout) || form.call_timeout <= 0) {
    ElMessage.warning('呼叫超时必须为正整数')
    return
  }
  submitting.value = true
  try {
    const result = editingNumber.value
      ? await runConfigWrite(
          () =>
            updateDevice(editingNumber.value as string, {
              display_name: form.display_name.trim(),
              ...(form.password ? { password: form.password } : {}),
              call_timeout: form.call_timeout,
              user_context: form.user_context.trim() || 'default',
              caller_id_name: form.caller_id_name.trim(),
              caller_id_number: form.caller_id_number.trim(),
              enabled: form.enabled,
              revision: form.revision,
            }),
          {
            successMessage: '设备已保存',
            fallbackError: '保存设备失败',
            conflictMessage: '该设备已被其他人修改。加载最新数据会覆盖当前未保存的内容。',
            onConflict: reloadCurrentDevice,
          },
        )
      : await runConfigWrite(
          () =>
            createDevice({
              number,
              display_name: form.display_name.trim(),
              password: form.password,
              call_timeout: form.call_timeout,
              user_context: form.user_context.trim() || 'default',
              caller_id_name: form.caller_id_name.trim(),
              caller_id_number: form.caller_id_number.trim(),
              enabled: form.enabled,
            }),
          {
            successMessage: '设备已创建',
            fallbackError: '创建设备失败',
            onConflict: load,
          },
        )
    if (result.outcome === 'saved') {
      dialogVisible.value = false
      if (editingNumber.value) await load()
      else handleReset()
    }
  } finally {
    submitting.value = false
  }
}

async function handleDelete(device: DeviceConfig): Promise<void> {
  try {
    await ElMessageBox.confirm(
      `确认删除分机 ${device.number}？后续 SIP 认证会失败，已绑定坐席或正在通话的分机请先解除绑定。`,
      '删除设备',
      { type: 'warning', confirmButtonText: '删除', cancelButtonText: '取消' },
    )
  } catch {
    return
  }
  const result = await runConfigWrite(() => deleteDevice(device.number), {
    successMessage: '设备已删除',
    fallbackError: '删除设备失败',
    onConflict: load,
  })
  if (result.outcome === 'saved') await afterDelete()
}

function registrationLabel(device: DeviceConfig): string {
  if (device.state && device.state !== 'idle') return deviceStateLabel(device.state)
  if (device.registration?.registered) return '已注册'
  return '未注册'
}

function registrationTagType(device: DeviceConfig): 'success' | 'info' | 'warning' {
  if (device.registration?.registered) return 'success'
  if (device.state && device.state !== 'idle') return 'warning'
  return 'info'
}

onMounted(() => {
  void load()
})

useRefreshOnActivated(load)
</script>

<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">分机管理</h2>
      <div class="header-actions">
        <el-button :loading="loading" :icon="Refresh" @click="load">刷新</el-button>
        <el-button v-if="auth.canAction('setting.device.create')" type="primary" :icon="Plus" @click="openCreate">新增分机</el-button>
      </div>
    </div>

    <el-alert
      v-if="errorMessage"
      :title="errorMessage"
      type="warning"
      show-icon
      :closable="false"
      class="section"
    />

    <el-card shadow="never">
      <div class="filters">
        <label class="filter-field"><span class="filter-field__label">关键字</span><el-input v-model="keyword" placeholder="搜索分机号 / 显示名" clearable class="filter-input">
          <template #prefix><el-icon><Search /></el-icon></template>
        </el-input></label>
        <label class="filter-field"><span class="filter-field__label">启用状态</span><el-select v-model="enabledFilter" placeholder="启用状态" clearable class="filter-select">
          <el-option label="已启用" value="enabled" />
          <el-option label="已禁用" value="disabled" />
        </el-select></label>
        <el-button type="primary" :icon="Search" @click="handleSearch">查询</el-button>
        <el-button @click="handleReset">重置</el-button>
      </div>

      <el-table border :data="devices" v-loading="loading" empty-text="暂无设备">
        <el-table-column prop="number" label="分机号" width="140" />
        <el-table-column prop="display_name" label="显示名" min-width="140" />
        <el-table-column label="注册 / 状态" width="120">
          <template #default="{ row }">
            <el-tag size="small" :type="registrationTagType(row)">
              {{ registrationLabel(row) }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="主叫号码" width="140">
          <template #default="{ row }">{{ row.caller_id_number || '-' }}</template>
        </el-table-column>
        <el-table-column prop="call_timeout" label="超时(s)" width="90" />
        <el-table-column prop="user_context" label="Context" width="110" />
        <el-table-column label="密码" width="80">
          <template #default="{ row }">
            <el-tag size="small" :type="row.password_set ? 'success' : 'warning'">
              {{ row.password_set ? '已设置' : '未设置' }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="启用" width="80">
          <template #default="{ row }">
            <el-tag size="small" :type="row.enabled ? 'success' : 'danger'">
              {{ row.enabled ? '启用' : '禁用' }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="80" fixed="right">
          <template #default="{ row }">
            <RowActionButton v-if="auth.canAction('setting.device.edit')" :icon="EditPen" label="编辑" @click="openEdit(row)" />
            <RowActionButton v-if="auth.canAction('setting.device.delete')" :icon="Delete" label="删除" type="danger" @click="handleDelete(row)" />
          </template>
        </el-table-column>
      </el-table>
      <TablePagination
        :page="page"
        :page-size="pageSize"
        :total="total"
        @update:page="setPage"
        @update:page-size="setPageSize"
      />
    </el-card>

    <el-dialog
      v-model="dialogVisible"
      :title="editingNumber ? '编辑分机' : '新增分机'"
      width="520px"
      destroy-on-close
    >
      <el-form label-width="110px" @submit.prevent="submit">
        <el-form-item label="分机号" required>
          <el-input v-model="form.number" :disabled="editingNumber !== null" placeholder="例如 1001" />
        </el-form-item>
        <el-form-item label="显示名">
          <el-input v-model="form.display_name" maxlength="128" />
        </el-form-item>
        <el-form-item label="SIP 密码" :required="editingNumber === null">
          <el-input
            v-model="form.password"
            type="password"
            show-password
            autocomplete="new-password"
            :placeholder="editingNumber ? '留空表示保留原密码' : '输入 SIP 注册密码'"
          />
        </el-form-item>
        <el-form-item label="呼叫超时(s)">
          <el-input-number v-model="form.call_timeout" :min="1" :max="300" />
        </el-form-item>
        <el-form-item label="Context">
          <el-input v-model="form.user_context" placeholder="default" />
        </el-form-item>
        <el-form-item label="主叫显示名">
          <el-input v-model="form.caller_id_name" />
        </el-form-item>
        <el-form-item label="主叫号码">
          <el-input v-model="form.caller_id_number" />
        </el-form-item>
        <el-form-item label="启用">
          <el-switch v-model="form.enabled" />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="dialogVisible = false">取消</el-button>
        <el-button v-if="canSubmit" type="primary" :loading="submitting" @click="submit">保存</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.section {
  margin-bottom: 16px;
}

.header-actions {
  display: flex;
  gap: 8px;
}



</style>