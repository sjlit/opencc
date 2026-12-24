<script setup lang="ts">
defineOptions({ name: 'route-outbound' })

import { useAuthStore } from '@/stores/auth'

const auth = useAuthStore()
import { computed, onMounted, reactive, ref } from 'vue'

import { useRefreshOnActivated } from '@/composables/useRefreshOnActivated'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Delete, EditPen, Plus, Refresh, Search } from '@element-plus/icons-vue'

import { listTrunkOptions } from '@/apis/options'
import {
  createOutboundRoute,
  deleteOutboundRoute,
  getOutboundRoute,
  listOutboundRoutes,
  updateOutboundRoute,
  type OutboundRouteListQuery,
} from '@/apis/routes'
import type { OutboundRoute, TrunkOptionItem } from '@/apis/types'
import TablePagination from '@/components/TablePagination.vue'
import RowActionButton from '@/components/RowActionButton.vue'
import { usePagedList } from '@/composables/usePagedList'
import { runConfigWrite } from '@/utils/configMutation'
import { formatDateTime } from '@/utils/format'

const keyword = ref('')
const enabledFilter = ref('')
const trunks = ref<TrunkOptionItem[]>([])

const {
  items: routes,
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
} = usePagedList<OutboundRoute, OutboundRouteListQuery>((query) => listOutboundRoutes(query), {
  initialFilters: () => ({}),
  errorMessage: '加载呼出路由失败',
  pageSize: 20,
})

const dialogVisible = ref(false)
const submitting = ref(false)
const editingName = ref<string | null>(null)
const canSubmit = computed(() =>
  editingName.value ? auth.canAction('route.outbound.edit') : auth.canAction('route.outbound.create'),
)
const form = reactive({
  name: '',
  priority: 10,
  match_prefix: '',
  strip_digits: 0,
  prepend: '',
  trunk_name: '',
  caller_id_mode: 'trunk',
  caller_id_number: '',
  enabled: true,
  revision: 0,
})

const enabledTrunks = computed(() => trunks.value.filter((trunk) => trunk.enabled))

async function loadTrunks(): Promise<void> {
  try {
    trunks.value = await listTrunkOptions({ limit: 200 })
  } catch {
    trunks.value = []
  }
}

function buildFilters(): OutboundRouteListQuery {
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

function resetForm(): void {
  editingName.value = null
  form.name = ''
  form.priority = 10
  form.match_prefix = ''
  form.strip_digits = 0
  form.prepend = ''
  form.trunk_name = ''
  form.caller_id_mode = 'trunk'
  form.caller_id_number = ''
  form.enabled = true
  form.revision = 0
}

function fillRoute(route: OutboundRoute): void {
  editingName.value = route.name
  form.name = route.name
  form.priority = route.priority
  form.match_prefix = route.match_prefix
  form.strip_digits = route.strip_digits
  form.prepend = route.prepend ?? ''
  form.trunk_name = route.trunk_name
  form.caller_id_mode = route.caller_id_mode || 'trunk'
  form.caller_id_number = route.caller_id_number ?? ''
  form.enabled = route.enabled
  form.revision = route.revision
}

function openCreate(): void {
  resetForm()
  dialogVisible.value = true
}

function openEdit(route: OutboundRoute): void {
  fillRoute(route)
  dialogVisible.value = true
}

async function reloadCurrentRoute(): Promise<void> {
  await load()
  if (editingName.value) {
    try {
      fillRoute(await getOutboundRoute(editingName.value))
    } catch {
      // keep current dialog values
    }
  }
}

async function submit(): Promise<void> {
  const name = form.name.trim()
  if (!name) {
    ElMessage.warning('请输入路由名称')
    return
  }
  if (!form.trunk_name) {
    ElMessage.warning('请选择 Trunk')
    return
  }
  if (form.caller_id_mode === 'custom' && !form.caller_id_number.trim()) {
    ElMessage.warning('自定义主叫模式需要填写主叫号码')
    return
  }
  const body = {
    name,
    priority: form.priority,
    match_prefix: form.match_prefix.trim(),
    strip_digits: form.strip_digits,
    prepend: form.prepend.trim(),
    trunk_name: form.trunk_name,
    caller_id_mode: form.caller_id_mode,
    caller_id_number: form.caller_id_mode === 'custom' ? form.caller_id_number.trim() : '',
    enabled: form.enabled,
  }
  submitting.value = true
  try {
    const result = editingName.value
      ? await runConfigWrite(
          () => updateOutboundRoute(editingName.value as string, { ...body, revision: form.revision }),
          {
            successMessage: '呼出路由已保存',
            fallbackError: '保存呼出路由失败',
            conflictMessage: '该路由已被其他人修改。加载最新数据会覆盖当前未保存的内容。',
            onConflict: reloadCurrentRoute,
          },
        )
      : await runConfigWrite(() => createOutboundRoute(body), {
          successMessage: '呼出路由已创建',
          fallbackError: '创建呼出路由失败',
          onConflict: load,
        })
    if (result.outcome === 'saved') {
      dialogVisible.value = false
      if (editingName.value) await load()
      else handleReset()
    }
  } finally {
    submitting.value = false
  }
}

async function handleDelete(route: OutboundRoute): Promise<void> {
  try {
    await ElMessageBox.confirm(`确认删除呼出路由 ${route.name}？`, '删除呼出路由', {
      type: 'warning',
      confirmButtonText: '删除',
      cancelButtonText: '取消',
    })
  } catch {
    return
  }
  const result = await runConfigWrite(() => deleteOutboundRoute(route.name), {
    successMessage: '呼出路由已删除',
    fallbackError: '删除呼出路由失败',
    onConflict: load,
  })
  if (result.outcome === 'saved') await afterDelete()
}

function callerIDModeLabel(mode?: string): string {
  switch (mode) {
    case 'trunk':
      return '跟随 Trunk'
    case 'device':
      return '使用分机主叫'
    case 'custom':
      return '自定义号码'
    default:
      return mode || '-'
  }
}

onMounted(() => {
  void load()
  void loadTrunks()
})

useRefreshOnActivated(() => {
  void load()
  void loadTrunks()
})
</script>

<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">呼出路由</h2>
      <div class="header-actions">
        <el-button :loading="loading" :icon="Refresh" @click="load">刷新</el-button>
        <el-button v-if="auth.canAction('route.outbound.create')" type="primary" :icon="Plus" @click="openCreate">新增路由</el-button>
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
        <label class="filter-field"><span class="filter-field__label">关键字</span><el-input v-model="keyword" placeholder="搜索名称 / 前缀 / Trunk" clearable class="filter-input">
          <template #prefix><el-icon><Search /></el-icon></template>
        </el-input></label>
        <label class="filter-field"><span class="filter-field__label">启用状态</span><el-select v-model="enabledFilter" placeholder="启用状态" clearable class="filter-select">
          <el-option label="已启用" value="enabled" />
          <el-option label="已禁用" value="disabled" />
        </el-select></label>
        <el-button type="primary" :icon="Search" @click="handleSearch">查询</el-button>
        <el-button @click="handleReset">重置</el-button>
      </div>
      <el-table border :data="routes" v-loading="loading" empty-text="暂无呼出路由">
        <el-table-column prop="name" label="名称" min-width="130" />
        <el-table-column prop="priority" label="优先级" width="80" />
        <el-table-column prop="match_prefix" label="匹配前缀" width="120" />
        <el-table-column prop="strip_digits" label="去掉位数" width="90" />
        <el-table-column prop="prepend" label="前置号码" width="100" />
        <el-table-column prop="trunk_name" label="Trunk" width="140" />
        <el-table-column label="主叫模式" width="140">
          <template #default="{ row }">
            {{ callerIDModeLabel(row.caller_id_mode) }}
            <div v-if="row.caller_id_mode === 'custom'" class="muted">{{ row.caller_id_number }}</div>
          </template>
        </el-table-column>
        <el-table-column label="状态" width="80">
          <template #default="{ row }">
            <el-tag size="small" :type="row.enabled ? 'success' : 'danger'">
              {{ row.enabled ? '启用' : '禁用' }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="更新时间" width="160">
          <template #default="{ row }">{{ formatDateTime(row.updated_at) }}</template>
        </el-table-column>
        <el-table-column label="操作" width="80" fixed="right">
          <template #default="{ row }">
            <RowActionButton v-if="auth.canAction('route.outbound.edit')" :icon="EditPen" label="编辑" @click="openEdit(row)" />
            <RowActionButton v-if="auth.canAction('route.outbound.delete')" :icon="Delete" label="删除" type="danger" @click="handleDelete(row)" />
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
      :title="editingName ? `编辑呼出路由 ${editingName}` : '新增呼出路由'"
      width="620px"
      destroy-on-close
    >
      <el-form label-width="120px" @submit.prevent="submit">
        <el-row :gutter="16">
          <el-col :span="12">
            <el-form-item label="名称" required>
              <el-input v-model="form.name" :disabled="editingName !== null" />
            </el-form-item>
          </el-col>
          <el-col :span="12">
            <el-form-item label="优先级">
              <el-input-number v-model="form.priority" :min="0" :max="10000" />
            </el-form-item>
          </el-col>
          <el-col :span="12">
            <el-form-item label="匹配前缀">
              <el-input v-model="form.match_prefix" placeholder="例如 9" />
            </el-form-item>
          </el-col>
          <el-col :span="12">
            <el-form-item label="去掉位数">
              <el-input-number v-model="form.strip_digits" :min="0" :max="32" />
            </el-form-item>
          </el-col>
          <el-col :span="12">
            <el-form-item label="前置号码">
              <el-input v-model="form.prepend" placeholder="可选" />
            </el-form-item>
          </el-col>
          <el-col :span="12">
            <el-form-item label="Trunk" required>
              <el-select v-model="form.trunk_name" filterable class="full-width" placeholder="选择 Trunk">
                <el-option
                  v-for="trunk in enabledTrunks"
                  :key="trunk.value"
                  :label="trunk.label"
                  :value="trunk.value"
                />
              </el-select>
            </el-form-item>
          </el-col>
          <el-col :span="12">
            <el-form-item label="主叫模式">
              <el-select v-model="form.caller_id_mode" class="full-width">
                <el-option label="跟随 Trunk" value="trunk" />
                <el-option label="使用分机主叫" value="device" />
                <el-option label="自定义号码" value="custom" />
              </el-select>
            </el-form-item>
          </el-col>
          <el-col v-if="form.caller_id_mode === 'custom'" :span="12">
            <el-form-item label="主叫号码" required>
              <el-input v-model="form.caller_id_number" />
            </el-form-item>
          </el-col>
          <el-col :span="12">
            <el-form-item label="启用">
              <el-switch v-model="form.enabled" />
            </el-form-item>
          </el-col>
        </el-row>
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

.full-width {
  width: 100%;
}

.muted {
  color: var(--oc-text-3);
  font-size: 12px;
}
</style>