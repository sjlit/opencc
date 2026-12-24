<script setup lang="ts">
defineOptions({ name: 'report-operation' })
import { computed, onMounted, ref, watch } from 'vue'

import { useRefreshOnActivated } from '@/composables/useRefreshOnActivated'
import { useTimeWindowPolicy } from '@/composables/useTimeWindowPolicy'
import dayjs from 'dayjs'
import { ElMessage } from 'element-plus'
import { Download, Refresh, View } from '@element-plus/icons-vue'

import { ApiError } from '@/apis/request'
import { listAgents } from '@/apis/agents'
import { listQueueOptions } from '@/apis/options'
import {
  exportAgentReport,
  exportCallReport,
  exportQueueReport,
  getAgentReport,
  getAgentTimeline,
  getCallReport,
  getQueueReport,
  type AgentReport,
  type AgentRow,
  type CallReport,
  type QueueReport,
  type TimelineInterval,
} from '@/apis/reports'
import type { AgentState, QueueOptionItem } from '@/apis/types'
import PolicyErrorAlert from '@/components/PolicyErrorAlert.vue'
import ReportChart from '@/components/ReportChart.vue'
import StatCard from '@/components/StatCard.vue'
import TablePagination from '@/components/TablePagination.vue'
import RowActionButton from '@/components/RowActionButton.vue'
import TimeRangePicker from '@/components/TimeRangePicker.vue'
import { useThemeStore } from '@/stores/theme'
import { getChartPalette } from '@/utils/chartTheme'
import { describeError } from '@/utils/errors'
import { formatDateTime, formatDuration } from '@/utils/format'
import { useQueryPolicyStore } from '@/stores/queryPolicy'
import { addToRFC3339, formatInSystemTime } from '@/utils/systemTime'
import {
  resolveDefaultWindow,
  validateWindow,
  type TimeWindowValue,
} from '@/utils/timeRange'

type ReportTab = 'calls' | 'queues' | 'agents'

const theme = useThemeStore()
const palette = computed(() => getChartPalette(theme.resolved))

const { policy, policyLoading, policyError, ensurePolicy, retryPolicy } = useTimeWindowPolicy('reports')
const policyStore = useQueryPolicyStore()
const systemTimezone = computed(() => policyStore.timezone || '系统时区')
const { policy: timelinePolicy } = useTimeWindowPolicy('report_timeline')

const activeTab = ref<ReportTab>('calls')
const timeRange = ref<TimeWindowValue | null>(null)
const interval = ref<'hour' | 'day'>('hour')
const direction = ref('')
const queueName = ref('')
const agentUserId = ref<number | undefined>(undefined)

const queues = ref<QueueOptionItem[]>([])
const agents = ref<AgentState[]>([])

const loading = ref(false)
const exporting = ref(false)
const errorMessage = ref('')
const reportDataUntil = computed(() => {
  if (activeTab.value === 'calls') return callReport.value?.data_until ?? ''
  if (activeTab.value === 'queues') return queueReport.value?.data_until ?? ''
  return agentReport.value?.data_until ?? ''
})

const callReport = ref<CallReport | null>(null)
const queueReport = ref<QueueReport | null>(null)
const agentReport = ref<AgentReport | null>(null)

const timelineVisible = ref(false)
const timelineLoading = ref(false)
const timelineError = ref('')
const timelineTitle = ref('')
const timelineNote = ref('')
const timelineRows = ref<TimelineInterval[]>([])
const timelineTotal = ref(0)
const timelinePage = ref(1)
const timelinePageSize = ref(20)
let timelineUserId: number | null = null
const timelineRange = ref<TimeWindowValue | null>(null)

const STATE_LABELS: Record<string, string> = {
  logged_out: '未登录',
  idle: '空闲',
  unavailable: '未注册',
  paused: '暂停',
  ringing: '振铃',
  talking: '通话中',
  wrap_up: '话后/冷却',
}

const STATE_TAG_TYPES: Record<string, 'success' | 'warning' | 'info' | 'danger' | 'primary'> = {
  idle: 'success',
  unavailable: 'info',
  paused: 'warning',
  ringing: 'primary',
  talking: 'danger',
  wrap_up: 'warning',
}

function queryBase(): { from: string; to: string } | null {
  if (!policy.value || !timeRange.value) return null
  const validation = validateWindow(policy.value, timeRange.value)
  if (!validation.ok) {
    ElMessage.warning(validation.error)
    return null
  }
  return {
    from: timeRange.value.from,
    to: timeRange.value.to,
  }
}

function prettyBucket(value: string): string {
  return formatInSystemTime(value, interval.value === 'day' ? 'MM-DD' : 'MM-DD HH:mm')
}

const callChartOption = computed(() => {
  const p = palette.value
  const report = callReport.value
  if (!report) return {}
  const labels = report.series.map((item) => prettyBucket(item.bucket))
  const empty = labels.length === 0
  return {
    tooltip: { trigger: 'axis' },
    legend: { data: ['总量', '已应答', '未应答'] },
    grid: { left: 40, right: 20, top: 40, bottom: 40 },
    xAxis: { type: 'category', data: empty ? ['无数据'] : labels },
    yAxis: { type: 'value', minInterval: 1 },
    series: [
      { name: '总量', type: 'bar', emphasis: { focus: 'series' }, data: empty ? [0] : report.series.map((item) => item.total), itemStyle: { color: p.primary } },
      { name: '已应答', type: 'bar', data: empty ? [0] : report.series.map((item) => item.answered), itemStyle: { color: p.success } },
      { name: '未应答', type: 'bar', data: empty ? [0] : report.series.map((item) => item.unanswered), itemStyle: { color: p.warning } },
    ],
  }
})

const queueChartOption = computed(() => {
  const p = palette.value
  const report = queueReport.value
  if (!report) return {}
  const labels = report.series.map((item) => prettyBucket(item.bucket))
  const empty = labels.length === 0
  const axis = empty ? ['无数据'] : labels
  return {
    tooltip: { trigger: 'axis' },
    legend: { data: ['应答', '放弃', '超时', 'SLA%'] },
    grid: { left: 44, right: 48, top: 44, bottom: 40 },
    xAxis: { type: 'category', data: axis },
    yAxis: [
      { type: 'value', name: '次数', minInterval: 1 },
      { type: 'value', name: 'SLA%', min: 0, max: 100, axisLabel: { formatter: '{value}%' } },
    ],
    series: [
      { name: '应答', type: 'bar', data: empty ? [0] : report.series.map((item) => item.answered), itemStyle: { color: p.success } },
      { name: '放弃', type: 'bar', data: empty ? [0] : report.series.map((item) => item.abandoned), itemStyle: { color: p.warning } },
      { name: '超时', type: 'bar', data: empty ? [0] : report.series.map((item) => item.timeout), itemStyle: { color: p.danger } },
      { name: 'SLA%', type: 'line', yAxisIndex: 1, data: empty ? [0] : report.series.map((item) => item.service_level_pct), itemStyle: { color: p.primary } },
    ],
  }
})

const agentChartOption = computed(() => {
  const p = palette.value
  const report = agentReport.value
  if (!report) return {}
  const rows = report.agents.filter((row) => row.logged_in_seconds > 0 || row.offered > 0)
  const labels = rows.map((row) => row.display_name || row.username || `#${row.user_id}`)
  const minutes = (value: number) => Math.round((value / 60) * 10) / 10
  const states: Array<[keyof AgentRow, string, string]> = [
    ['idle_seconds', '空闲', p.success],
    ['unavailable_seconds', '未注册', p.muted],
    ['paused_seconds', '暂停', p.warning],
    ['ringing_seconds', '振铃', p.primary],
    ['talking_seconds', '通话', p.danger],
    ['wrap_up_seconds', '话后/冷却', p.violet],
  ]
  return {
    tooltip: {
      trigger: 'axis',
      axisPointer: { type: 'shadow' },
      valueFormatter: (value: number) => `${value} 分钟`,
    },
    legend: { data: states.map((item) => item[1]) },
    grid: { left: 44, right: 24, top: 48, bottom: 48 },
    xAxis: { type: 'category', data: labels.length > 0 ? labels : ['无数据'], axisLabel: { rotate: labels.length > 8 ? 30 : 0 } },
    yAxis: { type: 'value', name: '分钟' },
    series: states.map(([key, name, color]) => ({
      name,
      type: 'bar',
      stack: 'state',
      barMaxWidth: 36,
      itemStyle: { color },
      data: rows.length > 0 ? rows.map((row) => minutes(Number(row[key] ?? 0))) : [0],
    })),
  }
})

async function loadDirectories(): Promise<void> {
  const [queueResult, agentResult] = await Promise.allSettled([listQueueOptions({ limit: 200 }), listAgents()])
  if (queueResult.status === 'fulfilled') queues.value = queueResult.value
  if (agentResult.status === 'fulfilled') agents.value = agentResult.value.agents
}

async function loadActiveTab(): Promise<void> {
  const base = queryBase()
  if (!base) return
  loading.value = true
  errorMessage.value = ''
  try {
    if (activeTab.value === 'calls') {
      callReport.value = await getCallReport({
        ...base,
        interval: interval.value,
        direction: direction.value || undefined,
      })
    } else if (activeTab.value === 'queues') {
      queueReport.value = await getQueueReport({
        ...base,
        interval: interval.value,
        queue_name: queueName.value || undefined,
      })
    } else {
      agentReport.value = await getAgentReport({
        ...base,
        user_id: agentUserId.value,
      })
    }
  } catch (error) {
    errorMessage.value = error instanceof ApiError && error.code === 'REPORT_RECOMPUTING'
      ? '报表历史数据正在重算，请稍后刷新'
      : describeError(error, '加载报表失败')
  } finally {
    loading.value = false
  }
}

async function handleExport(): Promise<void> {
  const base = queryBase()
  if (!base || exporting.value) return
  exporting.value = true
  try {
    if (activeTab.value === 'calls') {
      await exportCallReport({ ...base, interval: interval.value, direction: direction.value || undefined })
    } else if (activeTab.value === 'queues') {
      await exportQueueReport({ ...base, interval: interval.value, queue_name: queueName.value || undefined })
    } else {
      await exportAgentReport({ ...base, user_id: agentUserId.value })
    }
    ElMessage.success('CSV 导出已开始')
  } catch (error) {
    ElMessage.error(describeError(error, '导出报表失败'))
  } finally {
    exporting.value = false
  }
}

async function loadTimeline(): Promise<void> {
  if (!timelineUserId || !timelineRange.value) return
  timelineLoading.value = true
  timelineError.value = ''
  try {
    const result = await getAgentTimeline(timelineUserId, {
      from: timelineRange.value.from,
      to: timelineRange.value.to,
      limit: timelinePageSize.value,
      offset: (timelinePage.value - 1) * timelinePageSize.value,
    })
    timelineRows.value = result.intervals
    timelineTotal.value = result.total
  } catch (error) {
    timelineError.value = describeError(error, '加载状态时间线失败')
  } finally {
    timelineLoading.value = false
  }
}

async function openTimeline(row: AgentRow): Promise<void> {
  if (!timeRange.value || !timelinePolicy.value) return
  const fromDate = dayjs(timeRange.value.from)
  const toDate = dayjs(timeRange.value.to)
  if (!fromDate.isValid() || !toDate.isValid() || !fromDate.isBefore(toDate)) return
  let from = timeRange.value.from
  timelineNote.value = ''
  if (toDate.diff(fromDate, 'hour', true) > 7 * 24) {
    from = addToRFC3339(timeRange.value.to, -7, 'day')
    timelineNote.value = '状态时间线最多查询 7 天，已自动截取范围末尾 7 天。'
  }
  timelineVisible.value = true
  timelineLoading.value = true
  timelineError.value = ''
  timelineRows.value = []
  timelineTotal.value = 0
  timelinePage.value = 1
  timelineUserId = row.user_id
  timelineRange.value = { from, to: timeRange.value.to }
  timelineTitle.value = `${row.display_name || row.username || `用户 #${row.user_id}`} · 状态时间线`
  await loadTimeline()
}

function handleTimelineRangeChange(value: TimeWindowValue): void {
  timelineRange.value = value
  timelinePage.value = 1
  timelineNote.value = ''
  void loadTimeline()
}

function handleTimelinePageChange(next: number): void {
  timelinePage.value = next
  void loadTimeline()
}

function handleTimelineSizeChange(size: number): void {
  timelinePageSize.value = size
  timelinePage.value = 1
  void loadTimeline()
}

function rowLabel(row: AgentRow): string {
  return row.display_name || row.username || `#${row.user_id}`
}

watch([activeTab, interval, direction, queueName, agentUserId], () => {
  void loadActiveTab()
})

async function initialize(force = false): Promise<void> {
  const loaded = force ? await retryPolicy() : await ensurePolicy()
  if (!loaded) return
  if (!timeRange.value) timeRange.value = resolveDefaultWindow(loaded)
  void loadDirectories()
  await loadActiveTab()
}

onMounted(() => {
  void initialize()
})

useRefreshOnActivated(() => {
  void loadDirectories()
  void loadActiveTab()
})

function handleSearch(): void {
  void loadActiveTab()
}
</script>

<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">运营报表</h2>
      <div class="header-actions">
        <el-button :loading="loading" :icon="Refresh" @click="loadActiveTab">刷新</el-button>
        <el-button :loading="exporting" :icon="Download" @click="handleExport">导出 CSV</el-button>
      </div>
    </div>

    <el-card shadow="never" class="section">
      <div class="filters">
        <label class="filter-field"><span class="filter-field__label">时间范围</span><TimeRangePicker
          v-if="policy && timeRange"
          v-model="timeRange"
          :policy="policy"
        /></label>
        <label v-if="activeTab !== 'agents'" class="filter-field"><span class="filter-field__label">间隔</span><el-select v-model="interval" style="width: 110px">
          <el-option label="按小时" value="hour" />
          <el-option label="按天" value="day" />
        </el-select></label>
        <label v-if="activeTab === 'calls'" class="filter-field"><span class="filter-field__label">方向</span><el-select v-model="direction" clearable placeholder="全部方向" class="filter-select">
          <el-option label="呼入" value="inbound" />
          <el-option label="呼出" value="outbound" />
        </el-select></label>
        <label v-if="activeTab === 'queues'" class="filter-field"><span class="filter-field__label">队列</span><el-select v-model="queueName" clearable filterable placeholder="全部队列" class="filter-select">
          <el-option v-for="queue in queues" :key="queue.name" :label="queue.name" :value="queue.name" />
        </el-select></label>
        <label v-if="activeTab === 'agents'" class="filter-field"><span class="filter-field__label">坐席</span><el-select v-model="agentUserId" clearable filterable placeholder="全部坐席" class="filter-select">
          <el-option
            v-for="agent in agents"
            :key="agent.user_id"
            :label="agent.display_name || agent.username || `#${agent.user_id}`"
            :value="agent.user_id"
          />
        </el-select></label>
        <el-button type="primary" @click="handleSearch">查询</el-button>
      </div>
      <div class="hint muted">
        报表仅统计已结束的整点小时，未结束的当前小时不进入报表；时区 {{ systemTimezone }}（服务器系统时区）。SLA 口径为“已应答且等待不超过目标秒数 / 已应答”。
        <template v-if="reportDataUntil"> 数据截至 {{ formatDateTime(reportDataUntil) }}。</template>
      </div>
    </el-card>

    <PolicyErrorAlert
      v-if="policyError"
      :message="policyError"
      :loading="policyLoading"
      @retry="initialize(true)"
    />
    <el-alert v-if="errorMessage" :title="errorMessage" type="error" show-icon :closable="false" class="section" />

    <el-tabs v-model="activeTab" class="section">
      <el-tab-pane label="话务报表" name="calls">
        <template v-if="callReport">
          <div class="kpi-grid">
            <StatCard label="通话总量" :value="callReport.summary.total" />
            <StatCard label="人工应答" :value="callReport.summary.answered" tone="success" />
            <StatCard label="未应答" :value="callReport.summary.unanswered" tone="warning" />
            <StatCard label="系统应答" :value="callReport.summary.system_answered" />
            <StatCard label="平均计费时长" :value="formatDuration(Math.round(callReport.summary.avg_bill_seconds))" />
            <StatCard label="平均坐席通话" :value="formatDuration(Math.round(callReport.summary.avg_agent_talk_seconds))" />
          </div>
          <el-card shadow="never" class="section" v-loading="loading">
            <template #header>话务趋势</template>
            <ReportChart :option="callChartOption" :height="300" />
          </el-card>
          <el-card shadow="never" class="section">
            <template #header>分时段明细</template>
            <el-table border :data="callReport.series" size="small" empty-text="暂无数据">
              <el-table-column label="时段" min-width="160">
                <template #default="{ row }">{{ prettyBucket(row.bucket) }}</template>
              </el-table-column>
              <el-table-column prop="total" label="总量" width="90" />
              <el-table-column prop="answered" label="人工应答" width="100" />
              <el-table-column prop="unanswered" label="未应答" width="90" />
              <el-table-column prop="system_answered" label="系统应答" width="100" />
              <el-table-column label="平均计费" width="110">
                <template #default="{ row }">{{ formatDuration(Math.round(row.avg_bill_seconds)) }}</template>
              </el-table-column>
              <el-table-column label="平均坐席通话" width="120">
                <template #default="{ row }">{{ formatDuration(Math.round(row.avg_agent_talk_seconds)) }}</template>
              </el-table-column>
            </el-table>
          </el-card>
        </template>
        <el-empty v-else-if="!loading" description="暂无话务报表" />
      </el-tab-pane>

      <el-tab-pane label="队列报表" name="queues">
        <template v-if="queueReport">
          <div class="kpi-grid">
            <StatCard label="进入队列" :value="queueReport.summary.offered" />
            <StatCard label="已应答" :value="queueReport.summary.answered" tone="success" />
            <StatCard label="放弃率" :value="`${queueReport.summary.abandonment_rate_pct}%`" tone="warning" />
            <StatCard label="SLA" :value="`${queueReport.summary.service_level_pct}%`" />
            <StatCard label="平均等待" :value="formatDuration(Math.round(queueReport.summary.avg_wait_seconds))" />
            <StatCard label="最长等待" :value="formatDuration(queueReport.summary.max_wait_seconds)" />
          </div>
          <el-card shadow="never" class="section" v-loading="loading">
            <template #header>队列趋势</template>
            <ReportChart :option="queueChartOption" :height="300" />
          </el-card>
          <el-card shadow="never" class="section">
            <template #header>队列汇总</template>
            <el-table border :data="queueReport.queues" size="small" empty-text="暂无数据">
              <el-table-column prop="queue_name" label="队列" min-width="140" />
              <el-table-column prop="offered" label="进入" width="80" />
              <el-table-column prop="answered" label="应答" width="80" />
              <el-table-column prop="abandoned" label="放弃" width="80" />
              <el-table-column prop="timeout" label="超时" width="80" />
              <el-table-column prop="overflow" label="溢出" width="80" />
              <el-table-column prop="unavailable" label="不可用" width="90" />
              <el-table-column prop="unfinished" label="进行中" width="80" />
              <el-table-column label="SLA%" width="90">
                <template #default="{ row }">{{ row.service_level_pct }}%</template>
              </el-table-column>
              <el-table-column label="应答率%" width="90">
                <template #default="{ row }">{{ row.answer_rate_pct }}%</template>
              </el-table-column>
              <el-table-column label="放弃率%" width="90">
                <template #default="{ row }">{{ row.abandonment_rate_pct }}%</template>
              </el-table-column>
              <el-table-column label="平均等待" width="100">
                <template #default="{ row }">{{ formatDuration(Math.round(row.avg_wait_seconds)) }}</template>
              </el-table-column>
              <el-table-column label="平均应答等待" width="120">
                <template #default="{ row }">{{ formatDuration(Math.round(row.avg_answered_wait_seconds)) }}</template>
              </el-table-column>
              <el-table-column label="最长等待" width="100">
                <template #default="{ row }">{{ formatDuration(row.max_wait_seconds) }}</template>
              </el-table-column>
            </el-table>
          </el-card>
        </template>
        <el-empty v-else-if="!loading" description="暂无队列报表" />
      </el-tab-pane>

      <el-tab-pane label="坐席报表" name="agents">
        <template v-if="agentReport">
          <div class="kpi-grid">
            <StatCard label="坐席数" :value="agentReport.agents.length" />
            <StatCard label="登录总时长" :value="formatDuration(agentReport.summary.logged_in_seconds)" />
            <StatCard label="通话总时长" :value="formatDuration(agentReport.summary.talking_seconds)" />
            <StatCard label="排队应答量" :value="agentReport.summary.answered" tone="success" />
            <StatCard label="未接量" :value="agentReport.summary.missed" tone="warning" />
            <StatCard label="综合占用率" :value="`${agentReport.summary.occupancy_pct}%`" />
          </div>
          <el-card shadow="never" class="section" v-loading="loading">
            <template #header>坐席状态时长结构（分钟）</template>
            <ReportChart :option="agentChartOption" :height="320" />
          </el-card>
          <el-card shadow="never" class="section">
            <template #header>坐席明细</template>
            <el-table border :data="agentReport.agents" size="small" empty-text="暂无数据">
              <el-table-column label="坐席" min-width="150">
                <template #default="{ row }">{{ rowLabel(row) }}</template>
              </el-table-column>
              <el-table-column label="登录时长" width="110">
                <template #default="{ row }">{{ formatDuration(row.logged_in_seconds) }}</template>
              </el-table-column>
              <el-table-column label="空闲" width="100">
                <template #default="{ row }">{{ formatDuration(row.idle_seconds) }}</template>
              </el-table-column>
              <el-table-column label="暂停" width="100">
                <template #default="{ row }">{{ formatDuration(row.paused_seconds) }}</template>
              </el-table-column>
              <el-table-column label="振铃" width="100">
                <template #default="{ row }">{{ formatDuration(row.ringing_seconds) }}</template>
              </el-table-column>
              <el-table-column label="通话" width="100">
                <template #default="{ row }">{{ formatDuration(row.talking_seconds) }}</template>
              </el-table-column>
              <el-table-column label="话后/冷却" width="110">
                <template #default="{ row }">{{ formatDuration(row.wrap_up_seconds) }}</template>
              </el-table-column>
              <el-table-column label="未注册" width="100">
                <template #default="{ row }">{{ formatDuration(row.unavailable_seconds) }}</template>
              </el-table-column>
              <el-table-column label="占用率" width="90">
                <template #default="{ row }">{{ row.occupancy_pct }}%</template>
              </el-table-column>
              <el-table-column prop="offered" label="派单" width="80" />
              <el-table-column prop="answered" label="应答" width="80" />
              <el-table-column prop="missed" label="未接" width="80" />
              <el-table-column label="应答通话时长" width="130">
                <template #default="{ row }">{{ formatDuration(row.talk_seconds) }}</template>
              </el-table-column>
              <el-table-column label="操作" width="56" fixed="right">
                <template #default="{ row }">
                  <RowActionButton :icon="View" label="状态时间线" @click="openTimeline(row)" />
                </template>
              </el-table-column>
            </el-table>
          </el-card>
        </template>
        <el-empty v-else-if="!loading" description="暂无坐席报表" />
      </el-tab-pane>
    </el-tabs>

    <el-drawer v-model="timelineVisible" :title="timelineTitle" size="60%" destroy-on-close>
      <div v-if="timelinePolicy && timelineRange" class="filters">
        <label class="filter-field"><span class="filter-field__label">时间范围</span><TimeRangePicker
          v-model="timelineRange"
          :policy="timelinePolicy"
          @change="handleTimelineRangeChange"
        /></label>
      </div>
      <el-alert v-if="timelineNote" :title="timelineNote" type="info" :closable="false" class="section" />
      <el-alert v-if="timelineError" :title="timelineError" type="error" :closable="false" class="section" />
      <el-table border v-loading="timelineLoading" :data="timelineRows" size="small" empty-text="暂无状态记录">
        <el-table-column label="状态" width="110">
          <template #default="{ row }">
            <el-tag size="small" :type="STATE_TAG_TYPES[row.state] || 'info'">
              {{ STATE_LABELS[row.state] || row.state }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column prop="pause_reason" label="暂停原因" width="110">
          <template #default="{ row }">{{ row.pause_reason || '-' }}</template>
        </el-table-column>
        <el-table-column prop="call_id" label="Call ID" min-width="150">
          <template #default="{ row }">{{ row.call_id || '-' }}</template>
        </el-table-column>
        <el-table-column label="开始" width="160">
          <template #default="{ row }">{{ formatDateTime(row.started_at) }}</template>
        </el-table-column>
        <el-table-column label="结束" width="160">
          <template #default="{ row }">{{ row.open ? '进行中' : formatDateTime(row.ended_at) }}</template>
        </el-table-column>
        <el-table-column label="时长" width="100">
          <template #default="{ row }">{{ formatDuration(row.duration_seconds) }}</template>
        </el-table-column>
        <el-table-column prop="end_reason" label="结束方式" width="110" />
      </el-table>
      <TablePagination
        :page="timelinePage"
        :page-size="timelinePageSize"
        :total="timelineTotal"
        @update:page="handleTimelinePageChange"
        @update:page-size="handleTimelineSizeChange"
      />
    </el-drawer>
  </div>
</template>

<style scoped>
.section { margin-bottom: 16px; }
.page-header { display: flex; align-items: center; justify-content: space-between; margin-bottom: 16px; }
.header-actions { display: flex; gap: 8px; }
.hint { font-size: 12px; line-height: 1.6; }
.kpi-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(160px, 1fr)); gap: 12px; margin-bottom: 16px; }
.muted { color: var(--oc-text-3); }
.page-title { margin: 0; }
</style>
