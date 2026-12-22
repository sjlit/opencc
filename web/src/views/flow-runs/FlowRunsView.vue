<script setup lang="ts">
defineOptions({ name: 'flow-runs' })
import { onMounted, ref } from 'vue'

import { useRefreshOnActivated } from '@/composables/useRefreshOnActivated'
import { usePagedList } from '@/composables/usePagedList'
import { useTimeWindowPolicy } from '@/composables/useTimeWindowPolicy'
import { useRouter } from 'vue-router'
import { ElMessage } from 'element-plus'
import { Refresh, Search, View } from '@element-plus/icons-vue'

import { getFlowRunStats, listFlowRuns } from '@/apis/flowRuns'
import type { FlowRun, FlowRunListQuery, FlowRunStats } from '@/apis/types'
import TablePagination from '@/components/TablePagination.vue'
import PolicyErrorAlert from '@/components/PolicyErrorAlert.vue'
import RowActionButton from '@/components/RowActionButton.vue'
import TimeRangePicker from '@/components/TimeRangePicker.vue'
import { describeError } from '@/utils/errors'
import { formatDateTime, formatDurationMs } from '@/utils/format'
import {
  resolveDefaultWindow,
  validateWindow,
  type TimeWindowValue,
} from '@/utils/timeRange'
import { flowRunStatusLabel, flowRunStatusTagType } from '@/utils/telephony'

const router = useRouter()
const { policy, policyLoading, policyError, ensurePolicy, retryPolicy } = useTimeWindowPolicy('flow_runs')

const statusOptions = [
  'running',
  'waiting',
  'handed_off',
  'completed',
  'fallback_failed',
  'no_route',
  'max_steps',
  'canceled',
  'interrupted',
]

const timeRange = ref<TimeWindowValue | null>(null)
const callIdFilter = ref('')
const flowIdFilter = ref('')
const statusFilter = ref('')

type FlowRunFilters = Pick<FlowRunListQuery, 'call_id' | 'flow_id' | 'status' | 'from' | 'to'>

const {
  items: runs,
  total,
  page,
  pageSize,
  loading,
  errorMessage,
  applied,
  load,
  search,
  setPage,
  setPageSize,
} = usePagedList<FlowRun, FlowRunFilters>((query) => listFlowRuns(query), {
  initialFilters: () => ({}),
  errorMessage: '加载流程运行记录失败',
  pageSize: 20,
})

const statsLoading = ref(false)
const statsError = ref('')
const stats = ref<FlowRunStats[]>([])

function buildFilters(): FlowRunFilters | null {
  if (!policy.value || !timeRange.value) return null
  const validation = validateWindow(policy.value, timeRange.value, new Date())
  if (!validation.ok) {
    ElMessage.warning(validation.error)
    return null
  }
  return {
    from: timeRange.value.from,
    to: timeRange.value.to,
    call_id: callIdFilter.value.trim() || undefined,
    flow_id: flowIdFilter.value.trim() || undefined,
    status: statusFilter.value || undefined,
  }
}

async function fetchStats(filters: FlowRunFilters): Promise<void> {
  statsLoading.value = true
  try {
    stats.value = await getFlowRunStats({
      flow_id: filters.flow_id || undefined,
      status: filters.status || undefined,
      from: filters.from,
      to: filters.to,
    })
    statsError.value = ''
  } catch (error) {
    statsError.value = describeError(error, '加载流程运行统计失败')
  } finally {
    statsLoading.value = false
  }
}

function handleSearch(): void {
  const filters = buildFilters()
  if (!filters) return
  void search(filters)
  void fetchStats(filters)
}

function handleStatsRefresh(): void {
  const filters = buildFilters()
  if (!filters) return
  void fetchStats(filters)
}

function handleReset(): void {
  callIdFilter.value = ''
  flowIdFilter.value = ''
  statusFilter.value = ''
  if (policy.value) timeRange.value = resolveDefaultWindow(policy.value)
  const filters = buildFilters()
  if (!filters) return
  void search(filters)
  void fetchStats(filters)
}

function refresh(): void {
  if (!policy.value || !applied.value.from) return
  void load()
  void fetchStats(applied.value)
}

function openRun(run: FlowRun): void {
  void router.push({ name: 'flow-run-detail', params: { runId: run.id } })
}

async function initialize(force = false): Promise<void> {
  const loaded = force ? await retryPolicy() : await ensurePolicy()
  if (!loaded) return
  timeRange.value = resolveDefaultWindow(loaded)
  const filters = buildFilters()
  if (!filters) return
  await search(filters)
  await fetchStats(filters)
}

onMounted(() => {
  void initialize()
})

useRefreshOnActivated(refresh)
</script>

<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">流程记录</h2>
      <el-button :loading="loading" :icon="Refresh" @click="handleSearch">刷新</el-button>
    </div>

    <PolicyErrorAlert
      v-if="policyError"
      :message="policyError"
      :loading="policyLoading"
      @retry="initialize(true)"
    />
    <el-alert
      v-if="errorMessage"
      :title="errorMessage"
      type="warning"
      show-icon
      :closable="false"
      class="section"
    />

    <el-card shadow="never" class="section">
      <div class="filters">
        <label class="filter-field"><span class="filter-field__label">时间范围</span><TimeRangePicker
          v-if="policy && timeRange"
          v-model="timeRange"
          :policy="policy"
        /></label>
        <label class="filter-field"><span class="filter-field__label">Call ID</span><el-input v-model="callIdFilter" placeholder="Call ID" clearable class="filter-input" /></label>
        <label class="filter-field"><span class="filter-field__label">Flow ID</span><el-input v-model="flowIdFilter" placeholder="Flow ID" clearable class="filter-input" /></label>
        <label class="filter-field"><span class="filter-field__label">状态</span><el-select v-model="statusFilter" placeholder="状态" clearable class="filter-select">
          <el-option
            v-for="option in statusOptions"
            :key="option"
            :label="flowRunStatusLabel(option)"
            :value="option"
          />
        </el-select></label>
        <el-button type="primary" :icon="Search" @click="handleSearch">查询</el-button>
        <el-button @click="handleReset">重置</el-button>
      </div>

      <el-table border :data="runs" v-loading="loading" empty-text="没有符合条件的流程运行">
        <el-table-column label="开始时间" width="165">
          <template #default="{ row }">{{ formatDateTime(row.started_at) }}</template>
        </el-table-column>
        <el-table-column label="流程 / 版本" width="150">
          <template #default="{ row }">{{ row.flow_id }} v{{ row.flow_version }}</template>
        </el-table-column>
        <el-table-column label="状态" width="120">
          <template #default="{ row }">
            <el-tag size="small" :type="flowRunStatusTagType(row.status)">
              {{ flowRunStatusLabel(row.status) }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="当前 / 结束节点" min-width="140">
          <template #default="{ row }">
            <div>{{ row.current_node || '-' }}</div>
            <div v-if="row.end_reason" class="muted">{{ row.end_reason }}</div>
          </template>
        </el-table-column>
        <el-table-column label="Call ID / 节点" min-width="190">
          <template #default="{ row }">
            <span class="mono">{{ row.call_id }}</span>
            <div class="muted">{{ row.node }}</div>
          </template>
        </el-table-column>
        <el-table-column label="耗时" width="100">
          <template #default="{ row }">{{ formatDurationMs(row.duration_ms) }}</template>
        </el-table-column>
        <el-table-column label="Run ID" width="180">
          <template #default="{ row }">
            <span class="mono">{{ row.id }}</span>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="56" fixed="right">
          <template #default="{ row }">
            <RowActionButton :icon="View" label="详情" @click="openRun(row)" />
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

    <el-card shadow="never">
      <template #header>
        <div class="card-header">
          <span>运行统计</span>
          <div class="stats-filters">
            <el-button type="primary" :loading="statsLoading" @click="handleStatsRefresh">统计</el-button>
          </div>
        </div>
      </template>
      <el-alert
        v-if="statsError"
        :title="statsError"
        type="warning"
        show-icon
        :closable="false"
        class="section"
      />
      <el-table border :data="stats" v-loading="statsLoading" empty-text="没有统计数据" size="small">
        <el-table-column prop="flow_id" label="流程" min-width="140" />
        <el-table-column prop="flow_version" label="版本" width="80" />
        <el-table-column label="状态" width="130">
          <template #default="{ row }">
            <el-tag size="small" :type="flowRunStatusTagType(row.status)">
              {{ flowRunStatusLabel(row.status) }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column prop="count" label="运行次数" width="110" />
        <el-table-column label="平均耗时" width="120">
          <template #default="{ row }">{{ formatDurationMs(row.avg_duration_ms) }}</template>
        </el-table-column>
        <el-table-column label="最大耗时" width="120">
          <template #default="{ row }">{{ formatDurationMs(row.max_duration_ms) }}</template>
        </el-table-column>
      </el-table>
    </el-card>
  </div>
</template>

<style scoped>
.section {
  margin-bottom: 16px;
}




.filter-limit {
  width: 140px;
}



.card-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}

.stats-filters {
  display: flex;
  align-items: center;
  gap: 8px;
}

.hint {
  margin-top: 10px;
  color: var(--oc-text-3);
  font-size: 12px;
}

.mono {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 12px;
}

.muted {
  color: var(--oc-text-3);
  font-size: 12px;
}
</style>
