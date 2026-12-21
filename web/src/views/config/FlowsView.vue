<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { ElMessage } from 'element-plus'
import { Plus, Refresh } from '@element-plus/icons-vue'

import { createFlow, listFlows, validateFlow } from '@/apis/flows'
import type { FlowIssue, FlowSummary, FlowValidateResponse, FlowWriteRequest } from '@/apis/types'
import JsonEditor from '@/components/JsonEditor.vue'
import { runConfigWrite } from '@/utils/configMutation'
import { describeError } from '@/utils/errors'
import { formatDateTime } from '@/utils/format'

const router = useRouter()

const loading = ref(false)
const errorMessage = ref('')
const flows = ref<FlowSummary[]>([])
const keyword = ref('')

const dialogVisible = ref(false)
const submitting = ref(false)
const validating = ref(false)
const validation = ref<FlowValidateResponse | null>(null)
const newFlowID = ref('')
const definitionText = ref('')

function starterDefinition(name = 'new flow'): string {
  return JSON.stringify(
    {
      name,
      start: 'hangup',
      nodes: [
        {
          id: 'hangup',
          title: 'hangup',
          runnable: 'hangup',
          arguments: { cause: 'NORMAL_CLEARING' },
        },
      ],
    },
    null,
    2,
  )
}

const filteredFlows = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  if (!kw) return flows.value
  return flows.value.filter((flow) =>
    [flow.flow_id, flow.name].filter(Boolean).join(' ').toLowerCase().includes(kw),
  )
})

async function load(): Promise<void> {
  loading.value = true
  try {
    flows.value = (await listFlows()).flows
    errorMessage.value = ''
  } catch (error) {
    errorMessage.value = describeError(error, '加载流程列表失败')
  } finally {
    loading.value = false
  }
}

function resetDialog(): void {
  newFlowID.value = ''
  definitionText.value = starterDefinition()
  validation.value = null
}

function openCreate(): void {
  resetDialog()
  dialogVisible.value = true
}

function parseDefinition(): FlowWriteRequest | null {
  let parsed: unknown
  try {
    parsed = JSON.parse(definitionText.value)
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

async function handleValidate(): Promise<void> {
  const flowId = newFlowID.value.trim()
  if (!flowId) {
    ElMessage.warning('请先填写 flow_id')
    return
  }
  const body = parseDefinition()
  if (!body) return
  validating.value = true
  try {
    validation.value = await validateFlow(flowId, body)
  } catch (error) {
    ElMessage.error(describeError(error, '流程校验失败'))
  } finally {
    validating.value = false
  }
}

function formatJSON(): void {
  try {
    definitionText.value = JSON.stringify(JSON.parse(definitionText.value), null, 2)
  } catch (error) {
    ElMessage.error(`JSON 语法错误：${error instanceof Error ? error.message : '无法解析'}`)
  }
}

async function submit(): Promise<void> {
  const flowId = newFlowID.value.trim()
  if (!flowId) {
    ElMessage.warning('请输入 flow_id（小写字母、数字、-、_）')
    return
  }
  const body = parseDefinition()
  if (!body) return
  submitting.value = true
  try {
    const result = await runConfigWrite(
      () => createFlow({ ...body, flow_id: flowId }),
      {
        successMessage: '流程已创建并发布为 v1',
        pendingMessage: '流程已创建，配置快照正在后台生效；请勿重复提交。',
        fallbackError: '创建流程失败',
        onConflict: load,
      },
    )
    if (result.outcome === 'saved' || result.outcome === 'pending') {
      dialogVisible.value = false
      await load()
      void router.push({ name: 'flow-edit', params: { flowId } })
    }
  } finally {
    submitting.value = false
  }
}

function issueLocation(issue: FlowIssue): string {
  return issue.node_id ? `节点 ${issue.node_id}` : '流程'
}

function openEdit(flow: FlowSummary): void {
  void router.push({ name: 'flow-edit', params: { flowId: flow.flow_id } })
}

onMounted(() => {
  void load()
})
</script>

<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">流程管理</h2>
      <div class="header-actions">
        <el-button :loading="loading" :icon="Refresh" @click="load">刷新</el-button>
        <el-button type="primary" :icon="Plus" @click="openCreate">新建流程</el-button>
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
        <el-input v-model="keyword" placeholder="搜索 flow_id / 名称" clearable class="filter-input" />
      </div>

      <el-table :data="filteredFlows" v-loading="loading" empty-text="暂无流程">
        <el-table-column prop="flow_id" label="Flow ID" min-width="150" />
        <el-table-column prop="name" label="名称" min-width="180" />
        <el-table-column label="最新版本" width="100">
          <template #default="{ row }">v{{ row.latest_version }}</template>
        </el-table-column>
        <el-table-column label="当前发布" width="100">
          <template #default="{ row }">
            <el-tag size="small" type="success">v{{ row.active_version }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="更新时间" width="165">
          <template #default="{ row }">{{ formatDateTime(row.updated_at) }}</template>
        </el-table-column>
        <el-table-column label="操作" width="100" fixed="right">
          <template #default="{ row }">
            <el-button link type="primary" @click="openEdit(row)">编辑</el-button>
          </template>
        </el-table-column>
      </el-table>
      <div class="hint">流程定义与校验细节见 docs/flows.md；画布可视化编辑在后续阶段提供。</div>
    </el-card>

    <el-dialog v-model="dialogVisible" title="新建流程" width="820px" destroy-on-close>
      <el-form label-width="90px" @submit.prevent="submit">
        <el-form-item label="Flow ID" required>
          <el-input v-model="newFlowID" placeholder="小写字母、数字、-、_，例如 support_main" />
        </el-form-item>
        <el-form-item label="流程定义">
          <div class="editor-wrap">
            <div class="editor-toolbar">
              <span class="hint-inline">
                可编辑 JSON（name/start/fallback/variables/exports/nodes），flow_id 使用上方值
              </span>
              <el-button size="small" @click="formatJSON">格式化</el-button>
            </div>
            <JsonEditor v-model="definitionText" min-height="360px" aria-label="新流程定义 JSON" />
          </div>
        </el-form-item>
        <el-form-item v-if="validation" label="校验结果">
          <div class="validation-box">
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
          </div>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="dialogVisible = false">取消</el-button>
        <el-button :loading="validating" @click="handleValidate">校验</el-button>
        <el-button type="primary" :loading="submitting" @click="submit">创建</el-button>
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

.filters {
  margin-bottom: 14px;
}

.filter-input {
  width: 260px;
}

.editor-wrap {
  width: 100%;
}

.editor-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 6px;
}

.hint-inline {
  color: #909399;
  font-size: 12px;
}

.hint {
  margin-top: 10px;
  color: #909399;
  font-size: 12px;
}

.validation-box {
  width: 100%;
}

.issue-list {
  margin-top: 8px;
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
