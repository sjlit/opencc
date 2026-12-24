<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { onBeforeRouteLeave, useRoute, useRouter } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import {
  ArrowLeft,
  Check,
  EditPen,
  MagicStick,
  Refresh,
  RefreshLeft,
  RefreshRight,
  Upload,
} from '@element-plus/icons-vue'

import {
  createFlowVersion,
  getFlowKinds,
  getFlowVersion,
  listFlowVersions,
  publishFlowVersion,
  rollbackFlowVersion,
  validateFlow,
} from '@/apis/flows'
import { listFlowVersionOptions } from '@/apis/options'
import type {
  FlowIssue,
  FlowVersion,
  FlowVersionInfo,
  FlowVersionOptionItem,
  FlowWriteRequest,
} from '@/apis/types'
import JsonEditor from '@/components/JsonEditor.vue'
import TablePagination from '@/components/TablePagination.vue'
import { usePagedList } from '@/composables/usePagedList'
import { useFlowEditorStore } from '@/stores/flowEditor'
import { useAuthStore } from '@/stores/auth'
import { runConfigWrite } from '@/utils/configMutation'
import { describeError } from '@/utils/errors'
import { formatDateTime } from '@/utils/format'
import FlowCanvas from './components/FlowCanvas.vue'
import FlowSettingsPanel from './components/FlowSettingsPanel.vue'
import NodePalette from './components/NodePalette.vue'
import NodePropertyPanel from './components/NodePropertyPanel.vue'
import ValidationPanel from './components/ValidationPanel.vue'
import { flowAsJSONText, parseFlowJSON, serializeFlow } from './components/graph'

const route = useRoute()
const router = useRouter()
const store = useFlowEditorStore()
const auth = useAuthStore()
const canEdit = computed(() => auth.canAction('route.flow.edit'))

const flowId = computed(() => String(route.params.flowId ?? ''))

const loading = ref(false)
const errorMessage = ref('')
const versionOptions = ref<FlowVersionOptionItem[]>([])
const {
  items: versions,
  total: versionTotal,
  page: versionPage,
  pageSize: versionPageSize,
  load: loadVersionPage,
  setPage: setVersionPage,
  setPageSize: setVersionPageSize,
} = usePagedList<FlowVersionInfo, Record<string, never>>(
  async (query) => {
    const response = await listFlowVersions(flowId.value, {
      limit: query.limit,
      offset: query.offset,
    })
    return {
      items: response.versions,
      total: response.total,
      limit: response.limit,
      offset: response.offset,
    }
  },
  { initialFilters: () => ({}), errorMessage: '加载流程版本失败', pageSize: 20 },
)
const currentVersion = ref(0)
const flowVersion = ref<FlowVersion | null>(null)
const versionDialog = ref(false)

const mode = ref<'canvas' | 'json'>('canvas')
const jsonText = ref('')
const rightTab = ref<'node' | 'flow'>('flow')
const validating = ref(false)
const saving = ref(false)
const publishing = ref(false)
const canvasRef = ref<InstanceType<typeof FlowCanvas> | null>(null)

const activeVersion = computed(
  () => versionOptions.value.find((version) => version.active)?.version ?? 0,
)

const jsonDirty = computed(() => {
  if (mode.value !== 'json' || !store.flow) return false
  return jsonText.value !== flowAsJSONText(store.flow)
})

const dirty = computed(() => store.dirty || jsonDirty.value)

const hasValidated = computed(() => store.serverValidation !== null)

function applyFlowVersion(flow: FlowVersion): void {
  flowVersion.value = flow
  currentVersion.value = flow.version
  store.loadFromDefinition(flow.definition)
  jsonText.value = store.flow ? flowAsJSONText(store.flow) : ''
  void nextTick(() => canvasRef.value?.fitAll())
}

async function loadVersions(): Promise<void> {
  versionOptions.value = await listFlowVersionOptions(flowId.value)
}

async function openVersionDialog(): Promise<void> {
  versionDialog.value = true
  versionPage.value = 1
  await loadVersionPage()
}

async function loadVersion(version: number): Promise<void> {
  const flow = await getFlowVersion(flowId.value, version)
  applyFlowVersion(flow)
}

async function load(targetVersion?: number): Promise<void> {
  loading.value = true
  errorMessage.value = ''
  try {
    if (store.kinds.length === 0) {
      const kinds = await getFlowKinds()
      store.setKinds(kinds.kinds, kinds.limits)
    }
    await loadVersions()
    const target =
      targetVersion ||
      currentVersion.value ||
      activeVersion.value ||
      versionOptions.value[0]?.version ||
      0
    if (!target) {
      errorMessage.value = '流程没有可用版本'
      return
    }
    await loadVersion(target)
  } catch (error) {
    errorMessage.value = describeError(error, '加载流程失败')
  } finally {
    loading.value = false
  }
}

function switchMode(next: 'canvas' | 'json'): void {
  if (mode.value === next) return
  if (next === 'json') {
    jsonText.value = store.flow ? flowAsJSONText(store.flow) : ''
    mode.value = 'json'
    return
  }
  const error = store.applyJson(jsonText.value)
  if (error) {
    ElMessage.error(error)
    return
  }
  mode.value = 'canvas'
}

function formatJSON(): void {
  if (!canEdit.value) return
  const parsed = parseFlowJSON(jsonText.value)
  if ('error' in parsed) {
    ElMessage.error(parsed.error)
    return
  }
  jsonText.value = JSON.stringify(serializeFlow(parsed.flow), null, 2)
}

function writePayload(): FlowWriteRequest | null {
  if (mode.value === 'json') {
    const parsed = parseFlowJSON(jsonText.value)
    if ('error' in parsed) {
      ElMessage.error(parsed.error)
      return null
    }
    // Keep the canvas draft in sync so layout and validation match what is saved.
    const error = store.applyJson(jsonText.value)
    if (error) {
      ElMessage.error(error)
      return null
    }
  }
  return store.serializeForSave()
}

async function validateCurrent(showMessage = true): Promise<FlowWriteRequest | null> {
  const payload = writePayload()
  if (!payload) return null
  validating.value = true
  try {
    const response = await validateFlow(flowId.value, payload)
    store.applyServerValidation(response)
    if (showMessage) {
      if (response.valid) {
        if (response.warnings.length > 0) {
          ElMessage.warning(`校验通过，有 ${response.warnings.length} 条警告`)
        } else {
          ElMessage.success('校验通过')
        }
      } else {
        ElMessage.error(`校验未通过：${response.errors.length} 个错误`)
      }
    }
    return payload
  } catch (error) {
    ElMessage.error(describeError(error, '流程校验失败'))
    return null
  } finally {
    validating.value = false
  }
}

async function handleValidate(): Promise<void> {
  await validateCurrent(true)
}

async function confirmWarnings(warnings: FlowIssue[]): Promise<boolean> {
  if (warnings.length === 0) return true
  try {
    await ElMessageBox.confirm(
      `校验有 ${warnings.length} 条警告，仍要保存为新版本吗？`,
      '流程存在警告',
      { type: 'warning', confirmButtonText: '仍然保存', cancelButtonText: '取消' },
    )
    return true
  } catch {
    return false
  }
}

async function saveNewVersion(): Promise<void> {
  if (!canEdit.value || !store.flow) return
  const payload = await validateCurrent(false)
  if (!payload) return
  const validation = store.serverValidation
  if (!validation?.valid) {
    ElMessage.error('流程校验未通过，请先修复校验结果中的错误')
    return
  }
  if (!(await confirmWarnings(validation.warnings ?? []))) return
  saving.value = true
  try {
    const result = await runConfigWrite(() => createFlowVersion(flowId.value, payload), {
      successMessage: '已保存为新版本',
      fallbackError: '保存新版本失败',
      onConflict: () => load(),
    })
    if (result.outcome === 'saved' && result.data) {
      await loadVersions()
      applyFlowVersion(result.data)
      if (result.data.warnings?.length) {
        store.applyServerValidation({
          flow_id: flowId.value,
          valid: true,
          errors: [],
          warnings: result.data.warnings,
        })
      }
      errorMessage.value = ''
    }
  } finally {
    saving.value = false
  }
}

async function refreshCurrentVersion(): Promise<void> {
  if (dirty.value) {
    try {
      await ElMessageBox.confirm(
        '当前修改尚未保存为新版本，刷新将丢弃这些修改。',
        '刷新流程',
        { type: 'warning', confirmButtonText: '刷新并丢弃', cancelButtonText: '取消' },
      )
    } catch {
      return
    }
  }
  await load(currentVersion.value)
  errorMessage.value = ''
}

async function publish(version: number): Promise<void> {
  const isRollback = version < activeVersion.value
  if (!auth.canAction(isRollback ? 'route.flow.rollback' : 'route.flow.publish')) return
  try {
    await ElMessageBox.confirm(
      isRollback
        ? `确认回滚流程 ${flowId.value} 到 v${version}？将把该版本发布为当前生效版本。`
        : `确认将流程 ${flowId.value} 的 v${version} 发布为当前生效版本？新通话将使用该版本。`,
      isRollback ? '回滚流程' : '发布流程',
      {
        type: 'warning',
        confirmButtonText: isRollback ? '回滚' : '发布',
        cancelButtonText: '取消',
      },
    )
  } catch {
    return
  }
  publishing.value = true
  try {
    const result = await runConfigWrite(
      () => (isRollback ? rollbackFlowVersion(flowId.value, version) : publishFlowVersion(flowId.value, version)),
      {
        successMessage: isRollback ? `v${version} 已回滚为当前生效版本` : `v${version} 已发布`,
        fallbackError: isRollback ? '回滚流程失败' : '发布流程失败',
        onConflict: () => load(),
      },
    )
    if (result.outcome === 'saved') {
      versionDialog.value = false
      await loadVersions()
      await load(version)
    }
  } finally {
    publishing.value = false
  }
}

async function handleVersionChange(value: number | string): Promise<void> {
  const next = Number(value)
  if (next === currentVersion.value) return
  if (dirty.value) {
    try {
      await ElMessageBox.confirm('当前修改尚未保存为新版本，切换版本将丢弃这些修改。', '切换版本', {
        type: 'warning',
        confirmButtonText: '切换并丢弃',
        cancelButtonText: '取消',
      })
    } catch {
      return
    }
  }
  loading.value = true
  try {
    await loadVersion(next)
    errorMessage.value = ''
  } catch (error) {
    errorMessage.value = describeError(error, '加载流程版本失败')
  } finally {
    loading.value = false
  }
}

function viewVersion(version: number): void {
  versionDialog.value = false
  void handleVersionChange(version)
}

function nextAddPosition(): { x: number; y: number } {
  const count = store.flow?.nodes.length ?? 0
  return {
    x: 100 + (count % 4) * 260,
    y: 80 + Math.floor(count / 4) * 170,
  }
}

function handlePaletteAdd(runnable: string): void {
  if (!canEdit.value) return
  const id = store.addNode(runnable, nextAddPosition())
  if (!id) {
    ElMessage.warning('已达到节点数量上限，无法继续添加')
    return
  }
  rightTab.value = 'node'
}

function handleDropNode(payload: { runnable: string; x: number; y: number }): void {
  if (!canEdit.value) return
  const id = store.addNode(payload.runnable, { x: payload.x, y: payload.y })
  if (!id) {
    ElMessage.warning('已达到节点数量上限，无法继续添加')
    return
  }
  rightTab.value = 'node'
}

function handleConnect(payload: { source: string; result: string; target: string }): void {
  if (!canEdit.value) return
  const error = store.connect(payload.source, payload.result, payload.target)
  if (error) {
    ElMessage.error(error)
    return
  }
  rightTab.value = 'node'
}

function handleMoveNode(payload: { id: string; x: number; y: number }): void {
  if (!canEdit.value) return
  store.moveNode(payload.id, payload.x, payload.y)
}

function handlePaneClick(): void {
  store.clearSelection()
  rightTab.value = 'flow'
}

function handleAutoLayout(): void {
  if (!canEdit.value) return
  store.applyAutoLayout()
  void nextTick(() => canvasRef.value?.fitAll())
}

async function focusIssue(issue: FlowIssue): Promise<void> {
  if (mode.value === 'json') {
    const error = store.applyJson(jsonText.value)
    if (error) {
      ElMessage.error(error)
      return
    }
    jsonText.value = store.flow ? flowAsJSONText(store.flow) : ''
    mode.value = 'canvas'
  }
  if (!issue.node_id) return
  const node = store.flow?.nodes.find((item) => item.id === issue.node_id)
  if (!node) return
  const edgeExists =
    issue.transition_result !== undefined &&
    node.transitions.some((item) => item.result === issue.transition_result)
  if (edgeExists && issue.transition_result) {
    store.selectEdge({ nodeId: issue.node_id, result: issue.transition_result })
  } else {
    store.selectNode(issue.node_id)
  }
  rightTab.value = 'node'
  await nextTick()
  canvasRef.value?.focusNode(issue.node_id)
}

function isTypingTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false
  const tag = target.tagName.toLowerCase()
  if (['input', 'textarea', 'select'].includes(tag)) return true
  if (target.isContentEditable) return true
  return target.closest('.cm-editor') !== null || target.closest('.el-overlay') !== null
}

async function deleteSelection(): Promise<void> {
  if (!canEdit.value || mode.value !== 'canvas') return
  if (store.selectedEdge) {
    store.removeTransition(store.selectedEdge.nodeId, store.selectedEdge.result)
    return
  }
  if (store.selectedNodeId) {
    const id = store.selectedNodeId
    try {
      await ElMessageBox.confirm(
        `删除节点 ${id}？引用它的连线、入口或兜底设置会一并清理。`,
        '删除节点',
        { type: 'warning', confirmButtonText: '删除', cancelButtonText: '取消' },
      )
    } catch {
      return
    }
    store.removeNode(id)
  }
}

function onKeydown(event: KeyboardEvent): void {
  if (versionDialog.value || isTypingTarget(event.target)) return
  const mod = event.ctrlKey || event.metaKey
  if (mod && event.key.toLowerCase() === 's') {
    event.preventDefault()
    if (canEdit.value && !saving.value && store.flow) void saveNewVersion()
    return
  }
  if (!canEdit.value || mode.value !== 'canvas') return
  if (mod && event.key.toLowerCase() === 'z') {
    event.preventDefault()
    if (event.shiftKey) store.redo()
    else store.undo()
    return
  }
  if (mod && event.key.toLowerCase() === 'y') {
    event.preventDefault()
    store.redo()
    return
  }
  if (event.key === 'Delete' || event.key === 'Backspace') {
    event.preventDefault()
    void deleteSelection()
    return
  }
  if (event.key === 'Escape') {
    store.clearSelection()
  }
}

function onBeforeUnload(event: BeforeUnloadEvent): void {
  if (!dirty.value) return
  event.preventDefault()
  event.returnValue = ''
}

watch(
  () => [store.selectedNodeId, store.selectedEdge] as const,
  ([nodeId, edge]) => {
    if (nodeId || edge) rightTab.value = 'node'
  },
)

onBeforeRouteLeave(async () => {
  if (!dirty.value) return true
  try {
    await ElMessageBox.confirm('当前流程有未保存的修改，确定离开吗？', '离开页面', {
      type: 'warning',
      confirmButtonText: '离开',
      cancelButtonText: '留下',
    })
    return true
  } catch {
    return false
  }
})

function goBack(): void {
  void router.push({ name: 'route-flow' })
}

onMounted(() => {
  window.addEventListener('keydown', onKeydown)
  window.addEventListener('beforeunload', onBeforeUnload)
  void load()
})

onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKeydown)
  window.removeEventListener('beforeunload', onBeforeUnload)
})
</script>

<template>
  <div class="page flow-editor-page">
    <div class="page-header">
      <div class="header-left">
        <el-button :icon="ArrowLeft" @click="goBack">返回列表</el-button>
        <h2 class="page-title">流程编辑：{{ flowId }}</h2>
        <el-tag v-if="flowVersion" size="small" :type="flowVersion.active ? 'success' : 'info'">
          {{ flowVersion.active ? '当前发布版本' : '历史版本' }}
        </el-tag>
      </div>
      <div class="header-actions">
        <el-select
          :model-value="currentVersion"
          class="version-select"
          :loading="loading"
          @change="handleVersionChange"
        >
          <el-option
            v-for="version in versionOptions"
            :key="version.version"
            :label="`v${version.version}${version.active ? '（当前发布）' : ''}`"
            :value="version.version"
          />
        </el-select>
        <el-button :loading="loading" :icon="Refresh" @click="refreshCurrentVersion">刷新</el-button>
        <el-button :icon="Upload" @click="openVersionDialog">版本管理</el-button>
      </div>
    </div>

    <el-alert
      v-if="errorMessage"
      :title="errorMessage"
      type="error"
      show-icon
      :closable="false"
      class="section"
    />

    <el-alert
      v-if="!canEdit"
      title="当前账号只有查看权限：可以查看流程版本和内容，但不能修改或保存。"
      type="info"
      show-icon
      :closable="false"
      class="section"
    />

    <template v-if="flowVersion && store.flow">
      <div class="editor-toolbar">
        <div class="toolbar-group">
          <el-radio-group
            :model-value="mode"
            size="small"
            @change="(value: string | number | boolean) => switchMode(value as 'canvas' | 'json')"
          >
            <el-radio-button value="canvas">画布</el-radio-button>
            <el-radio-button value="json">JSON</el-radio-button>
          </el-radio-group>
          <template v-if="mode === 'canvas' && canEdit">
            <el-divider direction="vertical" />
            <el-button
              size="small"
              :icon="RefreshLeft"
              :disabled="!store.canUndo"
              title="撤销 (Ctrl+Z)"
              @click="store.undo()"
            >
              撤销
            </el-button>
            <el-button
              size="small"
              :icon="RefreshRight"
              :disabled="!store.canRedo"
              title="重做 (Ctrl+Shift+Z)"
              @click="store.redo()"
            >
              重做
            </el-button>
            <el-button size="small" :icon="MagicStick" @click="handleAutoLayout">整理布局</el-button>
          </template>
          <el-divider direction="vertical" />
          <span v-if="mode === 'canvas'" class="node-count">
            {{ store.flow.nodes.length }} / {{ store.limits?.max_nodes ?? 500 }} 个节点
          </span>
          <span v-if="dirty" class="dirty-hint">有未保存修改</span>
        </div>
        <div class="toolbar-group">
          <el-button
            size="small"
            :loading="validating"
            :icon="Check"
            @click="handleValidate"
          >
            校验
          </el-button>
          <el-button
            v-if="auth.canAction('route.flow.edit')"
            type="primary"
            size="small"
            :loading="saving"
            :icon="EditPen"
            @click="saveNewVersion"
          >
            保存为新版本
          </el-button>
        </div>
      </div>

      <div v-if="mode === 'canvas'" class="editor-shell">
        <NodePalette :kinds="store.kinds" :readonly="!canEdit" @add="handlePaletteAdd" />
        <div class="canvas-column">
          <div class="canvas-main">
            <FlowCanvas
              ref="canvasRef"
              :flow="store.flow"
              :layout="store.layout"
              :kinds="store.kindMap"
              :error-issues="store.errorIssues"
              :warning-issues="store.warningIssues"
              :selected-node-id="store.selectedNodeId"
              :selected-edge="store.selectedEdge"
              :readonly="!canEdit"
              @select-node="store.selectNode"
              @select-edge="store.selectEdge"
              @select-pane="handlePaneClick"
              @connect="handleConnect"
              @move-node="handleMoveNode"
              @drop-node="handleDropNode"
            />
          </div>
          <ValidationPanel
            :error-issues="store.errorIssues"
            :warning-issues="store.warningIssues"
            :stale="store.serverValidationStale"
            :validating="validating"
            :has-validated="hasValidated"
            @validate="handleValidate"
            @focus="focusIssue"
          />
        </div>
        <div class="right-panel">
          <el-tabs v-model="rightTab" class="right-tabs">
            <el-tab-pane label="属性" name="node">
              <div :class="{ 'readonly-panel': !canEdit }">
                <NodePropertyPanel />
              </div>
            </el-tab-pane>
            <el-tab-pane label="流程设置" name="flow">
              <div :class="{ 'readonly-panel': !canEdit }">
                <FlowSettingsPanel />
              </div>
            </el-tab-pane>
          </el-tabs>
        </div>
      </div>

      <div v-else class="json-shell">
        <div class="json-toolbar">
          <span class="hint">
            编辑 JSON 后可点击「应用到画布」；保存/校验时会自动解析并同步画布
          </span>
          <template v-if="canEdit">
            <el-button size="small" @click="formatJSON">格式化</el-button>
            <el-button size="small" :disabled="!store.flow" @click="switchMode('canvas')">
              应用到画布
            </el-button>
          </template>
        </div>
        <div class="json-editor-card">
          <JsonEditor v-model="jsonText" :readonly="!canEdit" min-height="480px" aria-label="流程定义 JSON" />
        </div>
        <ValidationPanel
          :error-issues="store.errorIssues"
          :warning-issues="store.warningIssues"
          :stale="store.serverValidationStale"
          :validating="validating"
          :has-validated="hasValidated"
          @validate="handleValidate"
          @focus="focusIssue"
        />
      </div>
    </template>

    <el-empty v-else-if="!loading && !errorMessage" description="未找到流程" />

    <el-dialog v-model="versionDialog" title="版本管理" width="760px" destroy-on-close>
      <div class="dialog-summary">
        流程 {{ flowId }}，当前支持版本不可变保存；发布/回滚会把指定版本设为当前生效版本。
      </div>
      <el-table border :data="versions" size="small" empty-text="没有版本记录" max-height="420">
        <el-table-column label="版本" width="80">
          <template #default="{ row }">v{{ row.version }}</template>
        </el-table-column>
        <el-table-column prop="name" label="名称" min-width="150" />
        <el-table-column label="状态" width="100">
          <template #default="{ row }">
            <el-tag size="small" :type="row.active ? 'success' : 'info'">
              {{ row.active ? '当前发布' : '未发布' }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="创建时间" width="160">
          <template #default="{ row }">{{ formatDateTime(row.created_at) }}</template>
        </el-table-column>
        <el-table-column label="操作" width="190" fixed="right">
          <template #default="{ row }">
            <el-button
              v-if="!row.active && auth.canAction(row.version < activeVersion ? 'route.flow.rollback' : 'route.flow.publish')"
              link
              :type="row.version < activeVersion ? 'warning' : 'primary'"
              :loading="publishing"
              @click="publish(row.version)"
            >
              {{ row.version < activeVersion ? '回滚到此版本' : '发布' }}
            </el-button>
            <el-button link @click="viewVersion(row.version)">查看</el-button>
          </template>
        </el-table-column>
      </el-table>
      <TablePagination
        :page="versionPage"
        :page-size="versionPageSize"
        :total="versionTotal"
        @update:page="setVersionPage"
        @update:page-size="setVersionPageSize"
      />
    </el-dialog>
  </div>
</template>

<style scoped>
.section {
  margin-bottom: 12px;
}

.header-left {
  display: flex;
  align-items: center;
  gap: 12px;
}

.header-actions {
  display: flex;
  align-items: center;
  gap: 8px;
}

.version-select {
  width: 190px;
}

.editor-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  margin-bottom: 10px;
}

.toolbar-group {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.node-count {
  color: var(--oc-text-3);
  font-size: 12px;
}

.dirty-hint {
  color: var(--oc-warning);
  font-size: 12px;
}

.editor-shell {
  display: flex;
  height: calc(100vh - 220px);
  min-height: 560px;
  border: 1px solid var(--oc-border);
  border-radius: 6px;
  background: var(--oc-surface);
  overflow: hidden;
}

.canvas-column {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}

.canvas-main {
  flex: 1;
  min-height: 0;
}

.right-panel {
  width: 390px;
  flex: 0 0 390px;
  border-left: 1px solid var(--oc-border);
  display: flex;
  flex-direction: column;
  min-height: 0;
  background: var(--oc-surface);
}

.right-tabs {
  height: 100%;
  display: flex;
  flex-direction: column;
}

.readonly-panel {
  pointer-events: none;
}

.right-tabs :deep(.el-tabs__header) {
  margin: 0;
  padding: 0 10px;
}

.right-tabs :deep(.el-tabs__content) {
  flex: 1;
  min-height: 0;
  overflow: hidden;
}

.right-tabs :deep(.el-tab-pane) {
  height: 100%;
  overflow: auto;
}

.json-shell {
  display: flex;
  flex-direction: column;
  border: 1px solid var(--oc-border);
  border-radius: 6px;
  background: var(--oc-surface);
  overflow: hidden;
}

.json-toolbar {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
  padding: 8px 10px;
  border-bottom: 1px solid var(--oc-border);
}

.json-toolbar .hint {
  margin-right: auto;
  color: var(--oc-text-3);
  font-size: 12px;
}

.json-editor-card {
  padding: 10px;
}

.dialog-summary {
  color: var(--oc-text-2);
  font-size: 12px;
  margin-bottom: 10px;
}
</style>
