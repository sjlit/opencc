<script setup lang="ts">
defineOptions({ name: 'monitor-call' })
import {
  computed,
  onActivated,
  onBeforeUnmount,
  onDeactivated,
  onMounted,
  ref,
  watch,
} from 'vue'
import { useRouter } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Phone, Refresh, View } from '@element-plus/icons-vue'

import { hangupCall, listCalls } from '@/apis/calls'
import { getSystemNodes } from '@/apis/system'
import type { CallInfo, NodeSummary } from '@/apis/types'
import { useNow } from '@/composables/useNow'
import { usePolling } from '@/composables/usePolling'
import { REALTIME_CHANNELS } from '@/realtime/channels'
import { useRealtimeStore } from '@/stores/realtime'
import { useAuthStore } from '@/stores/auth'
import { describeError } from '@/utils/errors'
import {
  formatDateTime,
  formatDuration,
  secondsSince,
} from '@/utils/format'
import {
  callStateLabel,
  callStateTagType,
  directionLabel,
} from '@/utils/telephony'

import OriginateDialog from './components/OriginateDialog.vue'
import RowActionButton from '@/components/RowActionButton.vue'
import TablePagination from '@/components/TablePagination.vue'

const router = useRouter()
const realtime = useRealtimeStore()
const auth = useAuthStore()
const now = useNow(1000)

const nodes = ref<NodeSummary[]>([])
const calls = ref<CallInfo[]>([])
const total = ref(0)
const loading = ref(false)
const listError = ref('')

const nodeFilter = ref('')
const deviceFilter = ref('')
const userFilter = ref('')
const applied = ref({ node: '', deviceNumber: '', userId: '' })

const page = ref(1)
const pageSize = ref(20)

const originateVisible = ref(false)
const hangupLoading = ref<Record<string, boolean>>({})

let requestSeq = 0
let refreshTimer: ReturnType<typeof setTimeout> | null = null
// KeepAlive 停用期间页签的实时事件 watcher 仍会触发，先置位暂停请求调度；
// 激活后数据由轮询立即刷新（REST 兜底）或 WS store（实时模式）接管。
let deactivated = false

const liveCallsActive = computed(() => realtime.callsInitialized && realtime.connected)

const filteredRealtimeCalls = computed(() => {
  const filters = applied.value
  const userId = filters.userId.trim() ? Number(filters.userId.trim()) : 0
  return realtime.callList.filter((call) => {
    if (filters.node && call.node !== filters.node) return false
    if (
      filters.deviceNumber.trim() &&
      !(call.legs ?? []).some((leg) => leg.device_number === filters.deviceNumber.trim())
    ) {
      return false
    }
    if (userId > 0 && !(call.legs ?? []).some((leg) => leg.user_id === userId)) {
      return false
    }
    return true
  })
})

const displayCalls = computed(() => {
  if (liveCallsActive.value) {
    const start = (page.value - 1) * pageSize.value
    return filteredRealtimeCalls.value.slice(start, start + pageSize.value)
  }
  return calls.value
})

const displayTotal = computed(() =>
  liveCallsActive.value ? filteredRealtimeCalls.value.length : total.value,
)

function callKey(call: CallInfo): string {
  return `${call.node}:${call.call_id}`
}

function shortId(id: string): string {
  if (!id) return '-'
  return id.length > 12 ? `${id.slice(0, 8)}…${id.slice(-4)}` : id
}

function callDuration(call: CallInfo): string {
  return formatDuration(secondsSince(call.started_at, now.value))
}

async function loadNodes(): Promise<void> {
  try {
    nodes.value = (await getSystemNodes()).nodes
  } catch {
    nodes.value = []
  }
}

async function fetchCalls(silent = false): Promise<void> {
  const seq = ++requestSeq
  if (!silent) loading.value = true
  try {
    const filters = applied.value
    const response = await listCalls({
      node: filters.node || undefined,
      device_number: filters.deviceNumber.trim() || undefined,
      user_id: filters.userId.trim() ? Number(filters.userId.trim()) : undefined,
      limit: pageSize.value,
      offset: (page.value - 1) * pageSize.value,
    })
    if (seq !== requestSeq) return
    calls.value = response.items
    total.value = response.total
    listError.value = ''
  } catch (error) {
    if (seq !== requestSeq) return
    listError.value = describeError(error, '加载通话列表失败')
  } finally {
    if (seq === requestSeq) loading.value = false
  }
}

function validateFilters(): boolean {
  const user = userFilter.value.trim()
  if (user && (!/^\d+$/.test(user) || Number(user) <= 0)) {
    ElMessage.warning('用户 ID 必须是正整数')
    return false
  }
  return true
}

function handleSearch(): void {
  if (!validateFilters()) return
  applied.value = {
    node: nodeFilter.value,
    deviceNumber: deviceFilter.value,
    userId: userFilter.value,
  }
  page.value = 1
  void fetchCalls()
}

function handleReset(): void {
  nodeFilter.value = ''
  deviceFilter.value = ''
  userFilter.value = ''
  applied.value = { node: '', deviceNumber: '', userId: '' }
  page.value = 1
  void fetchCalls()
}

function handlePageChange(nextPage: number): void {
  page.value = nextPage
  void fetchCalls()
}

function handleSizeChange(nextSize: number): void {
  pageSize.value = nextSize
  page.value = 1
  void fetchCalls()
}

function scheduleRefresh(): void {
  if (deactivated || liveCallsActive.value) return
  if (refreshTimer) clearTimeout(refreshTimer)
  refreshTimer = setTimeout(() => {
    refreshTimer = null
    void fetchCalls(true)
  }, 300)
}

function openDetail(call: CallInfo): void {
  void router.push({ name: 'monitor-call-detail', params: { node: call.node, callId: call.call_id } })
}

async function handleHangup(call: CallInfo): Promise<void> {
  const key = callKey(call)
  if (hangupLoading.value[key]) return
  try {
    await ElMessageBox.confirm(
      `确认挂断 ${call.caller || '-'} → ${call.callee || '-'} 这通电话？`,
      '挂断通话',
      {
        type: 'warning',
        confirmButtonText: '确认挂断',
        cancelButtonText: '取消',
      },
    )
  } catch {
    return
  }
  hangupLoading.value = { ...hangupLoading.value, [key]: true }
  try {
    await hangupCall(call.call_id, call.node)
    ElMessage.success('挂断请求已提交')
    scheduleRefresh()
  } catch (error) {
    ElMessage.error(describeError(error, '挂断失败'))
  } finally {
    const next = { ...hangupLoading.value }
    delete next[key]
    hangupLoading.value = next
  }
}

function handleOriginated(): void {
  scheduleRefresh()
}

watch(() => realtime.callEventSeq, scheduleRefresh)

const fallbackPolling = usePolling(() => fetchCalls(true), {
  intervalMs: 5000,
  immediate: false,
  enabled: () => !liveCallsActive.value,
})
watch(liveCallsActive, (active) => {
  if (!active) fallbackPolling.refresh()
})

onMounted(() => {
  realtime.ensureSubscription(REALTIME_CHANNELS.calls.id, REALTIME_CHANNELS.calls.spec)
  void loadNodes()
  void fetchCalls()
})

onDeactivated(() => {
  deactivated = true
  if (refreshTimer) {
    clearTimeout(refreshTimer)
    refreshTimer = null
  }
})

onActivated(() => {
  if (!deactivated) return
  deactivated = false
  // 不在此手动 fetchCalls：REST 兜底模式由 usePolling 激活时立即刷新，
  // 实时模式列表直接来自 WS store，同时调用只会多发一次重复请求。
})

onBeforeUnmount(() => {
  realtime.releaseSubscription(REALTIME_CHANNELS.calls.id)
  if (refreshTimer) {
    clearTimeout(refreshTimer)
    refreshTimer = null
  }
})
</script>

<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">实时通话</h2>
      <div class="header-actions">
        <el-button :loading="loading" :icon="Refresh" @click="fetchCalls()">刷新</el-button>
        <el-button
          v-if="auth.canAction('monitor.call.originate')"
          type="primary"
          :icon="Phone"
          @click="originateVisible = true"
        >
          发起呼叫
        </el-button>
      </div>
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
        <label class="filter-field"><span class="filter-field__label">节点</span><el-select v-model="nodeFilter" placeholder="节点" clearable class="filter-select">
          <el-option
            v-for="node in nodes"
            :key="node.name"
            :label="`${node.name}${node.connected ? '' : '（未连接）'}`"
            :value="node.name"
          />
        </el-select></label>
        <label class="filter-field"><span class="filter-field__label">分机号</span><el-input
          v-model="deviceFilter"
          placeholder="分机号"
          clearable
          class="filter-input"
          @keyup.enter="handleSearch"
        /></label>
        <label class="filter-field"><span class="filter-field__label">坐席用户 ID</span><el-input
          v-model="userFilter"
          placeholder="坐席用户 ID"
          clearable
          class="filter-input"
          @keyup.enter="handleSearch"
        /></label>
        <el-button type="primary" @click="handleSearch">查询</el-button>
        <el-button @click="handleReset">重置</el-button>
      </div>

      <el-table border :data="displayCalls" v-loading="loading && !realtime.callsInitialized" empty-text="当前没有活跃通话">
        <el-table-column label="状态" width="110">
          <template #default="{ row }">
            <el-tag size="small" :type="callStateTagType(row.state)">
              {{ callStateLabel(row.state) }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="方向" width="80">
          <template #default="{ row }">{{ directionLabel(row.direction) }}</template>
        </el-table-column>
        <el-table-column label="主叫" min-width="130">
          <template #default="{ row }">{{ row.caller || '-' }}</template>
        </el-table-column>
        <el-table-column label="被叫" min-width="130">
          <template #default="{ row }">{{ row.callee || '-' }}</template>
        </el-table-column>
        <el-table-column label="Call ID / 节点" min-width="190">
          <template #default="{ row }">
            <el-tooltip :content="row.call_id" placement="top">
              <span class="mono">{{ shortId(row.call_id) }}</span>
            </el-tooltip>
            <div class="muted small">节点 {{ row.node || '-' }}</div>
          </template>
        </el-table-column>
        <el-table-column label="Leg（活跃 / 总数）" width="150">
          <template #default="{ row }">
            {{ row.active_leg_count }} / {{ row.leg_count }}
          </template>
        </el-table-column>
        <el-table-column label="开始时间" width="165">
          <template #default="{ row }">{{ formatDateTime(row.started_at) }}</template>
        </el-table-column>
        <el-table-column label="已持续" width="110">
          <template #default="{ row }">{{ callDuration(row) }}</template>
        </el-table-column>
        <el-table-column label="操作" width="150" fixed="right">
          <template #default="{ row }">
            <RowActionButton :icon="View" label="详情" @click="openDetail(row)" />
            <el-button
              v-if="auth.canAction('monitor.call.hangup')"
              link
              type="danger"
              :loading="Boolean(hangupLoading[callKey(row)])"
              :disabled="row.active_leg_count <= 0 || row.state === 'ended'"
              @click="handleHangup(row)"
            >
              挂断
            </el-button>
          </template>
        </el-table-column>
      </el-table>

      <TablePagination
        :page="page"
        :page-size="pageSize"
        :total="displayTotal"
        @update:page="handlePageChange"
        @update:page-size="handleSizeChange"
      />
    </el-card>

    <OriginateDialog v-model="originateVisible" :nodes="nodes" @created="handleOriginated" />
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





.mono {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 12px;
  cursor: default;
}

.muted {
  color: var(--oc-text-3);
  font-size: 12px;
}

.small {
  font-size: 12px;
}
</style>
