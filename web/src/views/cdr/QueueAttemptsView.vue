<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { ElMessage } from 'element-plus'
import { Refresh, Search } from '@element-plus/icons-vue'

import { listCDRQueueAttempts } from '@/apis/cdr'
import type { CDRQueueAttempt, CDRQueueAttemptQuery } from '@/apis/types'
import { describeError } from '@/utils/errors'
import { formatDateTime, formatDuration } from '@/utils/format'
import { resolveTimeRange, type TimeRangePreset } from '@/utils/timeRange'
import { queueResultLabel, queueResultTagType } from '@/utils/telephony'

const router = useRouter()

const loading = ref(false)
const errorMessage = ref('')
const items = ref<CDRQueueAttempt[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(50)

const preset = ref<TimeRangePreset>('all')
const customRange = ref<[Date, Date] | null>(null)
const nodeFilter = ref('')
const queueFilter = ref('')
const resultFilter = ref('')
const deviceFilter = ref('')
const userFilter = ref('')

const applied = ref<CDRQueueAttemptQuery>({})
let requestSeq = 0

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

function buildQuery(): CDRQueueAttemptQuery | null {
  const time = resolveTimeRange(preset.value, customRange.value)
  if (time.error) {
    ElMessage.warning(time.error)
    return null
  }
  const userRaw = userFilter.value.trim()
  if (userRaw && (!/^\d+$/.test(userRaw) || Number(userRaw) <= 0)) {
    ElMessage.warning('用户 ID 必须是正整数')
    return null
  }
  return {
    from: time.from,
    to: time.to,
    node: nodeFilter.value.trim() || undefined,
    queue_name: queueFilter.value.trim() || undefined,
    result: resultFilter.value || undefined,
    device_number: deviceFilter.value.trim() || undefined,
    user_id: userRaw ? Number(userRaw) : undefined,
  }
}

async function fetchAttempts(): Promise<void> {
  const seq = ++requestSeq
  loading.value = true
  try {
    const response = await listCDRQueueAttempts({
      ...applied.value,
      limit: pageSize.value,
      offset: (page.value - 1) * pageSize.value,
    })
    if (seq !== requestSeq) return
    items.value = response.items
    total.value = response.total
    errorMessage.value = ''
  } catch (error) {
    if (seq !== requestSeq) return
    errorMessage.value = describeError(error, '加载排队记录失败')
  } finally {
    if (seq === requestSeq) loading.value = false
  }
}

function handleSearch(): void {
  const query = buildQuery()
  if (!query) return
  applied.value = query
  page.value = 1
  void fetchAttempts()
}

function handleReset(): void {
  preset.value = 'all'
  customRange.value = null
  nodeFilter.value = ''
  queueFilter.value = ''
  resultFilter.value = ''
  deviceFilter.value = ''
  userFilter.value = ''
  applied.value = {}
  page.value = 1
  void fetchAttempts()
}

function handlePageChange(next: number): void {
  page.value = next
  void fetchAttempts()
}

function handleSizeChange(size: number): void {
  pageSize.value = size
  page.value = 1
  void fetchAttempts()
}

function openCall(row: CDRQueueAttempt): void {
  void router.push({ name: 'cdr-detail', params: { node: row.node, callId: row.call_id } })
}

onMounted(() => {
  void fetchAttempts()
})
</script>

<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">排队记录</h2>
      <el-button :loading="loading" :icon="Refresh" @click="fetchAttempts">刷新</el-button>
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
        <el-select v-model="preset" class="filter-preset">
          <el-option label="全部时间" value="all" />
          <el-option label="今天" value="today" />
          <el-option label="最近 24 小时" value="last24h" />
          <el-option label="最近 7 天" value="last7d" />
          <el-option label="自定义时间" value="custom" />
        </el-select>
        <el-date-picker
          v-if="preset === 'custom'"
          v-model="customRange"
          type="datetimerange"
          start-placeholder="开始时间"
          end-placeholder="结束时间"
          class="filter-daterange"
        />
        <el-input v-model="nodeFilter" placeholder="节点" clearable class="filter-input-sm" />
        <el-input v-model="queueFilter" placeholder="队列名" clearable class="filter-input-sm" />
        <el-select v-model="resultFilter" placeholder="结果" clearable class="filter-input-sm">
          <el-option
            v-for="option in resultOptions"
            :key="option"
            :label="queueResultLabel(option)"
            :value="option"
          />
        </el-select>
        <el-input v-model="deviceFilter" placeholder="接听分机" clearable class="filter-input-sm" />
        <el-input v-model="userFilter" placeholder="接听用户 ID" clearable class="filter-input-sm" />
        <el-button type="primary" :icon="Search" @click="handleSearch">查询</el-button>
        <el-button @click="handleReset">重置</el-button>
      </div>

      <el-table :data="items" v-loading="loading" empty-text="没有符合条件的排队记录">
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
        <el-table-column label="操作" width="90" fixed="right">
          <template #default="{ row }">
            <el-button link type="primary" @click="openCall(row)">通话详情</el-button>
          </template>
        </el-table-column>
      </el-table>

      <div class="pagination">
        <el-pagination
          :current-page="page"
          :page-size="pageSize"
          :page-sizes="[50, 100, 200, 500]"
          :total="total"
          layout="total, sizes, prev, pager, next"
          background
          @current-change="handlePageChange"
          @size-change="handleSizeChange"
        />
      </div>
    </el-card>
  </div>
</template>

<style scoped>
.section {
  margin-bottom: 16px;
}

.filters {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 10px;
  margin-bottom: 14px;
}

.filter-input-sm {
  width: 140px;
}

.filter-preset {
  width: 150px;
}

.filter-daterange {
  width: 360px;
}

.pagination {
  display: flex;
  justify-content: flex-end;
  margin-top: 14px;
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
