<script setup lang="ts">
defineOptions({ name: 'queues' })
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { Refresh } from '@element-plus/icons-vue'

import { listQueueOptions } from '@/apis/options'
import { getQueueState, listWaitingCalls } from '@/apis/queues'
import type { QueueOptionItem, QueueState, QueueWaitingCall } from '@/apis/types'
import { useNow } from '@/composables/useNow'
import { usePolling } from '@/composables/usePolling'
import { REALTIME_CHANNELS } from '@/realtime/channels'
import { useRealtimeStore } from '@/stores/realtime'
import TablePagination from '@/components/TablePagination.vue'
import { describeError } from '@/utils/errors'
import { formatDateTime, formatDuration, secondsSince, secondsUntil } from '@/utils/format'
import { mergeQueueStates } from '@/utils/queueStates'
import { directionLabel, queueStrategyLabel } from '@/utils/telephony'

const router = useRouter()
const realtime = useRealtimeStore()
const now = useNow(1000)

const loading = ref(false)
const queueListError = ref('')
const queueStateError = ref('')
const waitingError = ref('')
const queueError = computed(() =>
  [queueListError.value, queueStateError.value, waitingError.value].filter(Boolean).join('；'),
)
const queues = ref<QueueOptionItem[]>([])
const queueStates = ref<Record<string, QueueState>>({})
const restWaiting = ref<QueueWaitingCall[]>([])
const restWaitingLoaded = ref(false)

let queuesSeq = 0
let queueStateSeq = 0

const selectedQueue = ref('all')
const keyword = ref('')

const queueRows = computed(() =>
  queues.value
    .filter((definition) => selectedQueue.value === 'all' || definition.name === selectedQueue.value)
    .map((definition) => ({
      definition,
      state: queueStates.value[definition.name] ?? null,
    })),
)

const liveWaiting = computed(() => realtime.waitingInitialized && realtime.connected)

const waitingCalls = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  const source = liveWaiting.value ? realtime.waitingList : restWaiting.value
  return source.filter((call) => {
    if (selectedQueue.value !== 'all' && call.queue_name !== selectedQueue.value) return false
    if (!kw) return true
    const haystack = [call.caller, call.callee, call.call_id, call.queue_name]
      .filter(Boolean)
      .join(' ')
      .toLowerCase()
    return haystack.includes(kw)
  })
})

const waitingPage = ref(1)
const waitingPageSize = ref(20)
const pagedWaitingCalls = computed(() => {
  const start = (waitingPage.value - 1) * waitingPageSize.value
  return waitingCalls.value.slice(start, start + waitingPageSize.value)
})

watch([selectedQueue, keyword], () => {
  waitingPage.value = 1
})

function setWaitingPage(next: number): void {
  waitingPage.value = next
}

function setWaitingPageSize(size: number): void {
  waitingPageSize.value = size
  waitingPage.value = 1
}

const totalWaiting = computed(() => {
  if (liveWaiting.value || restWaitingLoaded.value) {
    const source = liveWaiting.value ? realtime.waitingList : restWaiting.value
    return source.filter(
      (call) => selectedQueue.value === 'all' || call.queue_name === selectedQueue.value,
    ).length
  }
  return queueRows.value.reduce((sum, row) => sum + (row.state?.waiting_calls ?? 0), 0)
})

function waitingElapsed(call: QueueWaitingCall): number {
  return secondsSince(call.enqueued_at, now.value)
}

function waitingRemaining(call: QueueWaitingCall): number {
  if (!call.max_wait_seconds || call.max_wait_seconds <= 0) return 0
  const deadline = Date.parse(call.enqueued_at) + call.max_wait_seconds * 1000
  if (!Number.isFinite(deadline)) return 0
  return secondsUntil(new Date(deadline).toISOString(), now.value)
}

function waitingProgress(call: QueueWaitingCall): number {
  if (!call.max_wait_seconds || call.max_wait_seconds <= 0) return 0
  return Math.min(100, Math.round((waitingElapsed(call) / call.max_wait_seconds) * 100))
}

function openCall(node?: string, callId?: string): void {
  if (!node || !callId) return
  void router.push({ name: 'call-detail', params: { node, callId } })
}

async function loadQueues(): Promise<void> {
  const seq = ++queuesSeq
  try {
    const next = await listQueueOptions({ limit: 200 })
    if (seq !== queuesSeq) return
    queues.value = next
    queueListError.value = ''
    queueStateSeq += 1
  } catch (error) {
    if (seq !== queuesSeq) return
    queueListError.value = describeError(error, '加载队列定义失败')
  }
}

function queueFailureSummary(
  failed: string[],
  results: readonly PromiseSettledResult<QueueState>[],
): string {
  const rejected = results.find(
    (result): result is PromiseRejectedResult => result.status === 'rejected',
  )
  const detail = describeError(rejected?.reason, '加载队列状态失败')
  if (failed.length <= 3) return `队列状态刷新失败（${failed.join('、')}）：${detail}`
  return `队列状态刷新失败（${failed.slice(0, 3).join('、')} 等 ${failed.length} 个）：${detail}`
}

async function refreshQueueStates(): Promise<void> {
  if (queues.value.length === 0) {
    queueStates.value = {}
    queueStateError.value = ''
    return
  }
  const seq = ++queueStateSeq
  const names = queues.value.map((queue) => queue.name)
  const results = await Promise.allSettled(names.map((name) => getQueueState(name)))
  if (seq !== queueStateSeq) return
  const merged = mergeQueueStates(queueStates.value, names, results)
  queueStates.value = merged.states
  if (merged.failed.length === 0) {
    queueStateError.value = ''
    return
  }
  const suffix =
    merged.failed.length === names.length ? '所有队列保留上次数据' : '失败队列保留上次数据'
  queueStateError.value = `${queueFailureSummary(merged.failed, results)}；${suffix}`
}

async function refreshRestWaiting(): Promise<void> {
  try {
    restWaiting.value = await listWaitingCalls()
    restWaitingLoaded.value = true
    waitingError.value = ''
  } catch (error) {
    waitingError.value = describeError(error, '加载等待电话失败')
  }
}

async function pollQueueData(): Promise<void> {
  if (queues.value.length === 0) await loadQueues()
  await refreshQueueStates()
}

async function refreshAll(): Promise<void> {
  loading.value = true
  try {
    await loadQueues()
    await Promise.all([refreshQueueStates(), liveWaiting.value ? Promise.resolve() : refreshRestWaiting()])
  } finally {
    loading.value = false
  }
}

usePolling(pollQueueData, { intervalMs: 3000 })
const waitingFallbackPolling = usePolling(refreshRestWaiting, {
  intervalMs: 5000,
  immediate: false,
  enabled: () => !liveWaiting.value,
})
watch(liveWaiting, (live) => {
  if (live) {
    waitingError.value = ''
    return
  }
  waitingFallbackPolling.refresh()
})

onMounted(() => {
  realtime.ensureSubscription(REALTIME_CHANNELS.waiting.id, REALTIME_CHANNELS.waiting.spec)
  if (!liveWaiting.value) void refreshRestWaiting()
})

onBeforeUnmount(() => {
  realtime.releaseSubscription(REALTIME_CHANNELS.waiting.id)
})
</script>

<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">排队等待</h2>
      <el-button :loading="loading" :icon="Refresh" @click="refreshAll">刷新</el-button>
    </div>

    <el-alert
      v-if="queueError"
      :title="queueError"
      type="warning"
      show-icon
      :closable="false"
      class="section"
    />

    <el-card shadow="never" class="section">
      <div class="filters">
        <label class="filter-field"><span class="filter-field__label">队列</span><el-select v-model="selectedQueue" class="filter-select" placeholder="选择队列">
          <el-option label="全部队列" value="all" />
          <el-option
            v-for="queue in queues"
            :key="queue.name"
            :label="queue.name"
            :value="queue.name"
          />
        </el-select></label>
        <label class="filter-field"><span class="filter-field__label">关键字</span><el-input
          v-model="keyword"
          placeholder="搜索主叫 / 被叫 / Call ID"
          clearable
          class="filter-input"
        /></label>
      </div>

      <el-empty v-if="queueRows.length === 0" description="暂无队列定义" :image-size="72" />
      <el-row v-else :gutter="14">
        <el-col
          v-for="row in queueRows"
          :key="row.definition.name"
          :xs="24"
          :sm="12"
          :lg="8"
          :xl="6"
          class="queue-col"
        >
          <div class="queue-card">
            <div class="queue-card-head">
              <div class="queue-title-row">
                <span class="queue-name" :title="row.definition.name">{{ row.definition.name }}</span>
                <el-tag v-if="!row.definition.enabled" size="small" type="info">已禁用</el-tag>
              </div>
              <span class="muted small">{{ queueStrategyLabel(row.definition.strategy) }}</span>
            </div>

            <template v-if="row.state">
              <div class="queue-main">
                <div>
                  <div class="muted small">等待人数</div>
                  <div class="queue-number">{{ row.state.waiting_calls }}</div>
                </div>
                <div>
                  <div class="muted small">最长等待</div>
                  <div class="queue-number queue-number--small">
                    {{ formatDuration(row.state.longest_wait_seconds) }}
                  </div>
                </div>
                <div>
                  <div class="muted small">已分配</div>
                  <div class="queue-number">{{ row.state.assigned_agents }}</div>
                </div>
              </div>
              <div class="queue-agents">
                <el-tag size="small" type="success">可用 {{ row.state.agents.available }}</el-tag>
                <el-tag size="small" type="warning">暂停 {{ row.state.agents.paused }}</el-tag>
                <el-tag size="small" type="primary">话后 {{ row.state.agents.wrap_up }}</el-tag>
                <el-tag size="small" type="info">占用 {{ row.state.agents.busy }}</el-tag>
                <el-tag size="small" type="info">未登录 {{ row.state.agents.logged_out }}</el-tag>
                <el-tag size="small" type="info">总数 {{ row.state.agents.total }}</el-tag>
              </div>
              <div class="queue-stats muted small">
                入队 {{ row.state.stats.enqueued }} · 接听 {{ row.state.stats.answered }} · 放弃
                {{ row.state.stats.abandoned }} · 超时 {{ row.state.stats.timeout }} · 溢出
                {{ row.state.stats.overflow }}
              </div>
            </template>
            <div v-else class="muted queue-no-state">暂无实时统计</div>
          </div>
        </el-col>
      </el-row>
    </el-card>

    <el-card shadow="never">
      <template #header>
        <div class="card-header">
          <span>等待中电话</span>
          <span class="muted">共 {{ totalWaiting }} 路；等待时长每秒本地刷新</span>
        </div>
      </template>
      <el-table border :data="pagedWaitingCalls" empty-text="当前没有等待中的来电">
        <el-table-column label="队列" min-width="130">
          <template #default="{ row }">
            <el-tag size="small" type="warning">{{ row.queue_name }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="主叫" min-width="140">
          <template #default="{ row }">{{ row.caller || '-' }}</template>
        </el-table-column>
        <el-table-column label="被叫" min-width="120">
          <template #default="{ row }">{{ row.callee || '-' }}</template>
        </el-table-column>
        <el-table-column label="方向" width="80">
          <template #default="{ row }">{{ directionLabel(row.direction) }}</template>
        </el-table-column>
        <el-table-column label="Call ID" min-width="180">
          <template #default="{ row }">
            <span class="mono ellipsis" :title="row.call_id">{{ row.call_id }}</span>
          </template>
        </el-table-column>
        <el-table-column label="入队时间" width="160">
          <template #default="{ row }">{{ formatDateTime(row.enqueued_at) }}</template>
        </el-table-column>
        <el-table-column label="已等待" width="130">
          <template #default="{ row }">
            <div class="value-strong">{{ formatDuration(waitingElapsed(row)) }}</div>
          </template>
        </el-table-column>
        <el-table-column label="最大等待" min-width="190">
          <template #default="{ row }">
            <template v-if="row.max_wait_seconds > 0">
              <el-progress
                :percentage="waitingProgress(row)"
                :status="waitingRemaining(row) === 0 ? 'exception' : undefined"
                :stroke-width="8"
              />
              <div class="muted small">
                上限 {{ formatDuration(row.max_wait_seconds) }} · 剩余
                {{ formatDuration(waitingRemaining(row)) }}
              </div>
            </template>
            <span v-else class="muted">不限</span>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="90" fixed="right">
          <template #default="{ row }">
            <el-button
              link
              type="primary"
              :disabled="!row.node"
              @click="openCall(row.node, row.call_id)"
            >
              通话
            </el-button>
          </template>
        </el-table-column>
      </el-table>
      <TablePagination
        :page="waitingPage"
        :page-size="waitingPageSize"
        :total="waitingCalls.length"
        @update:page="setWaitingPage"
        @update:page-size="setWaitingPageSize"
      />
    </el-card>
  </div>
</template>

<style scoped>
.section {
  margin-bottom: 16px;
}




.queue-col {
  margin-bottom: 14px;
}

.queue-card {
  height: 100%;
  padding: 14px;
  border: 1px solid var(--oc-border);
  border-radius: 6px;
  background: var(--oc-surface-2);
  box-sizing: border-box;
}

.queue-card-head {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin-bottom: 12px;
}

.queue-title-row {
  display: flex;
  align-items: center;
  gap: 8px;
}

.queue-name {
  font-weight: 600;
  color: var(--oc-text-1);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.queue-main {
  display: flex;
  gap: 18px;
  flex-wrap: wrap;
}

.queue-number {
  font-size: 24px;
  font-weight: 600;
  margin-top: 2px;
}

.queue-number--small {
  font-size: 16px;
  padding-top: 6px;
}

.queue-agents {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 12px;
}

.queue-stats {
  margin-top: 10px;
  line-height: 1.5;
}

.queue-no-state {
  padding: 12px 0;
}

.muted {
  color: var(--oc-text-3);
  font-size: 12px;
}

.small {
  font-size: 12px;
}

.card-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}

.mono {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 12px;
}

.ellipsis {
  display: inline-block;
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  vertical-align: bottom;
}

.value-strong {
  font-weight: 600;
}
</style>
