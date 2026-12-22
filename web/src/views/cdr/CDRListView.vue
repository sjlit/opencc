<script setup lang="ts">
defineOptions({ name: 'cdr-list' })
import { onMounted, ref } from 'vue'

import { useRefreshOnActivated } from '@/composables/useRefreshOnActivated'
import { useRouter } from 'vue-router'
import { ElMessage } from 'element-plus'
import { Refresh, Search, View } from '@element-plus/icons-vue'

import { listCDRCalls } from '@/apis/cdr'
import type { CDRCall, CDRCallListQuery } from '@/apis/types'
import { describeError } from '@/utils/errors'
import { formatDateTime, formatDuration } from '@/utils/format'
import { resolveTimeRange, type TimeRangePreset } from '@/utils/timeRange'
import { cdrStateLabel, cdrStateTagType, directionLabel } from '@/utils/telephony'
import RowActionButton from '@/components/RowActionButton.vue'
import TablePagination from '@/components/TablePagination.vue'

const router = useRouter()

const loading = ref(false)
const listError = ref('')
const calls = ref<CDRCall[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(50)

const preset = ref<TimeRangePreset>('all')
const customRange = ref<[Date, Date] | null>(null)
const nodeFilter = ref('')
const directionFilter = ref('')
const stateFilter = ref('')
const endReasonFilter = ref('')
const callerFilter = ref('')
const calleeFilter = ref('')
const callerDeviceFilter = ref('')
const agentDeviceFilter = ref('')
const agentUserFilter = ref('')

const applied = ref<CDRCallListQuery>({})
let requestSeq = 0

function buildQuery(): CDRCallListQuery | null {
  const time = resolveTimeRange(preset.value, customRange.value)
  if (time.error) {
    ElMessage.warning(time.error)
    return null
  }
  const userIdRaw = agentUserFilter.value.trim()
  if (userIdRaw && (!/^\d+$/.test(userIdRaw) || Number(userIdRaw) <= 0)) {
    ElMessage.warning('坐席用户 ID 必须是正整数')
    return null
  }
  return {
    from: time.from,
    to: time.to,
    node: nodeFilter.value.trim() || undefined,
    direction: directionFilter.value || undefined,
    state: stateFilter.value || undefined,
    end_reason: endReasonFilter.value.trim() || undefined,
    caller: callerFilter.value.trim() || undefined,
    callee: calleeFilter.value.trim() || undefined,
    caller_device_number: callerDeviceFilter.value.trim() || undefined,
    last_agent_device_number: agentDeviceFilter.value.trim() || undefined,
    last_agent_user_id: userIdRaw ? Number(userIdRaw) : undefined,
  }
}

async function fetchCalls(): Promise<void> {
  const seq = ++requestSeq
  loading.value = true
  try {
    const response = await listCDRCalls({
      ...applied.value,
      limit: pageSize.value,
      offset: (page.value - 1) * pageSize.value,
    })
    if (seq !== requestSeq) return
    calls.value = response.items
    total.value = response.total
    listError.value = ''
  } catch (error) {
    if (seq !== requestSeq) return
    listError.value = describeError(error, '加载通话记录失败')
  } finally {
    if (seq === requestSeq) loading.value = false
  }
}

function handleSearch(): void {
  const query = buildQuery()
  if (!query) return
  applied.value = query
  page.value = 1
  void fetchCalls()
}

function handleReset(): void {
  preset.value = 'all'
  customRange.value = null
  nodeFilter.value = ''
  directionFilter.value = ''
  stateFilter.value = ''
  endReasonFilter.value = ''
  callerFilter.value = ''
  calleeFilter.value = ''
  callerDeviceFilter.value = ''
  agentDeviceFilter.value = ''
  agentUserFilter.value = ''
  applied.value = {}
  page.value = 1
  void fetchCalls()
}

function handlePageChange(next: number): void {
  page.value = next
  void fetchCalls()
}

function handleSizeChange(size: number): void {
  pageSize.value = size
  page.value = 1
  void fetchCalls()
}

function openDetail(row: CDRCall): void {
  void router.push({ name: 'cdr-detail', params: { node: row.node, callId: row.call_id } })
}

onMounted(() => {
  void fetchCalls()
})

// 保留筛选/分页，切回时刷新一次数据。
useRefreshOnActivated(fetchCalls)
</script>

<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">通话记录</h2>
      <el-button :loading="loading" :icon="Refresh" @click="fetchCalls">刷新</el-button>
    </div>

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
        <label class="filter-field"><span class="filter-field__label">快捷时间</span><el-select v-model="preset" class="filter-select">
          <el-option label="全部时间" value="all" />
          <el-option label="今天" value="today" />
          <el-option label="最近 24 小时" value="last24h" />
          <el-option label="最近 7 天" value="last7d" />
          <el-option label="自定义时间" value="custom" />
        </el-select></label>
        <label v-if="preset === 'custom'" class="filter-field"><span class="filter-field__label">时间范围</span><el-date-picker
          v-model="customRange"
          type="datetimerange"
          start-placeholder="开始时间"
          end-placeholder="结束时间"
          class="filter-daterange"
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
        @update:page="handlePageChange"
        @update:page-size="handleSizeChange"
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
