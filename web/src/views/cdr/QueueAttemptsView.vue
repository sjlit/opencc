<script setup lang="ts">
defineOptions({ name: 'cdr-queue-attempts' })
import { onMounted, ref } from 'vue'

import { useRefreshOnActivated } from '@/composables/useRefreshOnActivated'
import { usePagedList } from '@/composables/usePagedList'
import { useTimeWindowPolicy } from '@/composables/useTimeWindowPolicy'
import { useRouter } from 'vue-router'
import { ElMessage } from 'element-plus'
import { Refresh, Search, View } from '@element-plus/icons-vue'

import { listCDRQueueAttempts } from '@/apis/cdr'
import type { CDRQueueAttempt, CDRQueueAttemptQuery } from '@/apis/types'
import { formatDateTime, formatDuration } from '@/utils/format'
import {
  resolveDefaultWindow,
  validateWindow,
  type TimeWindowValue,
} from '@/utils/timeRange'
import { queueResultLabel, queueResultTagType } from '@/utils/telephony'
import PolicyErrorAlert from '@/components/PolicyErrorAlert.vue'
import RowActionButton from '@/components/RowActionButton.vue'
import TablePagination from '@/components/TablePagination.vue'
import TimeRangePicker from '@/components/TimeRangePicker.vue'

type CDRQueueAttemptFilters = Omit<CDRQueueAttemptQuery, 'limit' | 'offset'>

const router = useRouter()
const { policy, policyLoading, policyError, ensurePolicy, retryPolicy } = useTimeWindowPolicy('cdr_queue_attempts')

const timeRange = ref<TimeWindowValue | null>(null)
const nodeFilter = ref('')
const queueFilter = ref('')
const resultFilter = ref('')
const deviceFilter = ref('')
const userFilter = ref('')

const {
  items,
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
} = usePagedList<CDRQueueAttempt, CDRQueueAttemptFilters>(
  (query) => listCDRQueueAttempts(query),
  {
    initialFilters: () => ({}),
    errorMessage: '加载排队记录失败',
    pageSize: 50,
  },
)

const resultOptions = [
  'in_progress',
  'answered',
  'abandoned',
  'timeout',
  'overflow',
  'canceled',
  'unavailable',
  'node_restart',
  'error',
  'interrupted',
]

function buildQuery(): CDRQueueAttemptFilters | null {
  if (!policy.value || !timeRange.value) return null
  const validation = validateWindow(policy.value, timeRange.value, new Date())
  if (!validation.ok) {
    ElMessage.warning(validation.error)
    return null
  }
  const userRaw = userFilter.value.trim()
  if (userRaw && (!/^\d+$/.test(userRaw) || Number(userRaw) <= 0)) {
    ElMessage.warning('用户 ID 必须是正整数')
    return null
  }
  return {
    from: timeRange.value.from,
    to: timeRange.value.to,
    node: nodeFilter.value.trim() || undefined,
    queue_name: queueFilter.value.trim() || undefined,
    result: resultFilter.value || undefined,
    device_number: deviceFilter.value.trim() || undefined,
    user_id: userRaw ? Number(userRaw) : undefined,
  }
}

function handleSearch(): void {
  const query = buildQuery()
  if (!query) return
  void search(query)
}

function handleReset(): void {
  nodeFilter.value = ''
  queueFilter.value = ''
  resultFilter.value = ''
  deviceFilter.value = ''
  userFilter.value = ''
  if (policy.value) timeRange.value = resolveDefaultWindow(policy.value)
  const query = buildQuery()
  if (query) void search(query)
}

function refresh(): void {
  if (!policy.value || !applied.value.from) return
  void load()
}

function openCall(row: CDRQueueAttempt): void {
  void router.push({ name: 'cdr-detail', params: { node: row.node, callId: row.call_id } })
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

useRefreshOnActivated(refresh)
</script>

<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">排队记录</h2>
      <el-button :loading="loading" :icon="Refresh" @click="refresh">刷新</el-button>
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

    <el-card shadow="never">
      <div class="filters">
        <label class="filter-field"><span class="filter-field__label">时间范围</span><TimeRangePicker
          v-if="policy && timeRange"
          v-model="timeRange"
          :policy="policy"
        /></label>
        <label class="filter-field"><span class="filter-field__label">节点</span><el-input v-model="nodeFilter" placeholder="节点" clearable class="filter-input" /></label>
        <label class="filter-field"><span class="filter-field__label">队列名</span><el-input v-model="queueFilter" placeholder="队列名" clearable class="filter-input" /></label>
        <label class="filter-field"><span class="filter-field__label">结果</span><el-select v-model="resultFilter" placeholder="结果" clearable class="filter-select">
          <el-option
            v-for="option in resultOptions"
            :key="option"
            :label="queueResultLabel(option)"
            :value="option"
          />
        </el-select></label>
        <label class="filter-field"><span class="filter-field__label">接听分机</span><el-input v-model="deviceFilter" placeholder="接听分机" clearable class="filter-input" /></label>
        <label class="filter-field"><span class="filter-field__label">接听用户 ID</span><el-input v-model="userFilter" placeholder="接听用户 ID" clearable class="filter-input" /></label>
        <el-button type="primary" :icon="Search" @click="handleSearch">查询</el-button>
        <el-button @click="handleReset">重置</el-button>
      </div>

      <el-table border :data="items" v-loading="loading" empty-text="没有符合条件的排队记录">
        <el-table-column label="入队时间" width="165">
          <template #default="{ row }">{{ formatDateTime(row.enqueued_at) }}</template>
        </el-table-column>
        <el-table-column prop="queue_name" label="队列" width="120" />
        <el-table-column label="结果" width="100">
          <template #default="{ row }">
            <el-tag size="small" :type="queueResultTagType(row.result)">
              {{ queueResultLabel(row.result) }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="等待时长" width="100">
          <template #default="{ row }">{{ formatDuration(row.wait_seconds) }}</template>
        </el-table-column>
        <el-table-column label="接听分机 / 用户" min-width="140">
          <template #default="{ row }">
            <div>{{ row.answered_device_number || '-' }}</div>
            <div class="muted">用户 ID {{ row.answered_user_id || '-' }}</div>
          </template>
        </el-table-column>
        <el-table-column label="Call ID / 节点" min-width="180">
          <template #default="{ row }">
            <span class="mono">{{ row.call_id }}</span>
            <div class="muted">{{ row.node }}</div>
          </template>
        </el-table-column>
        <el-table-column prop="id" label="尝试 ID" min-width="180" />
        <el-table-column label="操作" width="56" fixed="right">
          <template #default="{ row }">
            <RowActionButton :icon="View" label="通话详情" @click="openCall(row)" />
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
}

.muted {
  color: var(--oc-text-3);
  font-size: 12px;
}
</style>
