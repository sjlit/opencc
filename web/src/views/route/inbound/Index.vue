<script setup lang="ts">
defineOptions({ name: 'route-inbound' })

import { useAuthStore } from '@/stores/auth'

const auth = useAuthStore()
import { computed, onMounted, reactive, ref } from 'vue'

import { useRefreshOnActivated } from '@/composables/useRefreshOnActivated'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Delete, EditPen, Plus, Refresh, Search } from '@element-plus/icons-vue'

import { listFlowOptions, listFlowVersionOptions } from '@/apis/options'
import {
  createInboundRoute,
  deleteInboundRoute,
  getInboundRoute,
  listInboundRoutes,
  updateInboundRoute,
  type InboundRouteListQuery,
} from '@/apis/routes'
import type { FlowOptionItem, FlowVersionOptionItem, InboundRoute } from '@/apis/types'
import TablePagination from '@/components/TablePagination.vue'
import RowActionButton from '@/components/RowActionButton.vue'
import { usePagedList } from '@/composables/usePagedList'
import { runConfigWrite } from '@/utils/configMutation'
import { formatDateTime } from '@/utils/format'

const keyword = ref('')
const enabledFilter = ref('')
const flows = ref<FlowOptionItem[]>([])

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
} = usePagedList<InboundRoute, InboundRouteListQuery>((query) => listInboundRoutes(query), {
  initialFilters: () => ({}),
  errorMessage: '加载呼入路由失败',
  pageSize: 20,
})

const dialogVisible = ref(false)
const submitting = ref(false)
const editingDestination = ref<string | null>(null)
const canSubmit = computed(() =>
  editingDestination.value
    ? auth.canAction('route.inbound.edit')
    : auth.canAction('route.inbound.create'),
)
const flowVersions = ref<FlowVersionOptionItem[]>([])
const versionsLoading = ref(false)
const form = reactive({
  destination: '',
  flow_id: '',
  flow_version: 0,
  enabled: true,
  revision: 0,
})

const versionOptions = computed(() => [
  { value: 0, label: '跟随当前发布版本 (active)' },
  ...flowVersions.value.map((version) => ({ value: version.version, label: version.label })),
])

async function loadFlows(): Promise<void> {
  try {
    flows.value = await listFlowOptions({ limit: 200 })
  } catch {
    flows.value = []
  }
}

function buildFilters(): InboundRouteListQuery {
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

async function loadFlowVersions(flowId: string): Promise<void> {
  flowVersions.value = []
  if (!flowId) return
  versionsLoading.value = true
  try {
    flowVersions.value = await listFlowVersionOptions(flowId)
  } catch {
    flowVersions.value = []
  } finally {
    versionsLoading.value = false
  }
}

function resetForm(): void {
  editingDestination.value = null
  form.destination = ''
  form.flow_id = ''
  form.flow_version = 0
  form.enabled = true
  form.revision = 0
  flowVersions.value = []
}

function fillRoute(route: InboundRoute): void {
  editingDestination.value = route.destination
  form.destination = route.destination
  form.flow_id = route.flow_id
  form.flow_version = route.flow_version
  form.enabled = route.enabled
  form.revision = route.revision
}

function openCreate(): void {
  resetForm()
  dialogVisible.value = true
}

async function openEdit(route: InboundRoute): Promise<void> {
  fillRoute(route)
  dialogVisible.value = true
  await loadFlowVersions(route.flow_id)
}

async function reloadCurrentRoute(): Promise<void> {
  await load()
  if (editingDestination.value) {
    try {
      const fresh = await getInboundRoute(editingDestination.value)
      fillRoute(fresh)
      await loadFlowVersions(fresh.flow_id)
    } catch {
      // keep current dialog values
    }
  }
}

async function handleFlowChange(): Promise<void> {
  form.flow_version = 0
  await loadFlowVersions(form.flow_id)
}

async function submit(): Promise<void> {
  const destination = form.destination.trim()
  if (!destination) {
    ElMessage.warning('请输入被叫号码')
    return
  }
  if (!form.flow_id) {
    ElMessage.warning('请选择流程')
    return
  }
  const body = {
    destination: editingDestination.value ?? destination,
    flow_id: form.flow_id,
    flow_version: form.flow_version,
    enabled: form.enabled,
  }
  submitting.value = true
  try {
    const result = editingDestination.value
      ? await runConfigWrite(
          () =>
            updateInboundRoute(editingDestination.value as string, {
              ...body,
              revision: form.revision,
            }),
          {
            successMessage: '呼入路由已保存',
            fallbackError: '保存呼入路由失败',
            conflictMessage: '该路由已被其他人修改。加载最新数据会覆盖当前未保存的内容。',
            onConflict: reloadCurrentRoute,
          },
        )
      : await runConfigWrite(() => createInboundRoute(body), {
          successMessage: '呼入路由已创建',
          fallbackError: '创建呼入路由失败',
          onConflict: load,
        })
    if (result.outcome === 'saved') {
      dialogVisible.value = false
      if (editingDestination.value) await load()
      else handleReset()
    }
  } finally {
    submitting.value = false
  }
}

async function handleDelete(route: InboundRoute): Promise<void> {
  try {
    await ElMessageBox.confirm(
      `确认删除呼入路由 ${route.destination}？该号码将回退到 default 流程。`,
      '删除呼入路由',
      { type: 'warning', confirmButtonText: '删除', cancelButtonText: '取消' },
    )
  } catch {
    return
  }
  const result = await runConfigWrite(() => deleteInboundRoute(route.destination), {
    successMessage: '呼入路由已删除',
    fallbackError: '删除呼入路由失败',
    onConflict: load,
  })
  if (result.outcome === 'saved') await afterDelete()
}

function flowLabel(flowId: string): string {
  const flow = flows.value.find((item) => item.flow_id === flowId)
  return flow ? `${flow.flow_id} (${flow.name})` : flowId
}

onMounted(() => {
  void load()
  void loadFlows()
})

useRefreshOnActivated(() => {
  void load()
  void loadFlows()
})
</script>

<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">呼入路由</h2>
      <div class="header-actions">
        <el-button :loading="loading" :icon="Refresh" @click="load">刷新</el-button>
        <el-button v-if="auth.canAction('route.inbound.create')" type="primary" :icon="Plus" @click="openCreate">新增路由</el-button>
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
        <label class="filter-field"><span class="filter-field__label">关键字</span><el-input v-model="keyword" placeholder="搜索被叫号码 / Flow ID" clearable class="filter-input">
          <template #prefix><el-icon><Search /></el-icon></template>
        </el-input></label>
        <label class="filter-field"><span class="filter-field__label">启用状态</span><el-select v-model="enabledFilter" placeholder="启用状态" clearable class="filter-select">
          <el-option label="已启用" value="enabled" />
          <el-option label="已禁用" value="disabled" />
        </el-select></label>
        <el-button type="primary" :icon="Search" @click="handleSearch">查询</el-button>
        <el-button @click="handleReset">重置</el-button>
      </div>
      <el-table border :data="routes" v-loading="loading" empty-text="暂无呼入路由">
        <el-table-column prop="destination" label="被叫号码" width="160" />
        <el-table-column label="流程" min-width="180">
          <template #default="{ row }">{{ flowLabel(row.flow_id) }}</template>
        </el-table-column>
        <el-table-column label="流程版本" width="140">
          <template #default="{ row }">
            {{ row.flow_version === 0 ? '跟随当前发布版本' : `v${row.flow_version}` }}
          </template>
        </el-table-column>
        <el-table-column label="状态" width="90">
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
            <RowActionButton v-if="auth.canAction('route.inbound.edit')" :icon="EditPen" label="编辑" @click="openEdit(row)" />
            <RowActionButton v-if="auth.canAction('route.inbound.delete')" :icon="Delete" label="删除" type="danger" @click="handleDelete(row)" />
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
      :title="editingDestination ? `编辑呼入路由 ${editingDestination}` : '新增呼入路由'"
      width="520px"
      destroy-on-close
    >
      <el-form label-width="110px" @submit.prevent="submit">
        <el-form-item label="被叫号码" required>
          <el-input
            v-model="form.destination"
            :disabled="editingDestination !== null"
            placeholder="精确匹配，例如 4008001234"
          />
        </el-form-item>
        <el-form-item label="流程" required>
          <el-select
            v-model="form.flow_id"
            filterable
            class="full-width"
            placeholder="选择流程"
            @change="handleFlowChange"
          >
            <el-option
              v-for="flow in flows"
              :key="flow.flow_id"
              :label="`${flow.flow_id} (${flow.name})`"
              :value="flow.flow_id"
            />
          </el-select>
        </el-form-item>
        <el-form-item label="流程版本">
          <el-select v-model="form.flow_version" :loading="versionsLoading" class="full-width">
            <el-option
              v-for="option in versionOptions"
              :key="option.value"
              :label="option.label"
              :value="option.value"
            />
          </el-select>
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

.full-width {
  width: 100%;
}
</style>