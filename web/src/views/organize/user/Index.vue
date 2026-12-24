<script setup lang="ts">
defineOptions({ name: 'organize-user' })
import { computed, onMounted, reactive, ref } from 'vue'

import { useRefreshOnActivated } from '@/composables/useRefreshOnActivated'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Delete, EditPen, Plus, Refresh, Search } from '@element-plus/icons-vue'

import { listDepartmentOptions, listDeviceOptions, listRoleOptions } from '@/apis/options'
import { createUser, deleteUser, getUser, listUsers, updateUser, type UserListQuery } from '@/apis/users'
import type { DepartmentOptionItem, DeviceOptionItem, RoleOptionItem, User } from '@/apis/types'
import TablePagination from '@/components/TablePagination.vue'
import RowActionButton from '@/components/RowActionButton.vue'
import { usePagedList } from '@/composables/usePagedList'
import { useAuthStore } from '@/stores/auth'
import { runConfigWrite } from '@/utils/configMutation'
import { formatDateTime } from '@/utils/format'

interface DeptTreeNode extends DepartmentOptionItem {
  children: DeptTreeNode[]
}

const auth = useAuthStore()
const devices = ref<DeviceOptionItem[]>([])
const roles = ref<RoleOptionItem[]>([])
const departments = ref<DepartmentOptionItem[]>([])

const keyword = ref('')
const roleFilter = ref<number | undefined>(undefined)
const departmentFilter = ref<number | undefined>(undefined)
const includeChildren = ref(false)
const enabledFilter = ref('')

const {
  items: users,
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
} = usePagedList<User, UserListQuery>((query) => listUsers(query), {
  initialFilters: () => ({}),
  errorMessage: '加载用户列表失败',
  pageSize: 20,
})

const dialogVisible = ref(false)
const submitting = ref(false)
const editingId = ref<number | null>(null)
const canSubmit = computed(() =>
  editingId.value != null ? auth.canAction('organize.user.edit') : auth.canAction('organize.user.create'),
)
const form = reactive({
  username: '',
  password: '',
  display_name: '',
  role_id: undefined as number | undefined,
  department_id: undefined as number | undefined,
  primary_device_number: '',
  acd_enabled: false,
  enabled: true,
  revision: 0,
})

const deviceOptions = computed(() =>
  devices.value.filter(
    (device) =>
      device.enabled ||
      (form.primary_device_number !== '' && device.number === form.primary_device_number),
  ),
)

const departmentTree = computed<DeptTreeNode[]>(() => {
  const nodes = new Map<number, DeptTreeNode>()
  for (const dept of departments.value) {
    nodes.set(dept.id, { ...dept, children: [] })
  }
  const roots: DeptTreeNode[] = []
  for (const dept of departments.value) {
    const node = nodes.get(dept.id)
    if (!node) continue
    const parent = dept.parent_id ? nodes.get(dept.parent_id) : undefined
    if (parent) parent.children.push(node)
    else roots.push(node)
  }
  return roots
})

function resetForm(): void {
  editingId.value = null
  form.username = ''
  form.password = ''
  form.display_name = ''
  form.role_id = undefined
  form.department_id = undefined
  form.primary_device_number = ''
  form.acd_enabled = false
  form.enabled = true
  form.revision = 0
}

function openCreate(): void {
  resetForm()
  dialogVisible.value = true
}

function fillUser(user: User): void {
  editingId.value = user.id
  form.username = user.username
  form.password = ''
  form.display_name = user.display_name ?? ''
  form.role_id = user.role_id
  form.department_id = user.department_id
  form.primary_device_number = user.primary_device_number ?? ''
  form.acd_enabled = user.acd_enabled ?? false
  form.enabled = user.enabled
  form.revision = user.revision ?? 0
}

function openEdit(user: User): void {
  fillUser(user)
  dialogVisible.value = true
}

async function loadOptions(): Promise<void> {
  const [deviceResult, roleResult, departmentResult] = await Promise.allSettled([
    listDeviceOptions({ limit: 200 }),
    listRoleOptions({ limit: 200 }),
    listDepartmentOptions({ limit: 200 }),
  ])
  devices.value = deviceResult.status === 'fulfilled' ? deviceResult.value : []
  roles.value = roleResult.status === 'fulfilled' ? roleResult.value : []
  departments.value = departmentResult.status === 'fulfilled' ? departmentResult.value : []
}

function buildFilters(): UserListQuery {
  return {
    q: keyword.value.trim() || undefined,
    role_id: roleFilter.value || undefined,
    department_id: departmentFilter.value || undefined,
    include_children: departmentFilter.value ? includeChildren.value : undefined,
    enabled: enabledFilter.value === 'enabled' ? true : enabledFilter.value === 'disabled' ? false : undefined,
  }
}

function handleSearch(): void {
  void search(buildFilters())
}

function handleReset(): void {
  keyword.value = ''
  roleFilter.value = undefined
  departmentFilter.value = undefined
  includeChildren.value = false
  enabledFilter.value = ''
  void reset()
}

async function reloadCurrentUser(): Promise<void> {
  await load()
  if (editingId.value != null) {
    try {
      fillUser(await getUser(editingId.value))
    } catch {
      // keep current values
    }
  }
}

async function submit(): Promise<void> {
  if (!editingId.value && !form.username.trim()) {
    ElMessage.warning('请输入用户名')
    return
  }
  if (!form.role_id) {
    ElMessage.warning('请选择角色')
    return
  }
  if (!editingId.value && form.password.length < 8) {
    ElMessage.warning('密码长度需为 8–72 字节')
    return
  }
  if (editingId.value && form.password && form.password.length < 8) {
    ElMessage.warning('密码长度需为 8–72 字节')
    return
  }
  submitting.value = true
  try {
    const result = editingId.value
      ? await runConfigWrite(
          () =>
            updateUser(editingId.value as number, {
              display_name: form.display_name.trim(),
              ...(form.password ? { password: form.password } : {}),
              role_id: form.role_id,
              department_id: form.department_id ?? null,
              primary_device_number: form.primary_device_number.trim(),
              acd_enabled: form.acd_enabled,
              enabled: form.enabled,
              revision: form.revision,
            }),
          {
            successMessage: '用户已保存',
            fallbackError: '保存用户失败',
            conflictMessage: '该用户已被其他人修改。加载最新数据会覆盖当前未保存的内容。',
            onConflict: reloadCurrentUser,
          },
        )
      : await runConfigWrite(
          () =>
            createUser({
              username: form.username.trim(),
              password: form.password,
              display_name: form.display_name.trim(),
              role_id: form.role_id as number,
              department_id: form.department_id ?? null,
              primary_device_number: form.primary_device_number.trim(),
              acd_enabled: form.acd_enabled,
              enabled: form.enabled,
            }),
          {
            successMessage: '用户已创建',
            fallbackError: '创建用户失败',
            onConflict: load,
          },
        )
    if (result.outcome === 'saved') {
      dialogVisible.value = false
      if (editingId.value != null) await load()
      else handleReset()
    }
  } finally {
    submitting.value = false
  }
}

async function handleDelete(user: User): Promise<void> {
  const name = user.display_name || user.username
  try {
    await ElMessageBox.confirm(
      `确认删除用户 ${name}？其会话会被撤销。`,
      '删除用户',
      { type: 'warning', confirmButtonText: '删除', cancelButtonText: '取消' },
    )
  } catch {
    return
  }
  const result = await runConfigWrite(() => deleteUser(user.id), {
    successMessage: '用户已删除',
    fallbackError: '删除用户失败',
    onConflict: load,
  })
  if (result.outcome === 'saved') await afterDelete()
}

onMounted(() => {
  void load()
  void loadOptions()
})

useRefreshOnActivated(() => {
  void load()
  void loadOptions()
})
</script>

<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">用户管理</h2>
      <div class="header-actions">
        <el-button :loading="loading" :icon="Refresh" @click="load">刷新</el-button>
        <el-button
          v-if="auth.canAction('organize.user.create')"
          type="primary"
          :icon="Plus"
          @click="openCreate"
        >
          新增用户
        </el-button>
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
        <label class="filter-field">
          <span class="filter-field__label">关键字</span>
          <el-input v-model="keyword" placeholder="搜索用户名 / 显示名 / 分机" clearable class="filter-input">
            <template #prefix><el-icon><Search /></el-icon></template>
          </el-input>
        </label>
        <label class="filter-field">
          <span class="filter-field__label">角色</span>
          <el-select v-model="roleFilter" placeholder="角色" clearable class="filter-select">
            <el-option v-for="role in roles" :key="role.value" :label="role.name" :value="role.value" />
          </el-select>
        </label>
        <label class="filter-field">
          <span class="filter-field__label">部门</span>
          <el-tree-select
            v-model="departmentFilter"
            :data="departmentTree"
            :props="{ value: 'value', label: 'label', children: 'children' }"
            node-key="value"
            placeholder="部门"
            clearable
            class="filter-select"
          />
        </label>
        <el-checkbox v-if="departmentFilter" v-model="includeChildren" class="filter-checkbox">
          包含子部门
        </el-checkbox>
        <label class="filter-field">
          <span class="filter-field__label">启用状态</span>
          <el-select v-model="enabledFilter" placeholder="启用状态" clearable class="filter-select">
            <el-option label="已启用" value="enabled" />
            <el-option label="已禁用" value="disabled" />
          </el-select>
        </label>
        <el-button type="primary" :icon="Search" @click="handleSearch">查询</el-button>
        <el-button @click="handleReset">重置</el-button>
      </div>

      <el-table border :data="users" v-loading="loading" empty-text="暂无用户">
        <el-table-column prop="id" label="ID" width="70" />
        <el-table-column prop="username" label="用户名" min-width="130" />
        <el-table-column prop="display_name" label="显示名" min-width="130" />
        <el-table-column label="部门" min-width="120">
          <template #default="{ row }">{{ row.department?.name || '-' }}</template>
        </el-table-column>
        <el-table-column label="角色" min-width="110">
          <template #default="{ row }">{{ row.role?.name || row.role?.code || '-' }}</template>
        </el-table-column>
        <el-table-column label="绑定分机" width="120">
          <template #default="{ row }">{{ row.primary_device_number || '-' }}</template>
        </el-table-column>
        <el-table-column label="ACD" width="80">
          <template #default="{ row }">
            <el-tag size="small" :type="row.acd_enabled ? 'success' : 'info'">
              {{ row.acd_enabled ? '启用' : '关闭' }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="状态" width="80">
          <template #default="{ row }">
            <el-tag size="small" :type="row.enabled ? 'success' : 'danger'">
              {{ row.enabled ? '启用' : '禁用' }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="最近登录" width="160">
          <template #default="{ row }">{{ formatDateTime(row.last_login_at) }}</template>
        </el-table-column>
        <el-table-column label="操作" width="100" fixed="right">
          <template #default="{ row }">
            <RowActionButton
              v-if="auth.canAction('organize.user.edit')"
              :icon="EditPen"
              label="编辑"
              @click="openEdit(row)"
            />
            <RowActionButton
              v-if="auth.canAction('organize.user.delete')"
              :icon="Delete"
              label="删除"
              type="danger"
              @click="handleDelete(row)"
            />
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
      :title="editingId ? '编辑用户' : '新增用户'"
      width="540px"
      destroy-on-close
    >
      <el-form label-width="100px" @submit.prevent="submit">
        <el-form-item label="用户名" required>
          <el-input
            v-model="form.username"
            :disabled="editingId !== null"
            placeholder="字母、数字、_.@+-，最长 64"
          />
        </el-form-item>
        <el-form-item label="密码" :required="editingId === null">
          <el-input
            v-model="form.password"
            type="password"
            show-password
            autocomplete="new-password"
            :placeholder="editingId ? '留空表示不修改密码' : '8–72 字节'"
          />
        </el-form-item>
        <el-form-item label="显示名">
          <el-input v-model="form.display_name" maxlength="128" />
        </el-form-item>
        <el-form-item label="角色" required>
          <el-select v-model="form.role_id" filterable class="full-width" placeholder="请选择角色">
            <el-option
              v-for="role in roles"
              :key="role.value"
              :label="`${role.name} (${role.code})`"
              :value="role.value"
            />
          </el-select>
        </el-form-item>
        <el-form-item label="部门">
          <el-tree-select
            v-model="form.department_id"
            :data="departmentTree"
            :props="{ value: 'value', label: 'label', children: 'children' }"
            node-key="value"
            check-strictly
            clearable
            placeholder="不归属部门"
            class="full-width"
          />
        </el-form-item>
        <el-form-item label="绑定分机">
          <el-select v-model="form.primary_device_number" clearable filterable class="full-width" placeholder="不绑定">
            <el-option
              v-for="device in deviceOptions"
              :key="device.number"
              :label="`${device.number}${device.display_name ? ` (${device.display_name})` : ''}`"
              :value="device.number"
            />
          </el-select>
        </el-form-item>
        <el-form-item label="ACD 坐席">
          <el-switch v-model="form.acd_enabled" />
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
.section { margin-bottom: 16px; }
.header-actions { display: flex; gap: 8px; }
.filters { display: flex; flex-wrap: wrap; align-items: flex-end; gap: 12px; margin-bottom: 16px; }
.filter-field { display: flex; flex-direction: column; gap: 4px; }
.filter-field__label { font-size: 12px; color: var(--oc-text-3); }
.filter-input, .filter-select { width: 180px; }
.filter-checkbox { margin-bottom: 6px; }
.full-width { width: 100%; }
</style>
