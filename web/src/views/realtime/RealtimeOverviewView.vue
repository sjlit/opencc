<script setup lang="ts">
defineOptions({ name: 'realtime' })
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { Refresh } from '@element-plus/icons-vue'

import { listAgents } from '@/apis/agents'
import { listCalls } from '@/apis/calls'
import { listMonitors } from '@/apis/monitors'
import { listQueueOptions } from '@/apis/options'
import { getQueueState, listWaitingCalls } from '@/apis/queues'
import type {
  AgentState,
  CallAssignedEvent,
  CallAnsweredEvent,
  CallHungupEvent,
  QueueOptionItem,
  QueueState,
  QueueWaitingCall,
} from '@/apis/types'
import { useNow } from '@/composables/useNow'
import { usePolling } from '@/composables/usePolling'
import { REALTIME_CHANNELS } from '@/realtime/channels'
import type { CallEventEntry } from '@/realtime/reducers'
import { useRealtimeStore } from '@/stores/realtime'
import PageHeader from '@/components/PageHeader.vue'
import StatCard from '@/components/StatCard.vue'
import { describeError } from '@/utils/errors'
import {
  formatDateTime,
  formatDuration,
  formatTime,
  secondsSince,
  secondsUntil,
} from '@/utils/format'
import {
  agentIsReady,
  callEndReasonLabel,
  directionLabel,
  queueStrategyLabel,
} from '@/utils/telephony'
import { mergeQueueStates } from '@/utils/queueStates'

const router = useRouter()
const realtime = useRealtimeStore()
const now = useNow(1000)

const loading = ref(false)
const queueListError = ref('')
const queueStateError = ref('')
const waitingError = ref('')
const countsError = ref('')
const queueError = computed(() =>
  [queueListError.value, queueStateError.value, waitingError.value].filter(Boolean).join('；'),
)

const restAgents = ref<AgentState[]>([])
const restWaiting = ref<QueueWaitingCall[]>([])
const restWaitingLoaded = ref(false)
const queues = ref<QueueOptionItem[]>([])
const queueStates = ref<Record<string, QueueState>>({})
const restActiveCallTotal = ref<number | null>(null)
const restActiveMonitorCount = ref<number | null>(null)
const liveCallsActive = computed(() => realtime.callsInitialized && realtime.connected)
const liveMonitorsActive = computed(() => realtime.monitorsInitialized && realtime.connected)
const liveAgentsActive = computed(() => realtime.agentsInitialized && realtime.connected)
const liveWaitingActive = computed(() => realtime.waitingInitialized && realtime.connected)
const activeCallTotal = computed(() =>
  liveCallsActive.value ? realtime.callList.length : restActiveCallTotal.value,
)
const activeMonitorCount = computed(() =>
  liveMonitorsActive.value
    ? realtime.monitorList.filter((item) =>
        ['starting', 'originating', 'active', 'ending'].includes(item.state),
      ).length
    : restActiveMonitorCount.value,
)

let queuesSeq = 0
let queueStateSeq = 0
let countsSeq = 0

const queueMembership = computed<Record<number, string[]>>(() => {
  const result: Record<number, string[]> = {}
  for (const queue of queues.value) {
    for (const member of queue.members ?? []) {
      if (!member.enabled) continue
      if (!result[member.user_id]) result[member.user_id] = []
      result[member.user_id].push(queue.name)
    }
  }
  return result
})

const agents = computed<AgentState[]>(() => {
  const source = liveAgentsActive.value ? realtime.agentList : restAgents.value
  return source.map((agent) => ({
    ...agent,
    queues: agent.queues ?? queueMembership.value[agent.user_id] ?? [],
  }))
})

const summary = computed(() => {
  let online = 0
  let available = 0
  let paused = 0
  let wrapUp = 0
  let busy = 0
  for (const agent of agents.value) {
    if (agent.acd_state !== 'logged_out') online += 1
    if (agentIsReady(agent, now.value)) available += 1
    if (agent.acd_state === 'paused') paused += 1
    if (agent.acd_state === 'wrap_up') wrapUp += 1
    if (agent.assignment) busy += 1
  }
  return { total: agents.value.length, online, available, paused, wrapUp, busy }
})

const waitingCalls = computed(() =>
  liveWaitingActive.value ? realtime.waitingList : restWaiting.value,
)

const waitingCount = computed(() => {
  if (liveWaitingActive.value || restWaitingLoaded.value) return waitingCalls.value.length
  return Object.values(queueStates.value).reduce((sum, item) => sum + item.waiting_calls, 0)
})

const longestWaitingSeconds = computed(() => {
  if ((liveWaitingActive.value || restWaitingLoaded.value) && waitingCalls.value.length > 0) {
    return Math.max(
      ...waitingCalls.value.map((call) => secondsSince(call.enqueued_at, now.value)),
    )
  }
  return Math.max(0, ...Object.values(queueStates.value).map((s) => s.longest_wait_seconds))
})

const queueRows = computed(() =>
  queues.value.map((definition) => ({
    definition,
    state: queueStates.value[definition.name] ?? null,
  })),
)

const recentEvents = computed(() => realtime.callEvents.slice(0, 15))

const EVENT_LABELS: Record<string, string> = {
  'call.assigned': '分配坐席',
  'call.answered': '坐席应答',
  'call.hungup': '坐席挂断',
}

const EVENT_TAG_TYPES: Record<string, 'warning' | 'primary' | 'info'> = {
  'call.assigned': 'warning',
  'call.answered': 'primary',
  'call.hungup': 'info',
}

function eventLabel(type: string): string {
  return EVENT_LABELS[type] ?? type
}

function eventTagType(type: string): 'warning' | 'primary' | 'info' {
  return EVENT_TAG_TYPES[type] ?? 'info'
}

function eventSummary(entry: CallEventEntry): string {
  if (entry.type === 'call.assigned') {
    const data = entry.data as CallAssignedEvent
    return `${data.queue_name || '-'} → 分机 ${data.device_number || '-'}`
  }
  if (entry.type === 'call.answered') {
    const data = entry.data as CallAnsweredEvent
    return `${data.queue_name || '-'} · 分机 ${data.device_number || '-'} 已接听`
  }
  if (entry.type === 'call.hungup') {
    const data = entry.data as CallHungupEvent
    const kind = data.answered ? `通话 ${formatDuration(data.talk_seconds)}` : '未接听'
    const reason = data.end_reason ? ` · ${callEndReasonLabel(data.end_reason)}` : ''
    return `${data.device_number || '-'} ${kind}${reason}`
  }
  return entry.type
}

function eventCallMeta(entry: CallEventEntry): { node: string; callId: string; caller: string; callee: string } {
  const data = entry.data as Record<string, unknown>
  return {
    node: typeof data.node === 'string' ? data.node : '',
    callId: typeof data.call_id === 'string' ? data.call_id : '',
    caller: typeof data.caller === 'string' ? data.caller : '',
    callee: typeof data.callee === 'string' ? data.callee : '',
  }
}

function waitingRemaining(call: { enqueued_at: string; max_wait_seconds: number }): number {
  if (!call.max_wait_seconds || call.max_wait_seconds <= 0) return 0
  const deadline = Date.parse(call.enqueued_at) + call.max_wait_seconds * 1000
  if (!Number.isFinite(deadline)) return 0
  return secondsUntil(new Date(deadline).toISOString(), now.value)
}

function openCall(node?: string, callId?: string): void {
  if (!node || !callId) return
  void router.push({ name: 'call-detail', params: { node, callId } })
}

async function loadRestAgents(): Promise<void> {
  try {
    restAgents.value = (await listAgents()).agents
  } catch {
    // The live snapshot remains the primary source when available.
  }
}

async function loadRestWaiting(): Promise<void> {
  try {
    restWaiting.value = await listWaitingCalls()
    restWaitingLoaded.value = true
    waitingError.value = ''
  } catch (error) {
    waitingError.value = describeError(error, '加载等待电话失败')
  }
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

async function pollQueueData(): Promise<void> {
  if (queues.value.length === 0) await loadQueues()
  try {
    await refreshQueueStates()
  } catch (error) {
    queueStateError.value = describeError(error, '加载队列状态失败')
  }
}

async function refreshCounts(): Promise<void> {
  const seq = ++countsSeq
  const needCalls = !liveCallsActive.value
  const needMonitors = !liveMonitorsActive.value
  if (!needCalls && !needMonitors) {
    countsError.value = ''
    return
  }
  const [callsResult, monitorsResult] = await Promise.allSettled([
    needCalls ? listCalls({ limit: 1 }) : Promise.resolve(null),
    needMonitors ? listMonitors(false) : Promise.resolve(null),
  ])
  if (seq !== countsSeq) return
  const failed: string[] = []
  if (needCalls && callsResult.status === 'fulfilled' && callsResult.value) {
    restActiveCallTotal.value = callsResult.value.total
  } else if (needCalls) {
    failed.push('活跃通话')
  }
  if (needMonitors && monitorsResult.status === 'fulfilled' && monitorsResult.value) {
    restActiveMonitorCount.value = monitorsResult.value.monitors.length
  } else if (needMonitors) {
    failed.push('活跃监听')
  }
  if (failed.length === 0) {
    countsError.value = ''
    return
  }
  const rejected = [callsResult, monitorsResult].find(
    (result): result is PromiseRejectedResult => result.status === 'rejected',
  )
  countsError.value = `${failed.join('、')}刷新失败：${describeError(rejected?.reason, '加载统计失败')}；显示上次数据`
}

async function refreshAll(): Promise<void> {
  loading.value = true
  try {
    await Promise.all([
      loadRestAgents(),
      liveWaitingActive.value ? Promise.resolve() : loadRestWaiting(),
      loadQueues(),
    ])
    await Promise.all([refreshQueueStates(), refreshCounts()])
  } finally {
    loading.value = false
  }
}

usePolling(pollQueueData, { intervalMs: 3000 })
const countsPolling = usePolling(refreshCounts, {
  intervalMs: 5000,
  immediate: false,
  enabled: () => !liveCallsActive.value || !liveMonitorsActive.value,
})
const agentsPolling = usePolling(loadRestAgents, {
  intervalMs: 5000,
  immediate: false,
  enabled: () => !liveAgentsActive.value,
})
const waitingPolling = usePolling(loadRestWaiting, {
  intervalMs: 5000,
  immediate: false,
  enabled: () => !liveWaitingActive.value,
})
watch([liveCallsActive, liveMonitorsActive], ([callsLive, monitorsLive]) => {
  if (!callsLive || !monitorsLive) countsPolling.refresh()
})
watch(liveAgentsActive, (live) => {
  if (!live) agentsPolling.refresh()
})
watch(liveWaitingActive, (live) => {
  if (live) {
    waitingError.value = ''
    return
  }
  waitingPolling.refresh()
})

watch(
  () => realtime.callEventSeq,
  () => {
    void refreshCounts()
  },
)

onMounted(() => {
  realtime.ensureSubscription(REALTIME_CHANNELS.agents.id, REALTIME_CHANNELS.agents.spec)
  realtime.ensureSubscription(REALTIME_CHANNELS.waiting.id, REALTIME_CHANNELS.waiting.spec)
  realtime.ensureSubscription(REALTIME_CHANNELS.callEvents.id, REALTIME_CHANNELS.callEvents.spec)
  realtime.ensureSubscription(REALTIME_CHANNELS.calls.id, REALTIME_CHANNELS.calls.spec)
  realtime.ensureSubscription(REALTIME_CHANNELS.monitors.id, REALTIME_CHANNELS.monitors.spec)
  void loadRestAgents()
  if (!liveWaitingActive.value) void loadRestWaiting()
})

onBeforeUnmount(() => {
  realtime.releaseSubscription(REALTIME_CHANNELS.agents.id)
  realtime.releaseSubscription(REALTIME_CHANNELS.waiting.id)
  realtime.releaseSubscription(REALTIME_CHANNELS.callEvents.id)
  realtime.releaseSubscription(REALTIME_CHANNELS.calls.id)
  realtime.releaseSubscription(REALTIME_CHANNELS.monitors.id)
})
</script>

<template>
  <div class="page">
    <PageHeader title="运营总览">
      <template #actions>
        <el-button :loading="loading" :icon="Refresh" @click="refreshAll">刷新</el-button>
      </template>
    </PageHeader>

    <el-alert
      v-if="queueError"
      :title="queueError"
      type="warning"
      show-icon
      :closable="false"
      class="section"
    />

    <el-alert
      v-if="countsError"
      :title="countsError"
      type="warning"
      show-icon
      :closable="false"
      class="section"
    />

    <el-row :gutter="16" class="section">
      <el-col :xs="12" :sm="12" :lg="6" :xl="4">
        <StatCard label="坐席在线" :value="`${summary.online} / ${summary.total}`" sub="已登录 / 全部坐席" />
      </el-col>
      <el-col :xs="12" :sm="12" :lg="6" :xl="4">
        <StatCard label="可用坐席" :value="summary.available" :sub="`暂停 ${summary.paused} · 话后 ${summary.wrapUp} · 占用 ${summary.busy}`" />
      </el-col>
      <el-col :xs="12" :sm="12" :lg="6" :xl="5">
        <StatCard label="排队等待" :value="waitingCount" :sub="`最长等待 ${formatDuration(longestWaitingSeconds)}`" />
      </el-col>
      <el-col :xs="12" :sm="12" :lg="6" :xl="5">
        <StatCard label="活跃通话" :value="activeCallTotal ?? '-'" :sub="countsError ? '统计数据刷新失败，显示上次值' : '当前 Call Actor 快照数'" />
      </el-col>
      <el-col :xs="12" :sm="12" :lg="6" :xl="6">
        <StatCard label="活跃监听" :value="activeMonitorCount ?? '-'" :sub="countsError ? '统计数据刷新失败，显示上次值' : '监听 / 耳语 / 强插会话'" />
      </el-col>
    </el-row>

    <el-card shadow="never" class="section">
      <template #header>
        <div class="card-header">
          <span>队列实时状态</span>
          <span class="muted">每 3 秒刷新队列统计；等待电话实时推送，断线自动轮询</span>
        </div>
      </template>
      <el-table border :data="queueRows" v-loading="loading" empty-text="暂无队列">
        <el-table-column label="队列" min-width="170">
          <template #default="{ row }">
            <div class="ellipsis" :title="row.definition.name">{{ row.definition.name }}</div>
            <div class="muted small">
              {{ queueStrategyLabel(row.definition.strategy) }}
              <el-tag v-if="!row.definition.enabled" size="small" type="info">已禁用</el-tag>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="等待人数" width="110">
          <template #default="{ row }">
            <span class="value-strong">{{ row.state?.waiting_calls ?? '-' }}</span>
          </template>
        </el-table-column>
        <el-table-column label="最长等待" width="110">
          <template #default="{ row }">
            {{ row.state ? formatDuration(row.state.longest_wait_seconds) : '-' }}
          </template>
        </el-table-column>
        <el-table-column label="坐席可用 / 总数" width="140">
          <template #default="{ row }">
            <template v-if="row.state">
              {{ row.state.agents.available }} / {{ row.state.agents.total }}
            </template>
            <template v-else>-</template>
          </template>
        </el-table-column>
        <el-table-column label="暂停 / 话后" width="120">
          <template #default="{ row }">
            <template v-if="row.state">
              {{ row.state.agents.paused }} / {{ row.state.agents.wrap_up }}
            </template>
            <template v-else>-</template>
          </template>
        </el-table-column>
        <el-table-column label="已分配" width="90">
          <template #default="{ row }">{{ row.state?.assigned_agents ?? '-' }}</template>
        </el-table-column>
        <el-table-column label="累计（接听 / 放弃 / 超时 / 溢出）" min-width="230">
          <template #default="{ row }">
            <template v-if="row.state">
              {{ row.state.stats.answered }} / {{ row.state.stats.abandoned }} /
              {{ row.state.stats.timeout }} / {{ row.state.stats.overflow }}
            </template>
            <template v-else>-</template>
          </template>
        </el-table-column>
      </el-table>
    </el-card>

    <el-row :gutter="16">
      <el-col :xs="24" :lg="15">
        <el-card shadow="never" class="section">
          <template #header>
            <div class="card-header">
              <span>排队等待</span>
              <span class="muted">共 {{ waitingCalls.length }} 路等待</span>
            </div>
          </template>
          <el-table border :data="waitingCalls" empty-text="当前没有等待中的来电" max-height="360">
            <el-table-column label="队列" min-width="130">
              <template #default="{ row }">
                <el-tag size="small" type="warning">{{ row.queue_name }}</el-tag>
              </template>
            </el-table-column>
            <el-table-column label="主叫 / 被叫" min-width="160">
              <template #default="{ row }">
                <div>{{ row.caller || '-' }}</div>
                <div class="muted small">→ {{ row.callee || '-' }} · {{ directionLabel(row.direction) }}</div>
              </template>
            </el-table-column>
            <el-table-column label="已等待" width="120">
              <template #default="{ row }">
                <span class="value-strong">{{ formatDuration(secondsSince(row.enqueued_at, now)) }}</span>
              </template>
            </el-table-column>
            <el-table-column label="最大等待" width="130">
              <template #default="{ row }">
                <template v-if="row.max_wait_seconds > 0">
                  <div>{{ formatDuration(row.max_wait_seconds) }}</div>
                  <div class="muted small">剩余 {{ formatDuration(waitingRemaining(row)) }}</div>
                </template>
                <span v-else class="muted">不限</span>
              </template>
            </el-table-column>
            <el-table-column label="入队时间" width="160">
              <template #default="{ row }">{{ formatDateTime(row.enqueued_at) }}</template>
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
        </el-card>
      </el-col>

      <el-col :xs="24" :lg="9">
        <el-card shadow="never" class="section">
          <template #header>
            <div class="card-header">
              <span>最近通话事件</span>
              <span class="muted">call.* 实时推送</span>
            </div>
          </template>
          <div v-if="recentEvents.length === 0" class="empty-events">
            暂无通话事件。坐席分配、应答和挂断会实时出现在这里。
          </div>
          <div v-else class="event-list">
            <div
              v-for="entry in recentEvents"
              :key="entry.id"
              class="event-item"
              :class="{ clickable: Boolean(eventCallMeta(entry).node && eventCallMeta(entry).callId) }"
              @click="openCall(eventCallMeta(entry).node, eventCallMeta(entry).callId)"
            >
              <div class="event-head">
                <el-tag size="small" :type="eventTagType(entry.type)">
                  {{ eventLabel(entry.type) }}
                </el-tag>
                <span class="muted small">{{ formatTime(entry.ts) }}</span>
              </div>
              <div class="event-summary">{{ eventSummary(entry) }}</div>
              <div class="muted small">
                {{ eventCallMeta(entry).caller || '-' }} → {{ eventCallMeta(entry).callee || '-' }}
                <template v-if="eventCallMeta(entry).node">
                  · 节点 {{ eventCallMeta(entry).node }}
                </template>
              </div>
            </div>
          </div>
        </el-card>
      </el-col>
    </el-row>
  </div>
</template>

<style scoped>
.section {
  margin-bottom: 16px;
}





.card-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}

.muted {
  color: var(--oc-text-3);
  font-size: 12px;
}

.small {
  font-size: 12px;
}

.value-strong {
  font-weight: 600;
}

.ellipsis {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.empty-events {
  padding: 24px 8px;
  color: var(--oc-text-3);
  text-align: center;
  font-size: 13px;
}

.event-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
  max-height: 360px;
  overflow: auto;
}

.event-item {
  padding: 10px 12px;
  border: 1px solid var(--oc-border);
  border-radius: 6px;
  background: var(--oc-surface-2);
}

.event-item.clickable {
  cursor: pointer;
}

.event-item.clickable:hover {
  border-color: var(--oc-border-strong);
  background: var(--oc-primary-soft);
}

.event-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 6px;
}

.event-summary {
  font-size: 13px;
  color: var(--oc-text-1);
  margin-bottom: 4px;
  word-break: break-all;
}
</style>
