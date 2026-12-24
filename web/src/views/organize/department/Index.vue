<script setup lang="ts">
defineOptions({ name: 'organize-department' })
import { computed, onMounted, reactive, ref } from 'vue'

import { useRefreshOnActivated } from '@/composables/useRefreshOnActivated'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Delete, EditPen, Plus, Refresh, Search } from '@element-plus/icons-vue'

import {
  createDepartment,
  deleteDepartment,
  listDepartments,
  updateDepartment,
} from '@/apis/departments'
import type { Department } from '@/apis/types'
import RowActionButton from '@/components/RowActionButton.vue'
import { useAuthStore } from '@/stores/auth'
import { runConfigWrite } from '@/utils/configMutation'

interface DeptRow extends Department {
  children?: DeptRow[]
}

const auth = useAuthStore()
const departments = ref<Department[]>([])
const loading = ref(false)
const errorMessage = ref('')
const keyword = ref('')

const dialogVisible = ref(false)
const submitting = ref(false)
const editingId = ref<number | null>(null)
const canSubmit = computed(() =>
  editingId.value != null ? auth.canAction('organize.department.edit') : auth.canAction('organize.department.create'),
)
const form = reactive({
  parent_id: undefined as number | undefined,
  name: '',
  sort: 0,
  revision: 0,
})

const treeRows = computed<DeptRow[]>(() => {
  const nodes = new Map<number, DeptRow>()
  for (const dept of departments.value) nodes.set(dept.id, { ...dept, children: [] })
  const roots: DeptRow[] = []
  for (const dept of departments.value) {
    const node = nodes.get(dept.id)
    if (!node) continue
    const parent = dept.parent_id ? nodes.get(dept.parent_id) : undefined
    if (parent) parent.children?.push(node)
    else roots.push(node)
  }
  const term = keyword.value.trim().toLowerCase()
  if (!term) return roots
  function filterNode(node: DeptRow): DeptRow | null {
    const children = (node.children ?? [])
      .map(filterNode)
      .filter((item): item is DeptRow => item !== null)
    if (node.name.toLowerCase().includes(term) || children.length > 0) {
      return { ...node, children }
    }
    return null
  }
  return roots.map(filterNode).filter((item): item is DeptRow => item !== null)
})

const parentOptions = computed<DeptRow[]>(() => {
  const exclude = editingId.value ? departments.value.find((dept) => dept.id === editingId.value) : undefined
  const allowed = new Set<number>()
  const nodes = new Map<number, DeptRow>()
  for (const dept of departments.value) {
    if (exclude && (dept.id === exclude.id || dept.path.startsWith(`${exclude.path}`))) continue
    allowed.add(dept.id)
    nodes.set(dept.id, { ...dept, children: [] })
  }
  const roots: DeptRow[] = []
  for (const dept of departments.value) {
    if (!allowed.has(dept.id)) continue
    const node = nodes.get(dept.id)
    if (!node) continue
    const parent = dept.parent_id ? nodes.get(dept.parent_id) : undefined
    if (parent) parent.children?.push(node)
    else roots.push(node)
  }
  return roots
})

async function load(): Promise<void> {
  loading.value = true
  errorMessage.value = ''
  try {
    departments.value = await listDepartments()
  } catch (error) {
    errorMessage.value = error instanceof Error ? error.message : '加载部门失败'
  } finally {
    loading.value = false
  }
}

function resetForm(): void {
  editingId.value = null
  form.parent_id = undefined
  form.name = ''
  form.sort = 0
  form.revision = 0
}

function openCreate(parent?: Department): void {
  resetForm()
  form.parent_id = parent?.id
  form.sort = parent ? departments.value.filter((d) => d.parent_id === parent.id).length * 10 : departments.value.filter((d) => !d.parent_id).length * 10
  dialogVisible.value = true
}

function openEdit(dept: Department): void {
  editingId.value = dept.id
  form.parent_id = dept.parent_id
  form.name = dept.name
  form.sort = dept.sort
  form.revision = dept.revision
  dialogVisible.value = true
}

async function reloadCurrent(): Promise<void> {
  await load()
  if (editingId.value) {
    const current = departments.value.find((dept) => dept.id === editingId.value)
    if (current) openEdit(current)
  }
}

async function submit(): Promise<void> {
  const name = form.name.trim()
  if (!name) {
    ElMessage.warning('请输入部门名称')
    return
  }
  submitting.value = true
  try {
    const result = editingId.value
      ? await runConfigWrite(
          () =>
            updateDepartment(editingId.value as number, {
              parent_id: form.parent_id ?? null,
              name,
              sort: form.sort,
              revision: form.revision,
            }),
          {
            successMessage: '部门已保存',
            fallbackError: '保存部门失败',
            onConflict: reloadCurrent,
          },
        )
      : await runConfigWrite(
          () =>
            createDepartment({
              parent_id: form.parent_id ?? null,
              name,
              sort: form.sort,
            }),
          { successMessage: '部门已创建', fallbackError: '创建部门失败', onConflict: load },
        )
    if (result.outcome === 'saved') {
      dialogVisible.value = false
      await load()
    }
  } finally {
    submitting.value = false
  }
}

async function handleDelete(dept: Department): Promise<void> {
  try {
    await ElMessageBox.confirm(`确认删除部门“${dept.name}”？`, '删除部门', {
      type: 'warning',
      confirmButtonText: '删除',
      cancelButtonText: '取消',
    })
  } catch {
    return
  }
  const result = await runConfigWrite(() => deleteDepartment(dept.id), {
    successMessage: '部门已删除',
    fallbackError: '删除部门失败',
    onConflict: load,
  })
  if (result.outcome === 'saved') await load()
}

onMounted(load)
useRefreshOnActivated(load)
</script>

<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">部门管理</h2>
      <div class="header-actions">
        <el-input v-model="keyword" placeholder="搜索部门" clearable :prefix-icon="Search" class="search-input" />
        <el-button :loading="loading" :icon="Refresh" @click="load">刷新</el-button>
        <el-button
          v-if="auth.canAction('organize.department.create')"
          type="primary"
          :icon="Plus"
          @click="openCreate()"
        >
          新增部门
        </el-button>
      </div>
    </div>
    <el-alert v-if="errorMessage" :title="errorMessage" type="warning" show-icon :closable="false" class="section" />
    <el-card shadow="never">
      <el-table
        :data="treeRows"
        row-key="id"
        default-expand-all
        border
        v-loading="loading"
        empty-text="暂无部门"
        :tree-props="{ children: 'children' }"
      >
        <el-table-column prop="name" label="部门" min-width="220" />
        <el-table-column label="上级部门" min-width="160">
          <template #default="{ row }">
            {{ departments.find((dept) => dept.id === row.parent_id)?.name || '-' }}
          </template>
        </el-table-column>
        <el-table-column prop="sort" label="排序" width="80" />
        <el-table-column prop="user_count" label="用户数" width="90" />
        <el-table-column label="操作" width="220" fixed="right">
          <template #default="{ row }">
            <el-button
              v-if="auth.canAction('organize.department.create')"
              link
              type="primary"
              size="small"
              @click="openCreate(row)"
            >
              新增子部门
            </el-button>
            <RowActionButton
              v-if="auth.canAction('organize.department.edit')"
              :icon="EditPen"
              label="编辑"
              @click="openEdit(row)"
            />
            <RowActionButton
              v-if="auth.canAction('organize.department.delete')"
              :icon="Delete"
              label="删除"
              type="danger"
              @click="handleDelete(row)"
            />
          </template>
        </el-table-column>
      </el-table>
    </el-card>

    <el-dialog v-model="dialogVisible" :title="editingId ? '编辑部门' : '新增部门'" width="480px" destroy-on-close>
      <el-form label-width="90px" @submit.prevent="submit">
        <el-form-item label="上级部门">
          <el-tree-select
            v-model="form.parent_id"
            :data="parentOptions"
            :props="{ value: 'id', label: 'name', children: 'children' }"
            node-key="id"
            check-strictly
            clearable
            placeholder="无上级部门"
            class="full-width"
          />
        </el-form-item>
        <el-form-item label="名称" required>
          <el-input v-model="form.name" maxlength="128" />
        </el-form-item>
        <el-form-item label="排序">
          <el-input-number v-model="form.sort" :min="0" :max="999999" controls-position="right" />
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
.header-actions { display: flex; align-items: center; gap: 8px; }
.search-input { width: 200px; }
.full-width { width: 100%; }
</style>
