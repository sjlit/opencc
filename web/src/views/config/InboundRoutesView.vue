<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Plus, Refresh } from '@element-plus/icons-vue'

import { listFlowVersions, listFlows } from '@/apis/flows'
import {
  createInboundRoute,
  deleteInboundRoute,
  listInboundRoutes,
  updateInboundRoute,
} from '@/apis/routes'
import type { FlowSummary, FlowVersionInfo, InboundRoute } from '@/apis/types'
import { runConfigWrite } from '@/utils/configMutation'
import { describeError } from '@/utils/errors'
import { formatDateTime } from '@/utils/format'

const loading = ref(false)
const errorMessage = ref('')
const routes = ref<InboundRoute[]>([])
const flows = ref<FlowSummary[]>([])

const dialogVisible = ref(false)
const submitting = ref(false)
const editingDestination = ref<string | null>(null)
const flowVersions = ref<FlowVersionInfo[]>([])
const versionsLoading = ref(false)
const form = reactive({
  destination: '',
  flow_id: '',
  flow_version: 0,
  enabled: true,
  revision: 0,
})

const versionOptions = computed(() => {
  const options = [{ value: 0, label: '跟随当前发布版本 (active)' }]
  for (const version of flowVersions.value) {
    options.push({
      value: version.version,
      label: `v${version.version}${version.active ? '（当前发布）' : ''}`,
    })
  }
  return options
})

async function load(): Promise<void> {
  loading.value = true
  try {
    const [routesResponse, flowsResponse] = await Promise.all([
      listInboundRoutes(),
      listFlows(),
    ])
    routes.value = routesResponse.routes
    flows.value = flowsResponse.flows
    errorMessage.value = ''
  } catch (error) {
    errorMessage.value = describeError(error, '加载呼入路由失败')
  } finally {
    loading.value = false
  }
}

async function loadFlowVersions(flowId: string): Promise<void> {
  flowVersions.value = []
  if (!flowId) return
  versionsLoading.value = true
  try {
    flowVersions.value = (await listFlowVersions(flowId)).versions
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
    const fresh = routes.value.find((item) => item.destination === editingDestination.value)
    if (fresh) {
      fillRoute(fresh)
      await loadFlowVersions(fresh.flow_id)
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
    if (result.outcome === 'saved' || result.outcome === 'pending') {
      dialogVisible.value = false
      await load()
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
  if (result.outcome === 'saved') await load()
}

function flowLabel(flowId: string): string {
  const flow = flows.value.find((item) => item.flow_id === flowId)
  return flow ? `${flow.flow_id} (${flow.name})` : flowId
}

onMounted(() => {
  void load()
})
</script>

<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">呼入路由</h2>
      <div class="header-actions">
        <el-button :loading="loading" :icon="Refresh" @click="load">刷新</el-button>
        <el-button type="primary" :icon="Plus" @click="openCreate">新增路由</el-button>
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
      <el-table :data="routes" v-loading="loading" empty-text="暂无呼入路由">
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
        <el-table-column label="操作" width="130" fixed="right">
          <template #default="{ row }">
            <el-button link type="primary" @click="openEdit(row)">编辑</el-button>
            <el-button link type="danger" @click="handleDelete(row)">删除</el-button>
          </template>
        </el-table-column>
      </el-table>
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
        <el-button type="primary" :loading="submitting" @click="submit">保存</el-button>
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
