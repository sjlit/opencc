<script setup lang="ts">
defineOptions({ name: 'record-cdr' })
import { onMounted, ref } from 'vue'

import { useRefreshOnActivated } from '@/composables/useRefreshOnActivated'
import { usePagedList } from '@/composables/usePagedList'
import { useTimeWindowPolicy } from '@/composables/useTimeWindowPolicy'
import { useRouter } from 'vue-router'
import { ElMessage } from 'element-plus'
import { Refresh, Search, View } from '@element-plus/icons-vue'

import { listCDRCalls } from '@/apis/cdr'
import type { CDRCall, CDRCallListQuery } from '@/apis/types'
import { formatDateTime, formatDuration } from '@/utils/format'
import {
  resolveDefaultWindow,
  validateWindow,
  type TimeWindowValue,
} from '@/utils/timeRange'
import { cdrStateLabel, cdrStateTagType, directionLabel } from '@/utils/telephony'
import PolicyErrorAlert from '@/components/PolicyErrorAlert.vue'
import RowActionButton from '@/components/RowActionButton.vue'
import TablePagination from '@/components/TablePagination.vue'
import TimeRangePicker from '@/components/TimeRangePicker.vue'

type CDRCallFilters = Omit<CDRCallListQuery, 'limit' | 'offset'>

const router = useRouter()
const { policy, policyLoading, policyError, ensurePolicy, retryPolicy } = useTimeWindowPolicy('cdr_calls')

const timeRange = ref<TimeWindowValue | null>(null)
const nodeFilter = ref('')
const directionFilter = ref('')
const stateFilter = ref('')
const endReasonFilter = ref('')
const callerFilter = ref('')
const calleeFilter = ref('')
const callerDeviceFilter = ref('')
const agentDeviceFilter = ref('')
const agentUserFilter = ref('')
const dispositionFilter = ref('')

const {
  items: calls,
  total,
  page,
  pageSize,
  loading,
  errorMessage: listError,
  applied,
  load,
  search,
  setPage,
  setPageSize,
} = usePagedList<CDRCall, CDRCallFilters>((query) => listCDRCalls(query), {
  initialFilters: () => ({}),
  errorMessage: '加载通话记录失败',
  pageSize: 50,
})

function buildQuery(): CDRCallFilters | null {
  if (!policy.value || !timeRange.value) return null
  const validation = validateWindow(policy.value, timeRange.value)
  if (!validation.ok) {
    ElMessage.warning(validation.error)
    return null
  }
  const userIdRaw = agentUserFilter.value.trim()
  if (userIdRaw && (!/^\d+$/.test(userIdRaw) || Number(userIdRaw) <= 0)) {
    ElMessage.warning('坐席用户 ID 必须是正整数')
    return null
  }
  return {
    from: timeRange.value.from,
    to: timeRange.value.to,
    node: nodeFilter.value.trim() || undefined,
    direction: directionFilter.value || undefined,
    state: stateFilter.value || undefined,
    end_reason: endReasonFilter.value.trim() || undefined,
    caller: callerFilter.value.trim() || undefined,
    callee: calleeFilter.value.trim() || undefined,
    caller_device_number: callerDeviceFilter.value.trim() || undefined,
    last_agent_device_number: agentDeviceFilter.value.trim() || undefined,
    last_agent_user_id: userIdRaw ? Number(userIdRaw) : undefined,
    disposition_code: dispositionFilter.value.trim() || undefined,
  }
}

function handleSearch(): void {
  const query = buildQuery()
  if (!query) return
  void search(query)
}

function handleReset(): void {
  nodeFilter.value = ''
  directionFilter.value = ''
  stateFilter.value = ''
  endReasonFilter.value = ''
  callerFilter.value = ''
  calleeFilter.value = ''
  callerDeviceFilter.value = ''
  agentDeviceFilter.value = ''
  agentUserFilter.value = ''
  dispositionFilter.value = ''
  if (policy.value) timeRange.value = resolveDefaultWindow(policy.value)
  const query = buildQuery()
  if (query) void search(query)
}

function refresh(): void {
  if (!policy.value || !applied.value.from) return
  void load()
}

function openDetail(row: CDRCall): void {
  void router.push({ name: 'record-cdr-detail', params: { node: row.node, callId: row.call_id } })
}

async function initialize(force = false): Promise<void> {
  const loaded = force ? await retryPolicy() : await ensurePolicy()
  if (!loaded) return
  timeRange.value = resolveDefaultWindow(loaded)
  const query = buildQuery()
  if (query) await search(query)
}

onMounted(() => {
  void initialize()
})

// 保留筛选/分页，切回时刷新一次数据。
useRefreshOnActivated(refresh)
</script>

<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">通话记录</h2>
      <el-button :loading="loading" :icon="Refresh" @click="refresh">刷新</el-button>
    </div>

    <PolicyErrorAlert
      v-if="policyError"
      :message="policyError"
      :loading="policyLoading"
      @retry="initialize(true)"
    />
    <el-alert
      v-if="listError"
      :title="listError"
      type="warning"
      show-icon
      :closable="false"
      class="section"
    />

    <el-card shadow="never">
      <div class="filters">
        <label class="filter-field"><span class="filter-field__label">时间范围</span><TimeRangePicker
          v-if="policy && timeRange"
          v-model="timeRange"
          :policy="policy"
        /></label>
        <label class="filter-field"><span class="filter-field__label">节点</span><el-input v-model="nodeFilter" placeholder="节点" clearable class="filter-input" /></label>
        <label class="filter-field"><span class="filter-field__label">方向</span><el-select v-model="directionFilter" placeholder="方向" clearable class="filter-select">
          <el-option label="呼入" value="inbound" />
          <el-option label="呼出" value="outbound" />
        </el-select></label>
        <label class="filter-field"><span class="filter-field__label">状态</span><el-select v-model="stateFilter" placeholder="状态" clearable class="filter-select">
          <el-option label="已结束" value="ended" />
          <el-option label="已中断" value="interrupted" />
          <el-option label="已桥接" value="bridged" />
          <el-option label="已应答" value="answered" />
          <el-option label="结束中" value="ending" />
        </el-select></label>
        <label class="filter-field"><span class="filter-field__label">结束原因</span><el-input v-model="endReasonFilter" placeholder="结束原因" clearable class="filter-input" /></label>
        <label class="filter-field"><span class="filter-field__label">主叫号码</span><el-input v-model="callerFilter" placeholder="主叫号码" clearable class="filter-input" /></label>
        <label class="filter-field"><span class="filter-field__label">被叫号码</span><el-input v-model="calleeFilter" placeholder="被叫号码" clearable class="filter-input" /></label>
        <label class="filter-field"><span class="filter-field__label">主叫分机</span><el-input v-model="callerDeviceFilter" placeholder="主叫分机" clearable class="filter-input" /></label>
        <label class="filter-field"><span class="filter-field__label">接听坐席分机</span><el-input v-model="agentDeviceFilter" placeholder="接听坐席分机" clearable class="filter-input" /></label>
        <label class="filter-field"><span class="filter-field__label">坐席用户 ID</span><el-input v-model="agentUserFilter" placeholder="坐席用户 ID" clearable class="filter-input" /></label>
        <label class="filter-field"><span class="filter-field__label">结果码</span><el-input v-model="dispositionFilter" placeholder="结果码，如 sold" clearable class="filter-input" /></label>
        <el-button type="primary" :icon="Search" @click="handleSearch">查询</el-button>
        <el-button @click="handleReset">重置</el-button>
      </div>

      <el-table border :data="calls" v-loading="loading" empty-text="没有符合条件的通话记录">
        <el-table-column label="状态" width="100">
          <template #default="{ row }">
            <el-tag size="small" :type="cdrStateTagType(row.state)">{{ cdrStateLabel(row.state) }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="开始时间" width="165">
          <template #default="{ row }">{{ formatDateTime(row.started_at) }}</template>
        </el-table-column>
        <el-table-column label="方向" width="70">
          <template #default="{ row }">{{ directionLabel(row.direction) }}</template>
        </el-table-column>
        <el-table-column label="主叫 / 被叫" min-width="160">
          <template #default="{ row }">
            <div>{{ row.caller || '-' }}</div>
            <div class="muted">→ {{ row.callee || '-' }}</div>
          </template>
        </el-table-column>
        <el-table-column label="队列 / 坐席" min-width="150">
          <template #default="{ row }">
            <div>{{ row.last_queue_name || '-' }}</div>
            <div class="muted">{{ row.last_agent_username || '-' }} ({{ row.last_agent_device_number || '-' }})</div>
          </template>
        </el-table-column>
        <el-table-column label="通话时长" width="100">
          <template #default="{ row }">{{ formatDuration(row.bill_seconds) }}</template>
        </el-table-column>
        <el-table-column label="结果码" min-width="140">
          <template #default="{ row }">
            <template v-if="row.disposition && (row.disposition.label || row.disposition.code)">
              <div>{{ row.disposition.label || row.disposition.code }}</div>
              <div v-if="row.disposition.label && row.disposition.code" class="muted">
                {{ row.disposition.code }}
              </div>
            </template>
            <span v-else class="muted">-</span>
          </template>
        </el-table-column>
        <el-table-column label="排队等待" width="100">
          <template #default="{ row }">{{ formatDuration(row.queue_wait_seconds) }}</template>
        </el-table-column>
        <el-table-column label="结束原因" min-width="110">
          <template #default="{ row }">{{ row.end_reason || '-' }}</template>
        </el-table-column>
        <el-table-column label="Call ID / 节点" min-width="170">
          <template #default="{ row }">
            <el-tooltip :content="row.call_id" placement="top">
              <span class="mono">{{ row.call_id.slice(0, 12) }}…</span>
            </el-tooltip>
            <div class="muted">{{ row.node }}</div>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="56" fixed="right">
          <template #default="{ row }">
            <RowActionButton :icon="View" label="详情" @click="openDetail(row)" />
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
  </div>
</template>

<style scoped>
.section {
  margin-bottom: 16px;
}







.mono {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 12px;
  cursor: default;
}

.muted {
  color: var(--oc-text-3);
  font-size: 12px;
}
</style>
