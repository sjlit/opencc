<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import { ArrowLeft, Refresh } from '@element-plus/icons-vue'

import {
  createFlowVersion,
  getFlowVersion,
  listFlowVersions,
  publishFlowVersion,
  rollbackFlowVersion,
  validateFlow,
} from '@/apis/flows'
import type {
  FlowDefinition,
  FlowIssue,
  FlowValidateResponse,
  FlowVersion,
  FlowVersionInfo,
  FlowWriteRequest,
} from '@/apis/types'
import JsonEditor from '@/components/JsonEditor.vue'
import { describeError } from '@/utils/errors'
import { runConfigWrite } from '@/utils/configMutation'
import { formatDateTime } from '@/utils/format'

const route = useRoute()
const router = useRouter()

const flowId = computed(() => String(route.params.flowId ?? ''))

const loading = ref(false)
const errorMessage = ref('')
const versions = ref<FlowVersionInfo[]>([])
const currentVersion = ref<number>(0)
const flowVersion = ref<FlowVersion | null>(null)
const editorText = ref('')
const savedText = ref('')
const validating = ref(false)
const saving = ref(false)
const publishing = ref(false)
const validation = ref<FlowValidateResponse | null>(null)

const dirty = computed(() => editorText.value !== savedText.value)

const activeVersion = computed(
  () => versions.value.find((version) => version.active)?.version ?? 0,
)

function definitionToEditable(flow: FlowVersion): string {
  const definition = flow.definition
  const body: FlowWriteRequest = {
    name: definition.name || flow.name,
    start: definition.start,
    ...(definition.fallback ? { fallback: definition.fallback } : {}),
    ...(definition.variables ? { variables: definition.variables } : {}),
    ...(definition.exports ? { exports: definition.exports } : {}),
    nodes: definition.nodes ?? [],
  }
  return JSON.stringify(body, null, 2)
}

function applyFlowVersion(flow: FlowVersion): void {
  flowVersion.value = flow
  currentVersion.value = flow.version
  const text = definitionToEditable(flow)
  editorText.value = text
  savedText.value = text
  validation.value = null
}

async function loadVersions(): Promise<void> {
  const response = await listFlowVersions(flowId.value)
  versions.value = response.versions
}

async function loadVersion(version: number): Promise<void> {
  const flow = await getFlowVersion(flowId.value, version)
  applyFlowVersion(flow)
}

async function load(initialVersion?: number): Promise<void> {
  loading.value = true
  errorMessage.value = ''
  try {
    await loadVersions()
    const target =
      initialVersion ||
      currentVersion.value ||
      versions.value.find((item) => item.active)?.version ||
      versions.value[0]?.version ||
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

function parseDefinition(): FlowWriteRequest | null {
  let parsed: unknown
  try {
    parsed = JSON.parse(editorText.value)
  } catch (error) {
    ElMessage.error(`JSON 语法错误：${error instanceof Error ? error.message : '无法解析'}`)
    return null
  }
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    ElMessage.warning('流程定义必须是 JSON 对象')
    return null
  }
  const record = parsed as Record<string, unknown>
  if (!Array.isArray(record.nodes) || record.nodes.length === 0) {
    ElMessage.warning('流程定义必须包含非空 nodes 数组')
    return null
  }
  if (typeof record.start !== 'string' || !record.start.trim()) {
    ElMessage.warning('流程定义必须包含 start 节点')
    return null
  }
  return {
    name: typeof record.name === 'string' ? record.name : undefined,
    start: record.start,
    fallback: typeof record.fallback === 'string' ? record.fallback : undefined,
    variables: Array.isArray(record.variables) ? record.variables : undefined,
    exports: Array.isArray(record.exports) ? record.exports : undefined,
    nodes: record.nodes as FlowWriteRequest['nodes'],
  }
}

function formatJSON(): void {
  try {
    editorText.value = JSON.stringify(JSON.parse(editorText.value), null, 2)
  } catch (error) {
    ElMessage.error(`JSON 语法错误：${error instanceof Error ? error.message : '无法解析'}`)
  }
}

async function handleValidate(): Promise<void> {
  const body = parseDefinition()
  if (!body) return
  validating.value = true
  try {
    validation.value = await validateFlow(flowId.value, body)
  } catch (error) {
    ElMessage.error(describeError(error, '流程校验失败'))
  } finally {
    validating.value = false
  }
}

async function saveNewVersion(): Promise<void> {
  const body = parseDefinition()
  if (!body) return
  saving.value = true
  try {
    const result = await runConfigWrite(() => createFlowVersion(flowId.value, body), {
      successMessage: '已保存为新版本',
      fallbackError: '保存新版本失败',
      onConflict: () => load(),
    })
    if (result.outcome === 'saved' && result.data) {
      await loadVersions()
      applyFlowVersion(result.data)
      if (result.data.warnings?.length) {
        validation.value = {
          flow_id: flowId.value,
          valid: true,
          errors: [],
          warnings: result.data.warnings,
        }
      }
    } else if (result.outcome === 'pending') {
      await loadVersions()
      await load()
    }
  } finally {
    saving.value = false
  }
}

async function publish(version: number): Promise<void> {
  try {
    await ElMessageBox.confirm(
      `确认将流程 ${flowId.value} 的 v${version} 发布为当前生效版本？新通话将使用该版本。`,
      '发布流程',
      { type: 'warning', confirmButtonText: '发布', cancelButtonText: '取消' },
    )
  } catch {
    return
  }
  publishing.value = true
  try {
    const result = await runConfigWrite(() => publishFlowVersion(flowId.value, version), {
      successMessage: `v${version} 已发布`,
      pendingMessage: '发布已保存，配置快照正在后台生效；请勿重复提交。',
      fallbackError: '发布流程失败',
      onConflict: () => load(),
      onPending: async () => {
        await loadVersions()
        await load(version)
      },
    })
    if (result.outcome === 'saved') {
      await loadVersions()
      await load(version)
    }
  } finally {
    publishing.value = false
  }
}

async function rollback(version: number): Promise<void> {
  try {
    await ElMessageBox.confirm(
      `确认回滚流程 ${flowId.value} 到 v${version}？将把该版本发布为当前生效版本。`,
      '回滚流程',
      { type: 'warning', confirmButtonText: '回滚', cancelButtonText: '取消' },
    )
  } catch {
    return
  }
  publishing.value = true
  try {
    const result = await runConfigWrite(() => rollbackFlowVersion(flowId.value, version), {
      successMessage: `已回滚到 v${version}`,
      pendingMessage: '回滚已保存，配置快照正在后台生效；请勿重复提交。',
      fallbackError: '回滚流程失败',
      onConflict: () => load(),
      onPending: async () => {
        await loadVersions()
        await load(version)
      },
    })
    if (result.outcome === 'saved') {
      await loadVersions()
      await load(version)
    }
  } finally {
    publishing.value = false
  }
}

async function handleVersionChange(value: number): Promise<void> {
  const next = Number(value)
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

function issueLocation(issue: FlowIssue): string {
  return issue.node_id ? `节点 ${issue.node_id}` : '流程'
}

function goBack(): void {
  void router.push({ name: 'flows' })
}

function definitionSummary(def?: FlowDefinition): string {
  if (!def) return '-'
  return `${def.name} · ${def.nodes?.length ?? 0} 个节点 · start=${def.start}`
}

onMounted(() => {
  void load()
})
</script>

<template>
  <div class="page">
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
            v-for="version in versions"
            :key="version.version"
            :label="`v${version.version}${version.active ? '（当前发布）' : ''}`"
            :value="version.version"
          />
        </el-select>
        <el-button :loading="loading" :icon="Refresh" @click="load(currentVersion)">刷新</el-button>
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

    <template v-if="flowVersion">
      <el-card shadow="never" class="section">
        <el-descriptions :column="3" border>
          <el-descriptions-item label="Flow ID">{{ flowVersion.flow_id }}</el-descriptions-item>
          <el-descriptions-item label="名称">{{ flowVersion.name }}</el-descriptions-item>
          <el-descriptions-item label="版本">v{{ flowVersion.version }}</el-descriptions-item>
          <el-descriptions-item label="定义摘要" :span="2">
            {{ definitionSummary(flowVersion.definition) }}
          </el-descriptions-item>
          <el-descriptions-item label="更新时间">
            {{ formatDateTime(flowVersion.updated_at) }}
          </el-descriptions-item>
        </el-descriptions>
      </el-card>

      <el-card shadow="never" class="section" v-loading="loading">
        <template #header>
          <div class="card-header">
            <span>流程定义 JSON</span>
            <div class="toolbar">
              <span v-if="dirty" class="dirty-hint">有未保存修改</span>
              <el-button size="small" @click="formatJSON">格式化</el-button>
              <el-button size="small" :loading="validating" @click="handleValidate">校 验</el-button>
              <el-button type="primary" :loading="saving" @click="saveNewVersion">
                保存为新版本
              </el-button>
            </div>
          </div>
        </template>
        <JsonEditor v-model="editorText" min-height="480px" aria-label="流程定义 JSON" />
        <div class="hint">
          当前查看 v{{ currentVersion }}，修改内容后会创建新版本（不覆盖历史版本）；
          保存后需发布才会对新通话生效。
        </div>
      </el-card>

      <el-card v-if="validation" shadow="never" class="section">
        <template #header>校验结果</template>
        <el-alert
          :title="validation.valid ? '校验通过' : '校验未通过'"
          :type="validation.valid ? 'success' : 'error'"
          show-icon
          :closable="false"
        />
        <div v-if="validation.errors.length" class="issue-list">
          <div v-for="(issue, index) in validation.errors" :key="`e-${index}`" class="issue issue--error">
            <el-tag size="small" type="danger">{{ issue.code }}</el-tag>
            {{ issueLocation(issue) }}：{{ issue.message }}
          </div>
        </div>
        <div v-if="validation.warnings.length" class="issue-list">
          <div v-for="(issue, index) in validation.warnings" :key="`w-${index}`" class="issue issue--warning">
            <el-tag size="small" type="warning">{{ issue.code }}</el-tag>
            {{ issueLocation(issue) }}：{{ issue.message }}
          </div>
        </div>
      </el-card>

      <el-card shadow="never">
        <template #header>版本管理</template>
        <el-table :data="versions" size="small" empty-text="没有版本记录">
          <el-table-column label="版本" width="90">
            <template #default="{ row }">v{{ row.version }}</template>
          </el-table-column>
          <el-table-column prop="name" label="名称" min-width="160" />
          <el-table-column label="状态" width="120">
            <template #default="{ row }">
              <el-tag size="small" :type="row.active ? 'success' : 'info'">
                {{ row.active ? '当前发布' : '未发布' }}
              </el-tag>
            </template>
          </el-table-column>
          <el-table-column label="创建时间" width="165">
            <template #default="{ row }">{{ formatDateTime(row.created_at) }}</template>
          </el-table-column>
          <el-table-column label="更新时间" width="165">
            <template #default="{ row }">{{ formatDateTime(row.updated_at) }}</template>
          </el-table-column>
          <el-table-column label="操作" width="220" fixed="right">
            <template #default="{ row }">
              <el-button
                v-if="!row.active"
                link
                type="primary"
                :loading="publishing"
                @click="publish(row.version)"
              >
                发布
              </el-button>
              <el-button
                v-if="!row.active && activeVersion > 0"
                link
                type="warning"
                :loading="publishing"
                @click="rollback(row.version)"
              >
                回滚到此版本
              </el-button>
              <el-button link @click="handleVersionChange(row.version)">查看</el-button>
            </template>
          </el-table-column>
        </el-table>
      </el-card>
    </template>

    <el-empty v-else-if="!loading && !errorMessage" description="未找到流程" />
  </div>
</template>

<style scoped>
.section {
  margin-bottom: 16px;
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

.card-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}

.toolbar {
  display: flex;
  align-items: center;
  gap: 8px;
}

.dirty-hint {
  color: #e6a23c;
  font-size: 12px;
}

.hint {
  margin-top: 8px;
  color: #909399;
  font-size: 12px;
}

.issue-list {
  margin-top: 10px;
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.issue {
  font-size: 12px;
  line-height: 1.6;
}

.issue--error {
  color: #f56c6c;
}

.issue--warning {
  color: #e6a23c;
}
</style>
