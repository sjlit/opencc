<script setup lang="ts">
defineOptions({ name: 'audit-logs' })
import { onMounted, ref } from 'vue'

import { useRefreshOnActivated } from '@/composables/useRefreshOnActivated'
import { ElMessage } from 'element-plus'
import { Refresh, Search, View } from '@element-plus/icons-vue'

import { listAuditLogs } from '@/apis/audit'
import type { AuditLog, AuditLogQuery } from '@/apis/types'
import { describeError } from '@/utils/errors'
import { formatDateTime } from '@/utils/format'
import { resolveTimeRange, type TimeRangePreset } from '@/utils/timeRange'
import RowActionButton from '@/components/RowActionButton.vue'
import TablePagination from '@/components/TablePagination.vue'

const loading = ref(false)
const errorMessage = ref('')
const logs = ref<AuditLog[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(50)

const preset = ref<TimeRangePreset>('last7d')
const customRange = ref<[Date, Date] | null>(null)
const usernameFilter = ref('')
const methodFilter = ref('')
const pathFilter = ref('')

const applied = ref<AuditLogQuery>({})
let requestSeq = 0

const detailVisible = ref(false)
const selectedLog = ref<AuditLog | null>(null)

function buildQuery(): AuditLogQuery | null {
  const time = resolveTimeRange(preset.value, customRange.value)
  if (time.error) {
    ElMessage.warning(time.error)
    return null
  }
  return {
    from: time.from,
    to: time.to,
    username: usernameFilter.value.trim() || undefined,
    method: methodFilter.value || undefined,
    path: pathFilter.value.trim() || undefined,
  }
}

async function fetchLogs(): Promise<void> {
  const seq = ++requestSeq
  loading.value = true
  try {
    const response = await listAuditLogs({
      ...applied.value,
      limit: pageSize.value,
      offset: (page.value - 1) * pageSize.value,
    })
    if (seq !== requestSeq) return
    logs.value = response.logs
    total.value = response.total
    errorMessage.value = ''
  } catch (error) {
    if (seq !== requestSeq) return
    errorMessage.value = describeError(error, '加载审计日志失败')
  } finally {
    if (seq === requestSeq) loading.value = false
  }
}

function handleSearch(): void {
  const query = buildQuery()
  if (!query) return
  applied.value = query
  page.value = 1
  void fetchLogs()
}

function handleReset(): void {
  preset.value = 'last7d'
  customRange.value = null
  usernameFilter.value = ''
  methodFilter.value = ''
  pathFilter.value = ''
  applied.value = {}
  page.value = 1
  void fetchLogs()
}

function handlePageChange(next: number): void {
  page.value = next
  void fetchLogs()
}

function handleSizeChange(size: number): void {
  pageSize.value = size
  page.value = 1
  void fetchLogs()
}

function openDetail(row: AuditLog): void {
  selectedLog.value = row
  detailVisible.value = true
}

function statusTagType(status: number): 'success' | 'warning' | 'danger' {
  if (status < 300) return 'success'
  if (status < 400) return 'warning'
  return 'danger'
}

onMounted(() => {
  void fetchLogs()
})

useRefreshOnActivated(fetchLogs)
</script>

<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">审计日志</h2>
      <el-button :loading="loading" :icon="Refresh" @click="fetchLogs">刷新</el-button>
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
        <label class="filter-field"><span class="filter-field__label">用户名</span><el-input v-model="usernameFilter" placeholder="用户名" clearable class="filter-input" /></label>
        <label class="filter-field"><span class="filter-field__label">方法</span><el-select v-model="methodFilter" placeholder="方法" clearable class="filter-select">
          <el-option label="POST" value="POST" />
          <el-option label="PUT" value="PUT" />
          <el-option label="PATCH" value="PATCH" />
          <el-option label="DELETE" value="DELETE" />
        </el-select></label>
        <label class="filter-field"><span class="filter-field__label">路径</span><el-input v-model="pathFilter" placeholder="路径" clearable class="filter-input" /></label>
        <el-button type="primary" :icon="Search" @click="handleSearch">查询</el-button>
        <el-button @click="handleReset">重置</el-button>
      </div>

      <el-table border :data="logs" v-loading="loading" empty-text="没有符合条件的审计日志">
        <el-table-column label="时间" width="165">
          <template #default="{ row }">{{ formatDateTime(row.created_at) }}</template>
        </el-table-column>
        <el-table-column prop="username" label="用户" width="120" />
        <el-table-column prop="method" label="方法" width="90" />
        <el-table-column prop="path" label="路径" min-width="240" />
        <el-table-column label="状态码" width="90">
          <template #default="{ row }">
            <el-tag size="small" :type="statusTagType(row.status)">{{ row.status }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="耗时" width="90">
          <template #default="{ row }">{{ row.duration_ms }}ms</template>
        </el-table-column>
        <el-table-column prop="remote_addr" label="来源地址" width="140" />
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

    <el-drawer v-model="detailVisible" title="审计日志详情" size="520px">
      <el-descriptions v-if="selectedLog" :column="1" border>
        <el-descriptions-item label="ID">{{ selectedLog.id }}</el-descriptions-item>
        <el-descriptions-item label="时间">{{ formatDateTime(selectedLog.created_at) }}</el-descriptions-item>
        <el-descriptions-item label="用户">
          {{ selectedLog.username }} (ID {{ selectedLog.user_id }})
        </el-descriptions-item>
        <el-descriptions-item label="Domain">{{ selectedLog.domain }}</el-descriptions-item>
        <el-descriptions-item label="请求">
          {{ selectedLog.method }} {{ selectedLog.path }}
        </el-descriptions-item>
        <el-descriptions-item label="状态码">{{ selectedLog.status }}</el-descriptions-item>
        <el-descriptions-item label="耗时">{{ selectedLog.duration_ms }}ms</el-descriptions-item>
        <el-descriptions-item label="来源地址">{{ selectedLog.remote_addr }}</el-descriptions-item>
        <el-descriptions-item label="Request ID">{{ selectedLog.request_id }}</el-descriptions-item>
        <el-descriptions-item label="User-Agent">{{ selectedLog.user_agent }}</el-descriptions-item>
      </el-descriptions>
    </el-drawer>
  </div>
</template>

<style scoped>
.section {
  margin-bottom: 16px;
}






</style>
