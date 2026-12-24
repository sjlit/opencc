<script setup lang="ts">
defineOptions({ name: 'monitor-realtime' })
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { Clock, Microphone, PhoneFilled, Refresh, User } from '@element-plus/icons-vue'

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
import KpiCard, { type KpiMetric } from '@/components/KpiCard.vue'
import PageHeader from '@/components/PageHeader.vue'
import QueueHealthCard, { type QueueHealthData } from '@/components/QueueHealthCard.vue'
import ReportChart from '@/components/ReportChart.vue'
import StatusTag from '@/components/StatusTag.vue'
import WaitProgress from '@/components/WaitProgress.vue'
import { useMetricTrend } from '@/composables/useMetricTrend'
import { useThemeStore } from '@/stores/theme'
import { getChartPalette } from '@/utils/chartTheme'
import { buildTrendOption } from '@/utils/metricTrendChart'
import type { StatusTone } from '@/utils/status'
import { getWaitTone } from '@/utils/waitTone'
import { describeError } from '@/utils/errors'
import {
  formatDuration,
  formatTime,
  secondsSince,
  secondsUntil,
} from '@/utils/format'
import {
  agentIsBusy,
  agentIsReady,
  callEndReasonLabel,
  directionLabel,
  queueStrategyLabel,
} from '@/utils/telephony'
import { mergeQueueStates } from '@/utils/queueStates'

const router = useRouter()
const realtime = useRealtimeStore()
const theme = useThemeStore()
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

const trendPoints = useMetricTrend(
  () => ({
    waiting: waitingCount.value,
    activeCalls: activeCallTotal.value ?? 0,
    available: summary.value.available,
  }),
  now,
)
const waitingSpark = computed(() => trendPoints.value.map((point) => point.waiting))
const activeSpark = computed(() => trendPoints.value.map((point) => point.activeCalls))
const availableSpark = computed(() => trendPoints.value.map((point) => point.available))

function sparkDelta(values: number[]): number | undefined {
  return values.length > 1 ? values[values.length - 1] - values[0] : undefined
}
const availableDelta = computed(() => sparkDelta(availableSpark.value))
const waitingDelta = computed(() => sparkDelta(waitingSpark.value))
const activeDelta = computed(() => sparkDelta(activeSpark.value))

const waitingQueueMetrics = computed<KpiMetric[]>(() => {
  const counts = new Map<string, number>()
  for (const call of waitingCalls.value) {
    counts.set(call.queue_name, (counts.get(call.queue_name) ?? 0) + 1)
  }
  return [...counts.entries()]
    .sort((a, b) => b[1] - a[1])
    .slice(0, 2)
    .map(([name, count]) => ({ label: name, value: count, tone: 'warning' as const }))
})

const monitorModeMetrics = computed<KpiMetric[] | undefined>(() => {
  if (!liveMonitorsActive.value) return undefined
  const active = realtime.monitorList.filter((item) =>
    ['starting', 'originating', 'active', 'ending'].includes(item.state),
  )
  const byMode = (mode: string) => active.filter((item) => item.mode === mode).length
  return [
    { label: '监听', value: byMode('listen'), tone: 'primary' },
    { label: '耳语', value: byMode('whisper'), tone: 'warning' },
    { label: '强插', value: byMode('barge'), tone: 'danger' },
  ]
})

const waitingSorted = computed(() =>
  [...waitingCalls.value].sort((a, b) => a.enqueued_at.localeCompare(b.enqueued_at)),
)

const alertText = computed(() => {
  const dangerCall = waitingCalls.value.find(
    (call) =>
      getWaitTone(secondsSince(call.enqueued_at, now.value), call.max_wait_seconds) === 'danger',
  )
  return dangerCall
    ? `${dangerCall.queue_name} 队列有电话等待已超过上限 80%（${dangerCall.caller || '-'}，已等待 ${formatDuration(secondsSince(dangerCall.enqueued_at, now.value))}），请关注可用坐席。`
    : ''
})

const flashWaitingIds = ref<Record<string, boolean>>({})
let prevWaitingIds: Set<string> | null = null
watch(
  () => waitingCalls.value.map((call) => call.call_id),
  (ids) => {
    const next = new Set(ids)
    if (prevWaitingIds) {
      for (const id of next) {
        if (prevWaitingIds.has(id)) continue
        flashWaitingIds.value = { ...flashWaitingIds.value, [id]: true }
        window.setTimeout(() => {
          flashWaitingIds.value = { ...flashWaitingIds.value, [id]: false }
        }, 1400)
      }
    }
    prevWaitingIds = next
  },
)

const queueRows = computed(() =>
  queues.value.map((definition) => ({
    definition,
    state: queueStates.value[definition.name] ?? null,
  })),
)

const queueHealthRows = computed<QueueHealthData[]>(() =>
  queueRows.value.map(({ definition, state }) => {
    const queueWaiting = waitingCalls.value.filter((call) => call.queue_name === definition.name)
    const enabledMembers = (definition.members ?? []).filter((member) => member.enabled).length
    return {
      name: definition.name,
      strategyLabel: queueStrategyLabel(definition.strategy),
      enabled: definition.enabled,
      waiting: state?.waiting_calls ?? queueWaiting.length,
      longestWaitSeconds:
        state?.longest_wait_seconds ??
        queueWaiting.reduce(
          (max, call) => Math.max(max, secondsSince(call.enqueued_at, now.value)),
          0,
        ),
      maxWaitSeconds: queueWaiting[0]?.max_wait_seconds ?? 0,
      available: state?.agents.available ?? 0,
      busy: state?.agents.busy ?? 0,
      paused: state?.agents.paused ?? 0,
      wrapUp: state?.agents.wrap_up ?? 0,
      loggedOut: state?.agents.logged_out ?? 0,
      notReady: state?.agents.not_ready ?? 0,
      total: state?.agents.total ?? enabledMembers,
      answered: state?.stats.answered ?? 0,
      abandoned: state?.stats.abandoned ?? 0,
      statsLabel: '运行时累计',
    }
  }),
)

const palette = computed(() => getChartPalette(theme.resolved))

const donutOption = computed(() => {
  const p = palette.value
  const count = (fn: (agent: AgentState) => boolean) => agents.value.filter(fn).length
  const loggedOut = count((a) => a.acd_state === 'logged_out')
  const busy = count((a) => agentIsBusy(a))
  const paused = count((a) => a.acd_state === 'paused' && !a.assignment)
  const wrapUp = count((a) => a.acd_state === 'wrap_up' && !a.assignment)
  const ready = count((a) => agentIsReady(a, now.value))
  const other = Math.max(0, agents.value.length - loggedOut - busy - paused - wrapUp - ready)
  const slice = (label: string, value: number, color: string) => ({
    name: label,
    value,
    itemStyle: { color },
  })
  return {
    tooltip: { trigger: 'item', formatter: '{b}：{c} 人（{d}%）' },
    legend: { bottom: 0, left: 'center' },
    series: [
      {
        type: 'pie',
        radius: ['56%', '78%'],
        center: ['50%', '44%'],
        avoidLabelOverlap: true,
        label: { show: false },
        emphasis: { label: { show: true, fontSize: 14, fontWeight: 600 } },
        data: [
          slice('可用', ready, p.success),
          slice('占用', busy, p.primary),
          slice('暂停', paused, p.warning),
          slice('话后处理', wrapUp, p.violet),
          slice('其他', other, p.muted),
          slice('未登录', loggedOut, p.border),
        ],
      },
    ],
  }
})

const trendOption = computed(() => buildTrendOption(palette.value, trendPoints.value))

const recentEvents = computed(() => realtime.callEvents.slice(0, 15))

const EVENT_LABELS: Record<string, string> = {
  'call.assigned': '分配坐席',
  'call.answered': '坐席应答',
  'call.hungup': '坐席挂断',
}

function eventLabel(type: string): string {
  return EVENT_LABELS[type] ?? type
}

function eventTone(type: string): StatusTone {
  if (type === 'call.assigned') return 'ringing'
  if (type === 'call.answered') return 'success'
  return 'info'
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
  void router.push({ name: 'monitor-call-detail', params: { node, callId } })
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

    <el-alert
      v-if="alertText"
      :title="alertText"
      type="error"
      show-icon
      :closable="false"
      class="section"
    />

    <div class="kpi-grid section">
      <KpiCard
        label="坐席在线"
        :value="`${summary.online} / ${summary.total}`"
        unit="已登录 / 全部"
        tone="primary"
        :bar-pct="summary.total > 0 ? (summary.online / summary.total) * 100 : 0"
        :metrics="[{ label: '未登录', value: summary.total - summary.online }]"
      >
        <template #icon><el-icon><User /></el-icon></template>
      </KpiCard>
      <KpiCard
        label="可用坐席"
        :value="summary.available"
        unit="人"
        tone="success"
        :delta-value="availableDelta"
        delta-good-when="up"
        :metrics="[
          { label: '暂停', value: summary.paused, tone: 'warning' },
          { label: '话后', value: summary.wrapUp, tone: 'violet' },
          { label: '占用', value: summary.busy, tone: 'primary' },
        ]"
      >
        <template #icon><el-icon><PhoneFilled /></el-icon></template>
      </KpiCard>
      <KpiCard
        label="排队等待"
        :value="waitingCount"
        unit="路"
        :tone="alertText ? 'danger' : 'warning'"
        :alert="Boolean(alertText)"
        :delta-value="waitingDelta"
        delta-good-when="down"
        :metrics="[
          { label: '最长等待', value: formatDuration(longestWaitingSeconds) },
          ...waitingQueueMetrics,
        ]"
      >
        <template #icon><el-icon><Clock /></el-icon></template>
      </KpiCard>
      <KpiCard
        label="活跃通话"
        :value="activeCallTotal ?? '-'"
        :sub="countsError ? '统计数据刷新失败，显示上次值' : '当前 Call Actor 快照数'"
        tone="primary"
        :delta-value="activeDelta"
        delta-tone="neutral"
        :spark="activeSpark"
      >
        <template #icon><el-icon><PhoneFilled /></el-icon></template>
      </KpiCard>
      <KpiCard
        label="活跃监听"
        :value="activeMonitorCount ?? '-'"
        unit="个"
        :sub="countsError ? '统计数据刷新失败，显示上次值' : undefined"
        tone="violet"
        :metrics="monitorModeMetrics"
      >
        <template #icon><el-icon><Microphone /></el-icon></template>
      </KpiCard>
    </div>

    <div class="bento section">
      <el-card shadow="never" class="bento__cell bento__cell--7">
        <template #header>
          <div class="card-header">
            <span>队列健康</span>
            <span class="muted">分段条 = 坐席状态构成 · 队列统计每 3 秒刷新</span>
          </div>
        </template>
        <div v-if="queueHealthRows.length > 0" class="queue-grid">
          <QueueHealthCard v-for="queue in queueHealthRows" :key="queue.name" :queue="queue" />
        </div>
        <el-empty v-else description="暂无队列" :image-size="56" />
      </el-card>

      <el-card shadow="never" class="bento__cell bento__cell--5">
        <template #header>
          <div class="card-header">
            <span>坐席状态分布</span>
            <span class="muted">共 {{ summary.total }} 人</span>
          </div>
        </template>
        <ReportChart :option="donutOption" :height="224" />
      </el-card>
    </div>

    <div class="bento section">
      <el-card shadow="never" class="bento__cell bento__cell--7">
        <template #header>
          <div class="card-header">
            <span>排队等待（{{ waitingSorted.length }}）</span>
            <span class="muted">按等待时长降序 · 进度条为等待上限占比</span>
          </div>
        </template>
        <TransitionGroup name="waiting-row" tag="div" class="waiting-list">
          <div
            v-for="(call, index) in waitingSorted"
            :key="call.call_id"
            class="waiting-row"
            :class="{
              'is-flash': flashWaitingIds[call.call_id],
              clickable: Boolean(call.node),
            }"
            @click="openCall(call.node, call.call_id)"
          >
            <span class="waiting-row__pos num">#{{ index + 1 }}</span>
            <div class="waiting-row__main">
              <div class="waiting-row__caller">
                {{ call.caller || '-' }} <span class="muted">→ {{ call.callee || '-' }}</span>
                <el-tag size="small" type="warning" effect="plain">{{ call.queue_name }}</el-tag>
                <span class="muted small">{{ directionLabel(call.direction) }}</span>
              </div>
              <WaitProgress
                :elapsed-seconds="secondsSince(call.enqueued_at, now)"
                :max-wait-seconds="call.max_wait_seconds"
                show-exceeded-label
                class="waiting-row__progress"
              />
            </div>
            <div class="waiting-row__time">
              <span class="num waiting-row__elapsed">
                {{ formatDuration(secondsSince(call.enqueued_at, now)) }}
              </span>
              <span class="muted small">
                <template v-if="call.max_wait_seconds > 0">
                  上限 {{ formatDuration(call.max_wait_seconds) }} · 剩余
                  {{ formatDuration(waitingRemaining(call)) }}
                </template>
                <template v-else>不限时</template>
              </span>
            </div>
          </div>
        </TransitionGroup>
        <el-empty v-if="waitingSorted.length === 0" description="当前没有等待中的来电" :image-size="56" />
      </el-card>

      <el-card shadow="never" class="bento__cell bento__cell--5">
        <template #header>
          <div class="card-header">
            <span>最近通话事件</span>
            <span class="muted">call.* 实时推送</span>
          </div>
        </template>
        <div class="timeline">
          <TransitionGroup name="event-row" tag="div">
            <div v-for="entry in recentEvents" :key="entry.id" class="timeline__item">
              <span class="timeline__dot" :class="`tone-${eventTone(entry.type)}`" />
              <div
                class="timeline__body"
                :class="{ clickable: Boolean(eventCallMeta(entry).node && eventCallMeta(entry).callId) }"
                @click="openCall(eventCallMeta(entry).node, eventCallMeta(entry).callId)"
              >
                <div class="timeline__head">
                  <StatusTag :tone="eventTone(entry.type)" :label="eventLabel(entry.type)" />
                  <span class="muted small num">{{ formatTime(entry.ts) }}</span>
                </div>
                <div class="timeline__summary">{{ eventSummary(entry) }}</div>
                <div class="muted small">
                  {{ eventCallMeta(entry).caller || '-' }} → {{ eventCallMeta(entry).callee || '-' }}
                  <template v-if="eventCallMeta(entry).node">
                    · 节点 {{ eventCallMeta(entry).node }}
                  </template>
                </div>
              </div>
            </div>
          </TransitionGroup>
          <div v-if="recentEvents.length === 0" class="muted timeline__empty">
            暂无通话事件。坐席分配、应答和挂断会实时出现在这里。
          </div>
        </div>
      </el-card>
    </div>

    <el-card shadow="never" class="section">
      <template #header>
        <div class="card-header">
          <span>实时趋势（最近 60 秒）</span>
          <span class="muted">前端每秒采样快照 · 刷新后重新积累</span>
        </div>
      </template>
      <ReportChart :option="trendOption" :height="230" />
    </el-card>

  </div>
</template>

<style scoped>
.section {
  margin-bottom: var(--oc-space-4);
}
.muted {
  color: var(--oc-text-3);
  font-size: var(--oc-fs-xs);
}
.small {
  font-size: var(--oc-fs-xs);
}
.card-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--oc-space-3);
}
.kpi-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(180px, 1fr));
  gap: var(--oc-space-4);
}
.bento {
  display: grid;
  grid-template-columns: repeat(12, 1fr);
  gap: var(--oc-space-4);
  align-items: start;
}
.bento__cell--7 { grid-column: span 7; }
.bento__cell--5 { grid-column: span 5; }
@media (max-width: 1200px) {
  .bento__cell--7, .bento__cell--5 { grid-column: 1 / -1; }
}
.queue-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(190px, 1fr));
  gap: var(--oc-space-3);
}

/* 等待列表 */
.waiting-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
  max-height: 420px;
  overflow: auto;
  padding-right: 2px;
}
.waiting-row {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 10px 12px;
  border: 1px solid var(--oc-border);
  border-radius: var(--oc-radius-md);
  background: var(--oc-surface-2);
  transition: background-color 0.3s ease;
}
.waiting-row.clickable, .timeline__body.clickable { cursor: pointer; }
.waiting-row.is-flash { background: var(--oc-warning-soft); }
.waiting-row__pos {
  width: 34px;
  flex-shrink: 0;
  font-weight: 650;
  color: var(--oc-text-3);
  text-align: center;
}
.waiting-row__main { flex: 1; min-width: 0; }
.waiting-row__caller {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  font-weight: 550;
  color: var(--oc-text-1);
}
.waiting-row__progress { margin-top: 6px; max-width: 420px; }
.waiting-row__time {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  flex-shrink: 0;
}
.waiting-row__elapsed {
  font-size: var(--oc-fs-lg);
  font-weight: 650;
  color: var(--oc-text-1);
}
.waiting-row-enter-active, .waiting-row-leave-active { transition: all 0.45s ease; }
.waiting-row-enter-from { opacity: 0; transform: translateY(-8px); background: var(--oc-warning-soft); }
.waiting-row-leave-to { opacity: 0; transform: translateX(16px); }
.waiting-row-move { transition: transform 0.4s ease; }

/* 事件时间线 */
.timeline {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 14px;
  max-height: 420px;
  overflow: auto;
  padding-left: 6px;
  padding-right: 2px;
}
.timeline::before {
  content: '';
  position: absolute;
  top: 6px;
  bottom: 6px;
  left: 11px;
  width: 2px;
  background: var(--oc-border);
}
.timeline__item {
  position: relative;
  display: flex;
  gap: 12px;
  padding-left: 2px;
}
.timeline__dot {
  z-index: 1;
  width: 12px;
  height: 12px;
  margin-top: 4px;
  flex-shrink: 0;
  border-radius: 50%;
  border: 2px solid var(--oc-surface);
  background: var(--oc-text-3);
}
.tone-ringing { background: var(--oc-warning); }
.tone-success { background: var(--oc-success); }
.tone-info { background: var(--oc-text-3); }
.timeline__body {
  flex: 1;
  min-width: 0;
  padding: 8px 10px;
  border-radius: var(--oc-radius-md);
  background: var(--oc-surface-2);
  border: 1px solid var(--oc-border);
}
.timeline__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 4px;
}
.timeline__summary {
  font-size: var(--oc-fs-sm);
  color: var(--oc-text-1);
  margin-bottom: 2px;
  word-break: break-all;
}
.timeline__empty { padding: 24px 8px; text-align: center; }
.event-row-enter-active, .event-row-leave-active { transition: all 0.4s ease; }
.event-row-enter-from { opacity: 0; transform: translateY(-8px); }
.event-row-leave-to { opacity: 0; }
@media (prefers-reduced-motion: reduce) {
  .waiting-row-enter-active, .waiting-row-leave-active,
  .event-row-enter-active, .event-row-leave-active,
  .waiting-row-move { transition: none; }
}
</style>
