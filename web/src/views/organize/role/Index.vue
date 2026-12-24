<script setup lang="ts">
defineOptions({ name: 'organize-role' })
import { computed, onMounted, reactive, ref } from 'vue'

import { ElMessage, ElMessageBox } from 'element-plus'
import { Delete, EditPen, Plus, Refresh, Search } from '@element-plus/icons-vue'

import { createRole, deleteRole, getRole, listRoles, updateRole, type RoleListQuery } from '@/apis/roles'
import type { Role } from '@/apis/types'
import TablePagination from '@/components/TablePagination.vue'
import RowActionButton from '@/components/RowActionButton.vue'
import { usePagedList } from '@/composables/usePagedList'
import { useRefreshOnActivated } from '@/composables/useRefreshOnActivated'
import { AUTHZ_ACTIONS, AUTHZ_GROUPS, AUTHZ_PAGES, type AuthzAction, type AuthzPage } from '@/generated/authzCatalog'
import { useAuthStore } from '@/stores/auth'
import { runConfigWrite } from '@/utils/configMutation'

interface PermissionGroupView {
  key: string
  title: string
  pages: AuthzPage[]
  actions: AuthzAction[]
}

const auth = useAuthStore()
const keyword = ref('')

const {
  items: roles,
  total,
  page,
  pageSize,
  loading,
  errorMessage,
  load,
  search,
  setPage,
  setPageSize,
  afterDelete,
} = usePagedList<Role, RoleListQuery>((query) => listRoles(query), {
  initialFilters: () => ({}),
  errorMessage: '加载角色列表失败',
  pageSize: 20,
})

const dialogVisible = ref(false)
const submitting = ref(false)
const loadingDetail = ref(false)
const editingId = ref<number | null>(null)
const canSubmit = computed(() =>
  editingId.value != null ? auth.canAction('organize.role.edit') : auth.canAction('organize.role.create'),
)
const selected = ref<string[]>([])
const form = reactive({
  code: '',
  name: '',
  description: '',
  revision: 0,
})

const allViews = new Set(AUTHZ_PAGES.map((item) => item.view))

const permissionGroups = computed<PermissionGroupView[]>(() => {
  const seenActions = new Set<string>()
  return AUTHZ_GROUPS.map((group) => {
    const pages = AUTHZ_PAGES.filter((item) => item.group === group.key)
    const pageSet = new Set(pages.map((item) => item.path))
    const actions: AuthzAction[] = []
    for (const action of AUTHZ_ACTIONS) {
      if (seenActions.has(action.code)) continue
      if (action.pages.some((path) => pageSet.has(path))) {
        actions.push(action)
        seenActions.add(action.code)
      }
    }
    return { key: group.key, title: group.title, pages, actions }
  }).filter((group) => group.pages.length > 0)
})

const pageTitleByPath = computed(() => {
  const map = new Map<string, string>()
  for (const page of AUTHZ_PAGES) map.set(page.path, page.title)
  return map
})

function resetForm(): void {
  editingId.value = null
  form.code = ''
  form.name = ''
  form.description = ''
  form.revision = 0
  selected.value = []
}

function toggleInList(list: string[], code: string, checked: boolean): string[] {
  const next = new Set(list)
  if (checked) next.add(code)
  else next.delete(code)
  return [...next]
}

function checked(code: string): boolean {
  return selected.value.includes(code)
}

function togglePageView(page: AuthzPage, value: string | number | boolean): void {
  const on = Boolean(value)
  let next = toggleInList(selected.value, page.view, on)
  if (!on) {
    for (const action of AUTHZ_ACTIONS) {
      if (!next.includes(action.code)) continue
      const hasEntryView = action.pages.some((path) => {
        const view = AUTHZ_PAGES.find((item) => item.path === path)?.view
        return view ? next.includes(view) : false
      })
      if (!hasEntryView) next = next.filter((code) => code !== action.code)
    }
  }
  selected.value = next
}

function toggleAction(action: AuthzAction, value: string | number | boolean): void {
  const on = Boolean(value)
  let next = toggleInList(selected.value, action.code, on)
  if (on) {
    for (const path of action.pages) {
      const view = AUTHZ_PAGES.find((item) => item.path === path)?.view
      if (view) next = toggleInList(next, view, true)
    }
  }
  selected.value = next
}

function actionPageTitles(action: AuthzAction): string {
  return action.pages.map((path) => pageTitleByPath.value.get(path) ?? path).join('、')
}

async function openCreate(): Promise<void> {
  resetForm()
  dialogVisible.value = true
}

async function openEdit(role: Role): Promise<void> {
  resetForm()
  editingId.value = role.id
  dialogVisible.value = true
  loadingDetail.value = true
  try {
    const detail = await getRole(role.id)
    form.code = detail.code
    form.name = detail.name
    form.description = detail.description ?? ''
    form.revision = detail.revision
    selected.value = [...(detail.permissions ?? [])]
  } catch (error) {
    ElMessage.error(error instanceof Error ? error.message : '加载角色权限失败')
    dialogVisible.value = false
  } finally {
    loadingDetail.value = false
  }
}

async function reloadCurrentRole(): Promise<void> {
  await load()
  if (editingId.value) {
    const role = roles.value.find((item) => item.id === editingId.value)
    if (role) await openEdit(role)
  }
}

async function submit(): Promise<void> {
  const code = form.code.trim().toLowerCase()
  const name = form.name.trim()
  if (!/^[a-z][a-z0-9_-]{1,63}$/.test(code)) {
    ElMessage.warning('角色标识需以小写字母开头，仅含小写字母、数字、_、-，2–64 位')
    return
  }
  if (!name) {
    ElMessage.warning('请输入角色名称')
    return
  }
  const hasView = selected.value.some((permission) => allViews.has(permission))
  if (!hasView) {
    ElMessage.warning('至少需要勾选一个页面的查看权限')
    return
  }
  submitting.value = true
  try {
    const payload = {
      code,
      name,
      description: form.description.trim(),
      permissions: selected.value,
    }
    const result = editingId.value
      ? await runConfigWrite(
          () => updateRole(editingId.value as number, { ...payload, revision: form.revision }),
          {
            successMessage: '角色已保存',
            fallbackError: '保存角色失败',
            conflictMessage: '该角色已被其他人修改。加载最新数据会覆盖当前未保存的内容。',
            onConflict: reloadCurrentRole,
          },
        )
      : await runConfigWrite(() => createRole(payload), {
          successMessage: '角色已创建',
          fallbackError: '创建角色失败',
          onConflict: load,
        })
    if (result.outcome === 'saved') {
      const roleId = editingId.value
      dialogVisible.value = false
      await load()
      if (roleId === auth.user?.role_id) {
        await auth.refreshMe().catch(() => undefined)
      }
    }
  } finally {
    submitting.value = false
  }
}

async function handleDelete(role: Role): Promise<void> {
  try {
    await ElMessageBox.confirm(
      `确认删除角色“${role.name}”${role.user_count > 0 ? `（当前有 ${role.user_count} 个用户）` : ''}？`,
      '删除角色',
      { type: 'warning', confirmButtonText: '删除', cancelButtonText: '取消' },
    )
  } catch {
    return
  }
  const result = await runConfigWrite(() => deleteRole(role.id), {
    successMessage: '角色已删除',
    fallbackError: '删除角色失败',
    onConflict: load,
  })
  if (result.outcome === 'saved') await afterDelete()
}

function handleSearch(): void {
  void search({ q: keyword.value.trim() || undefined })
}

onMounted(() => void load())
useRefreshOnActivated(() => void load())
</script>

<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">角色管理</h2>
      <div class="header-actions">
        <el-input v-model="keyword" placeholder="搜索角色名称 / 标识" clearable :prefix-icon="Search" class="search-input" @keyup.enter="handleSearch" />
        <el-button :loading="loading" :icon="Refresh" @click="load">刷新</el-button>
        <el-button
          v-if="auth.canAction('organize.role.create')"
          type="primary"
          :icon="Plus"
          @click="openCreate"
        >
          新增角色
        </el-button>
      </div>
    </div>

    <el-alert v-if="errorMessage" :title="errorMessage" type="warning" show-icon :closable="false" class="section" />

    <el-card shadow="never">
      <el-table border :data="roles" v-loading="loading" empty-text="暂无角色">
        <el-table-column prop="name" label="角色名称" min-width="150" />
        <el-table-column prop="code" label="标识" min-width="130" />
        <el-table-column prop="description" label="说明" min-width="220" />
        <el-table-column prop="user_count" label="用户数" width="90" />
        <el-table-column label="操作" width="100" fixed="right">
          <template #default="{ row }">
            <RowActionButton
              v-if="auth.canAction('organize.role.edit')"
              :icon="EditPen"
              label="编辑"
              @click="openEdit(row)"
            />
            <RowActionButton
              v-if="auth.canAction('organize.role.delete')"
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
      :title="editingId ? '编辑角色' : '新增角色'"
      width="920px"
      destroy-on-close
      :close-on-click-modal="false"
    >
      <el-form label-width="90px" @submit.prevent="submit">
        <el-form-item label="标识" required>
          <el-input v-model="form.code" placeholder="例如 dispatcher" maxlength="64" />
        </el-form-item>
        <el-form-item label="名称" required>
          <el-input v-model="form.name" maxlength="128" />
        </el-form-item>
        <el-form-item label="说明">
          <el-input v-model="form.description" type="textarea" :rows="2" maxlength="512" show-word-limit />
        </el-form-item>
      </el-form>

      <div v-loading="loadingDetail" class="permission-matrix">
        <div v-for="group in permissionGroups" :key="group.key" class="permission-group">
          <div class="permission-group-title">{{ group.title }}</div>
          <div class="permission-section">
            <div class="permission-section-label">页面访问</div>
            <div class="permission-grid">
              <el-checkbox
                v-for="page in group.pages"
                :key="page.view"
                :model-value="checked(page.view)"
                @update:model-value="(value: string | number | boolean) => togglePageView(page, value)"
              >
                {{ page.title }}
                <span class="permission-code">{{ page.view }}</span>
              </el-checkbox>
            </div>
          </div>
          <div v-if="group.actions.length > 0" class="permission-section">
            <div class="permission-section-label">操作权限</div>
            <div class="permission-list">
              <div v-for="action in group.actions" :key="action.code" class="permission-row">
                <el-checkbox
                  :model-value="checked(action.code)"
                  @update:model-value="(value: string | number | boolean) => toggleAction(action, value)"
                >
                  {{ action.label }}
                </el-checkbox>
                <span class="permission-code">{{ action.code }}</span>
                <el-tooltip :content="action.description" placement="top">
                  <span class="permission-pages">适用于：{{ actionPageTitles(action) }}</span>
                </el-tooltip>
              </div>
            </div>
          </div>
        </div>
      </div>

      <template #footer>
        <el-button @click="dialogVisible = false">取消</el-button>
        <el-button v-if="canSubmit" type="primary" :loading="submitting" @click="submit">保存</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.section { margin-bottom: 16px; }
.header-actions { display: flex; align-items: center; gap: 8px; }
.search-input { width: 240px; }
.permission-matrix { max-height: 55vh; overflow: auto; padding-right: 4px; }
.permission-group { border: 1px solid var(--el-border-color-lighter); border-radius: 6px; padding: 12px; margin-bottom: 12px; }
.permission-group-title { font-weight: 600; margin-bottom: 10px; }
.permission-section { margin-bottom: 12px; }
.permission-section-label { font-size: 12px; color: var(--oc-text-3); margin-bottom: 6px; }
.permission-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(220px, 1fr)); gap: 4px 12px; }
.permission-list { display: flex; flex-direction: column; gap: 4px; }
.permission-row { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
.permission-code { font-size: 11px; color: var(--oc-text-3); font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; }
.permission-pages { font-size: 12px; color: var(--oc-text-3); }
</style>
