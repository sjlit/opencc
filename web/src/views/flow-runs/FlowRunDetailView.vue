<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ArrowLeft, Refresh } from '@element-plus/icons-vue'

import { getFlowRun } from '@/apis/flowRuns'
import type { FlowRunDetail } from '@/apis/types'
import { describeError } from '@/utils/errors'
import { formatDateTime, formatDurationMs } from '@/utils/format'
import { flowResultLabel, flowRunStatusLabel, flowRunStatusTagType } from '@/utils/telephony'

const route = useRoute()
const router = useRouter()

const loading = ref(false)
const errorMessage = ref('')
const detail = ref<FlowRunDetail | null>(null)

const variablesText = computed(() => {
  const vars = detail.value?.run.variables
  if (!vars || Object.keys(vars).length === 0) return ''
  return JSON.stringify(vars, null, 2)
})

async function load(): Promise<void> {
  loading.value = true
  errorMessage.value = ''
  try {
    detail.value = await getFlowRun(String(route.params.runId ?? ''))
  } catch (error) {
    detail.value = null
    errorMessage.value = describeError(error, '加载流程运行详情失败')
  } finally {
    loading.value = false
  }
}

function stepArguments(raw?: string): string {
  if (!raw) return '-'
  try {
    return JSON.stringify(JSON.parse(raw))
  } catch {
    return raw
  }
}

function stepDuration(started: string, ended: string): string {
  const delta = new Date(ended).getTime() - new Date(started).getTime()
  if (!Number.isFinite(delta)) return '-'
  return formatDurationMs(delta)
}

function goBack(): void {
  void router.push({ name: 'flow-runs' })
}

function openCall(): void {
  if (!detail.value) return
  void router.push({
    name: 'cdr-detail',
    params: { node: detail.value.run.node, callId: detail.value.run.call_id },
  })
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
        <h2 class="page-title">流程记录详情</h2>
      </div>
      <div class="header-actions">
        <el-button :loading="loading" :icon="Refresh" @click="load">刷新</el-button>
        <el-button v-if="detail" link type="primary" @click="openCall">查看通话记录</el-button>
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

    <template v-if="detail">
      <el-card shadow="never" class="section" v-loading="loading">
        <template #header>
          <div class="card-header">
            <span>运行信息</span>
            <el-tag :type="flowRunStatusTagType(detail.run.status)" size="small">
              {{ flowRunStatusLabel(detail.run.status) }}
            </el-tag>
          </div>
        </template>
        <el-descriptions :column="3" border>
          <el-descriptions-item label="Run ID">{{ detail.run.id }}</el-descriptions-item>
          <el-descriptions-item label="流程">
            {{ detail.run.flow_id }} v{{ detail.run.flow_version }}
          </el-descriptions-item>
          <el-descriptions-item label="Domain">{{ detail.run.domain }}</el-descriptions-item>
          <el-descriptions-item label="Call ID">{{ detail.run.call_id }}</el-descriptions-item>
          <el-descriptions-item label="节点">{{ detail.run.node }}</el-descriptions-item>
          <el-descriptions-item label="Leg ID">{{ detail.run.leg_id || '-' }}</el-descriptions-item>
          <el-descriptions-item label="当前节点">{{ detail.run.current_node || '-' }}</el-descriptions-item>
          <el-descriptions-item label="结束原因">{{ detail.run.end_reason || '-' }}</el-descriptions-item>
          <el-descriptions-item label="耗时">{{ formatDurationMs(detail.run.duration_ms) }}</el-descriptions-item>
          <el-descriptions-item label="开始时间">{{ formatDateTime(detail.run.started_at) }}</el-descriptions-item>
          <el-descriptions-item label="更新时间">{{ formatDateTime(detail.run.updated_at) }}</el-descriptions-item>
          <el-descriptions-item label="结束时间">{{ formatDateTime(detail.run.ended_at) }}</el-descriptions-item>
        </el-descriptions>
        <div v-if="variablesText" class="variables">
          <div class="variables-title">变量</div>
          <pre class="code-block">{{ variablesText }}</pre>
        </div>
      </el-card>

      <el-card shadow="never">
        <template #header>节点执行步骤（{{ detail.steps.length }}）</template>
        <el-table border :data="detail.steps" empty-text="没有步骤记录" size="small">
          <el-table-column prop="seq" label="序号" width="70" />
          <el-table-column prop="node_id" label="节点 ID" width="130" />
          <el-table-column prop="title" label="标题" width="120" />
          <el-table-column prop="runnable" label="类型" width="110" />
          <el-table-column label="结果" width="100">
            <template #default="{ row }">{{ flowResultLabel(row.result) }}</template>
          </el-table-column>
          <el-table-column label="参数" min-width="220">
            <template #default="{ row }">
              <span class="mono">{{ stepArguments(row.arguments) }}</span>
            </template>
          </el-table-column>
          <el-table-column label="错误" min-width="140">
            <template #default="{ row }">{{ row.error || '-' }}</template>
          </el-table-column>
          <el-table-column label="开始" width="160">
            <template #default="{ row }">{{ formatDateTime(row.started_at) }}</template>
          </el-table-column>
          <el-table-column label="耗时" width="90">
            <template #default="{ row }">{{ stepDuration(row.started_at, row.ended_at) }}</template>
          </el-table-column>
        </el-table>
      </el-card>
    </template>

    <el-empty v-else-if="!loading && !errorMessage" description="未找到流程运行记录" />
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

.card-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.variables {
  margin-top: 14px;
}

.variables-title {
  font-size: 13px;
  color: var(--oc-text-2);
  margin-bottom: 6px;
}

.code-block {
  margin: 0;
  padding: 10px;
  background: var(--oc-bg-page);
  border-radius: 4px;
  font-size: 12px;
  overflow: auto;
  max-height: 240px;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
}

.mono {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 12px;
  word-break: break-all;
}
</style>
