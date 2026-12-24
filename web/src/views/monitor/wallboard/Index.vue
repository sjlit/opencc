<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Back, FullScreen } from '@element-plus/icons-vue'

import AgentTile, { type AgentTileData } from '@/components/AgentTile.vue'
import ReportChart from '@/components/ReportChart.vue'
import StatusTag from '@/components/StatusTag.vue'
import WaitProgress from '@/components/WaitProgress.vue'
import { useMetricTrend } from '@/composables/useMetricTrend'
import { getChartPalette } from '@/utils/chartTheme'
import { buildTrendOption } from '@/utils/metricTrendChart'
import { toAgentTileData } from '@/utils/agentTileData'

import { listAgents } from '@/apis/agents'
import { listAllCalls } from '@/apis/calls'
import { listMonitors } from '@/apis/monitors'
import { listWaitingCalls } from '@/apis/queues'
import { getCallReport, getQueueReport } from '@/apis/reports'
import { useQueryPolicyStore } from '@/stores/queryPolicy'
import { resolvePreset } from '@/utils/timeRange'
import type { CallReport, QueueReport } from '@/apis/reports'
import type { AgentState, CallInfo, MonitorState, QueueWaitingCall } from '@/apis/types'
import { useNow } from '@/composables/useNow'
import { usePolling } from '@/composables/usePolling'
import { REALTIME_CHANNELS } from '@/realtime/channels'
import { useRealtimeStore } from '@/stores/realtime'
import { formatDateTime, formatDuration, secondsSince } from '@/utils/format'
import { agentIsBusy, agentIsReady, callStateLabel, callStateTone } from '@/utils/telephony'
import { getWaitTone } from '@/utils/waitTone'

const route = useRoute()
const router = useRouter()
const palette = computed(() => getChartPalette('dark'))
const realtime = useRealtimeStore()
const now = useNow(1000)

const queueFilter = computed(() => {
  const raw = String(route.query.queues ?? '')
  return raw
    .split(',')
    .map((item) => item.trim())
    .filter(Boolean)
})
const allowedQueue = (name?: string): boolean => {
  if (queueFilter.value.length === 0) return true
  return Boolean(name && queueFilter.value.includes(name))
}

const callSummary = ref<CallReport | null>(null)
const queueSummary = ref<QueueReport | null>(null)
const summaryError = ref('')

const restAgents = ref<AgentState[]>([])
const restWaiting = ref<QueueWaitingCall[]>([])
const restCalls = ref<CallInfo[]>([])
const restMonitors = ref<MonitorState[]>([])
const fallbackError = ref('')

const policyStore = useQueryPolicyStore()

const liveAgentsActive = computed(() => realtime.agentsInitialized && realtime.connected)
const liveWaitingActive = computed(() => realtime.waitingInitialized && realtime.connected)
const liveCallsActive = computed(() => realtime.callsInitialized && realtime.connected)
const liveMonitorsActive = computed(() => realtime.monitorsInitialized && realtime.connected)
const allLive = computed(
  () =>
    liveAgentsActive.value &&
    liveWaitingActive.value &&
    liveCallsActive.value &&
    liveMonitorsActive.value,
)
const activeMonitorStates = new Set(['starting', 'originating', 'active', 'ending'])

const activeCallList = computed(() =>
  liveCallsActive.value ? realtime.callList : restCalls.value,
)
const waitingCalls = computed(() =>
  (liveWaitingActive.value ? realtime.waitingList : restWaiting.value).filter((call) =>
    allowedQueue(call.queue_name),
  ),
)
const agents = computed(() => (liveAgentsActive.value ? realtime.agentList : restAgents.value))
const activeMonitors = computed(() =>
  (liveMonitorsActive.value ? realtime.monitorList : restMonitors.value).filter((item) =>
    activeMonitorStates.has(item.state),
  ),
)

const summary = computed(() => {
  const loggedIn = agents.value.filter((item) => item.acd_state !== 'logged_out')
  const available = loggedIn.filter((item) => agentIsReady(item, now.value))
  const paused = loggedIn.filter((item) => item.acd_state === 'paused')
  const wrapUp = loggedIn.filter((item) => item.acd_state === 'wrap_up')
  const busy = loggedIn.filter((item) => agentIsBusy(item))
  return {
    online: loggedIn.length,
    available: available.length,
    paused: paused.length,
    wrapUp: wrapUp.length,
    busy: busy.length,
    waiting: waitingCalls.value.length,
    calls: activeCallList.value.length,
    monitors: activeMonitors.value.length,
  }
})

const trendPoints = useMetricTrend(
  () => ({
    waiting: summary.value.waiting,
    activeCalls: summary.value.calls,
    available: summary.value.available,
  }),
  now,
)

const longestWaitingSeconds = computed(() => {
  if (waitingCalls.value.length === 0) return 0
  return Math.max(...waitingCalls.value.map((call) => secondsSince(call.enqueued_at, now.value)))
})

const waitingSorted = computed(() =>
  [...waitingCalls.value].sort((a, b) => a.enqueued_at.localeCompare(b.enqueued_at)),
)

const queueWaitingCounts = computed(() => {
  const counts = new Map<string, number>()
  for (const call of waitingCalls.value) {
    counts.set(call.queue_name, (counts.get(call.queue_name) ?? 0) + 1)
  }
  return [...counts.entries()]
    .map(([name, count]) => ({ name, count }))
    .sort((a, b) => b.count - a.count)
})

const longestDanger = computed(() => {
  const first = waitingSorted.value[0]
  return Boolean(
    first &&
      getWaitTone(secondsSince(first.enqueued_at, now.value), first.max_wait_seconds) === 'danger',
  )
})

const trendOption = computed(() => buildTrendOption(palette.value, trendPoints.value))

function tileData(agent: AgentState): AgentTileData {
  return toAgentTileData(agent, now.value, activeCallList.value)
}

const flashAgentIds = ref<Record<number, boolean>>({})
let prevAgentSnapshot: Map<number, string> | null = null
watch(
  () => agents.value,
  (list) => {
    const next = new Map(
      list.map((agent) => [
        agent.user_id,
        `${agent.acd_state}|${agent.assignment?.call_id ?? ''}|${agent.pause_reason ?? ''}`,
      ]),
    )
    if (prevAgentSnapshot) {
      for (const [userId, key] of next) {
        if (prevAgentSnapshot.get(userId) === key) continue
        flashAgentIds.value = { ...flashAgentIds.value, [userId]: true }
        window.setTimeout(() => {
          flashAgentIds.value = { ...flashAgentIds.value, [userId]: false }
        }, 1300)
      }
    }
    prevAgentSnapshot = next
  },
)

const summaryDataUntil = computed(() => {
  return callSummary.value?.data_until || queueSummary.value?.data_until || ''
})
const todaySummary = computed(() => {
  const queue = queueSummary.value?.summary
  const calls = callSummary.value?.summary
  return {
    answered: calls?.answered ?? null,
    offered: queue?.offered ?? null,
    sla: queue?.service_level_pct ?? null,
    abandon: queue?.abandonment_rate_pct ?? null,
  }
})

async function loadSummary(): Promise<void> {
  if (!policyStore.timezone) {
    await policyStore.load()
  }
  const base = resolvePreset('today')
  try {
    const [calls, queues] = await Promise.all([
      getCallReport({ ...base, interval: 'hour' }),
      getQueueReport({ ...base, interval: 'hour' }),
    ])
    callSummary.value = calls
    queueSummary.value = queues
    summaryError.value = ''
  } catch {
    summaryError.value = '今日累计数据刷新失败，显示上次值'
  }
}

async function loadRestSnapshot(): Promise<void> {
  const [agentsResult, waitingResult, callsResult, monitorsResult] = await Promise.allSettled([
    listAgents(),
    listWaitingCalls(),
    listAllCalls(),
    listMonitors(),
  ])
  const failed: string[] = []
  if (agentsResult.status === 'fulfilled') restAgents.value = agentsResult.value.agents
  else failed.push('坐席')
  if (waitingResult.status === 'fulfilled') restWaiting.value = waitingResult.value
  else failed.push('等待电话')
  if (callsResult.status === 'fulfilled') restCalls.value = callsResult.value.items
  else failed.push('活跃通话')
  if (monitorsResult.status === 'fulfilled') restMonitors.value = monitorsResult.value.monitors
  else failed.push('监听')
  fallbackError.value = failed.length > 0 ? `实时断线回退数据刷新失败：${failed.join('、')}，显示上次值` : ''
}

function enterFullscreen(): void {
  const element = document.documentElement
  if (element.requestFullscreen) {
    void element.requestFullscreen().catch(() => undefined)
  }
}

function leave(): void {
  void router.push({ name: 'monitor-realtime' })
}

usePolling(loadSummary, { intervalMs: 30000 })
const fallbackPolling = usePolling(loadRestSnapshot, {
  intervalMs: 5000,
  enabled: () => !allLive.value,
})
watch(allLive, (live) => {
  if (!live) fallbackPolling.refresh()
})

onMounted(() => {
  realtime.start()
  realtime.ensureSubscription(REALTIME_CHANNELS.agents.id, REALTIME_CHANNELS.agents.spec)
  realtime.ensureSubscription(REALTIME_CHANNELS.waiting.id, REALTIME_CHANNELS.waiting.spec)
  realtime.ensureSubscription(REALTIME_CHANNELS.calls.id, REALTIME_CHANNELS.calls.spec)
  realtime.ensureSubscription(REALTIME_CHANNELS.monitors.id, REALTIME_CHANNELS.monitors.spec)
})

onBeforeUnmount(() => {
  realtime.releaseSubscription(REALTIME_CHANNELS.agents.id)
  realtime.releaseSubscription(REALTIME_CHANNELS.waiting.id)
  realtime.releaseSubscription(REALTIME_CHANNELS.calls.id)
  realtime.releaseSubscription(REALTIME_CHANNELS.monitors.id)
  realtime.stop()
})
</script>

<template>
  <div class="wallboard">
    <header class="wb-header">
      <div class="wb-title">
        <span class="wb-dot" :class="{ connected: realtime.connected }" />
        <h1>监控大屏</h1>
        <span class="wb-time">{{ formatDateTime(new Date(now).toISOString()) }}</span>
      </div>
      <div class="wb-actions">
        <span v-if="!realtime.connected" class="wb-disconnected">实时连接已断开，数据可能过期</span>
        <el-button size="small" :icon="FullScreen" @click="enterFullscreen">全屏</el-button>
        <el-button size="small" :icon="Back" @click="leave">返回控制台</el-button>
      </div>
    </header>

    <el-alert v-if="summaryError" :title="summaryError" type="warning" :closable="false" class="wb-alert" />
    <el-alert v-if="fallbackError" :title="fallbackError" type="warning" :closable="false" class="wb-alert" />

    <section class="wb-heroes">
      <div class="wb-hero" :class="{ 'wb-hero--danger': longestDanger }">
        <span class="wb-hero__label">当前等待</span>
        <strong class="wb-hero__value num">{{ summary.waiting }}</strong>
        <span class="wb-hero__sub">队列：{{ queueWaitingCounts.map((q) => `${q.name} ×${q.count}`).join(' · ') || '无' }}</span>
      </div>
      <div class="wb-hero" :class="{ 'wb-hero--warn': summary.waiting > 0 && !longestDanger }">
        <span class="wb-hero__label">最长等待</span>
        <strong class="wb-hero__value num">{{ formatDuration(longestWaitingSeconds) }}</strong>
        <span class="wb-hero__sub">排队等待最久来电</span>
      </div>
      <div class="wb-hero">
        <span class="wb-hero__label">可用坐席</span>
        <strong class="wb-hero__value num">{{ summary.available }}</strong>
        <span class="wb-hero__sub">在线 {{ summary.online }} / {{ agents.length }}</span>
      </div>
      <div class="wb-hero">
        <span class="wb-hero__label">活跃通话</span>
        <strong class="wb-hero__value num">{{ summary.calls }}</strong>
        <span class="wb-hero__sub">监听会话 {{ summary.monitors }}</span>
      </div>
      <div class="wb-hero wb-hero--ring">
        <div
          class="wb-ring"
          :style="`--sla-pct:${todaySummary.sla ?? 0}`"
          role="img"
          :aria-label="`今日 SLA ${todaySummary.sla ?? '-'}%`"
        >
          <span class="wb-ring__value num">{{ todaySummary.sla != null ? `${todaySummary.sla}%` : '-' }}</span>
        </div>
        <span class="wb-hero__label">今日 SLA<template v-if="summaryDataUntil">（截至 {{ formatDateTime(summaryDataUntil) }}）</template></span>
      </div>
    </section>

    <section class="wb-kpis">
      <div class="wb-kpi"><span>今日人工应答<template v-if="summaryDataUntil">（截至 {{ formatDateTime(summaryDataUntil) }}）</template></span><strong class="num">{{ todaySummary.answered ?? '-' }}</strong></div>
      <div class="wb-kpi"><span>今日队列进入<template v-if="summaryDataUntil">（截至 {{ formatDateTime(summaryDataUntil) }}）</template></span><strong class="num">{{ todaySummary.offered ?? '-' }}</strong></div>
      <div class="wb-kpi"><span>今日放弃率<template v-if="summaryDataUntil">（截至 {{ formatDateTime(summaryDataUntil) }}）</template></span><strong class="num">{{ todaySummary.abandon != null ? `${todaySummary.abandon}%` : '-' }}</strong></div>
      <div class="wb-kpi">
        <span>坐席构成</span>
        <strong class="wb-kpi__text num">暂停 {{ summary.paused }} · 话后 {{ summary.wrapUp }} · 占用 {{ summary.busy }}</strong>
      </div>
    </section>

    <section class="wb-panel wb-trend">
      <h2>实时趋势（最近 60 秒）</h2>
      <ReportChart :option="trendOption" :height="210" chart-theme="dark" />
    </section>

    <section class="wb-main">
      <div class="wb-panel">
        <h2>排队等待（{{ waitingCalls.length }}）</h2>
        <div class="wb-scroll">
          <div v-if="waitingCalls.length === 0" class="wb-empty">当前没有排队电话</div>
          <div v-for="(call, index) in waitingSorted" :key="call.call_id" class="wb-waiting-row">
            <div class="wb-waiting-top">
              <span class="wb-pos num">#{{ index + 1 }}</span>
              <span class="wb-queue">{{ call.queue_name }}</span>
              <span class="wb-caller">{{ call.caller || call.call_id }}</span>
              <span class="wb-wait-time num">{{ formatDuration(secondsSince(call.enqueued_at, now)) }}</span>
            </div>
            <WaitProgress
              :elapsed-seconds="secondsSince(call.enqueued_at, now)"
              :max-wait-seconds="call.max_wait_seconds"
              show-exceeded-label
              class="wb-wait-progress"
            />
          </div>
        </div>
      </div>

      <div class="wb-panel">
        <h2>坐席状态（{{ agents.length }}）</h2>
        <div class="wb-tile-grid">
          <AgentTile
            v-for="agent in agents"
            :key="agent.user_id"
            :agent="tileData(agent)"
            :flash="Boolean(flashAgentIds[agent.user_id])"
          />
        </div>
      </div>

      <div class="wb-panel">
        <h2>活跃通话（{{ activeCallList.length }}）· 监听 {{ summary.monitors }}</h2>
        <div class="wb-scroll">
          <div v-if="activeCallList.length === 0" class="wb-empty">当前没有活跃通话</div>
          <div v-for="call in activeCallList" :key="`${call.node}:${call.call_id}`" class="wb-call-row">
            <span class="wb-caller">{{ call.caller || '-' }} → {{ call.callee || '-' }}</span>
            <span class="wb-call-meta">
              <StatusTag :tone="callStateTone(call.state)" :label="callStateLabel(call.state)" />
              <span class="num">{{ formatDuration(secondsSince(call.started_at, now)) }}</span>
              · {{ call.node }}
            </span>
          </div>
        </div>
      </div>
    </section>
  </div>
</template>

<style scoped>
.wallboard {
  /* 大屏恒深色：局部覆写为深色令牌集，与全局主题无关 */
  color-scheme: dark;
  --oc-bg-page: #0b0f14;
  --oc-surface: #11161d;
  --oc-surface-2: #1b2330;
  --oc-border: #26303d;
  --oc-border-strong: #3a4756;
  --oc-text-1: #e6edf3;
  --oc-text-2: #b8c2cc;
  --oc-text-3: #8b98a8;
  --oc-primary: #3b82f6;
  --oc-success: #22c55e;
  --oc-warning: #f59e0b;
  --oc-warning-text: #fbbf24;
  --oc-danger: #f87171;
  --oc-status-available: #22c55e;
  --oc-status-busy: #3b82f6;
  --oc-status-paused: #f59e0b;
  --oc-status-wrapup: #f59e0b;
  --oc-status-offline: #8b98a8;
  --el-bg-color: #11161d;
  --el-bg-color-overlay: #1a212c;
  /* EP 告警/标签深色阶梯（与 tokens.css html.dark 同值），避免浅色模式下亮底 */
  --el-color-success: #22c55e;
  --el-color-success-light-9: #0d211b;
  --el-color-success-dark-2: #4ade80;
  --el-color-warning: #f59e0b;
  --el-color-warning-light-9: #221d13;
  --el-color-warning-dark-2: #fbbf24;
  --el-color-danger: #f87171;
  --el-color-danger-light-9: #23191d;
  --el-color-danger-dark-2: #fca5a5;
  --el-color-info-light-9: #191e24;
  --el-color-info-dark-2: #cbd5e1;
  --el-text-color-primary: #e6edf3;
  --el-text-color-regular: #b8c2cc;
  --el-border-color: #334052;
  --el-border-color-light: #26303d;
  --el-fill-color-light: #171e27;
  min-height: 100vh;
  background: var(--oc-bg-page);
  color: var(--oc-text-1);
  padding: 16px 20px;
  box-sizing: border-box;
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.wb-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}

.wb-title {
  display: flex;
  align-items: center;
  gap: 12px;
}

.wb-title h1 {
  margin: 0;
  font-size: 22px;
  letter-spacing: 2px;
}

.wb-time {
  color: var(--oc-text-3);
  font-variant-numeric: tabular-nums;
}

.wb-dot {
  width: 12px;
  height: 12px;
  border-radius: 50%;
  background: var(--oc-danger);
}

.wb-dot.connected {
  background: var(--oc-success);
}

.wb-actions {
  display: flex;
  align-items: center;
  gap: 8px;
}

.wb-disconnected {
  color: var(--oc-danger);
  font-weight: 600;
}

.wb-alert {
  margin-bottom: 0;
}

.wb-kpis {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
  gap: 10px;
}

.wb-kpi {
  background: var(--oc-surface);
  border: 1px solid var(--oc-border);
  border-radius: 8px;
  padding: 12px 14px;
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.wb-kpi span {
  color: var(--oc-text-3);
  font-size: 13px;
}

.wb-kpi strong {
  font-size: 24px;
  font-variant-numeric: tabular-nums;
}

.wb-kpi.highlight strong {
  color: var(--oc-warning-text);
}

.wb-main {
  display: grid;
  grid-template-columns: 1fr 1.4fr 1fr;
  gap: 14px;
  flex: 1;
  min-height: 0;
}

.wb-panel {
  background: var(--oc-surface);
  border: 1px solid var(--oc-border);
  border-radius: 8px;
  padding: 14px;
  display: flex;
  flex-direction: column;
  min-height: 340px;
}

.wb-panel h2 {
  margin: 0 0 12px;
  font-size: 16px;
  color: var(--oc-text-2);
}

.wb-scroll {
  overflow: auto;
  flex: 1;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.wb-empty {
  color: var(--oc-text-3);
  padding: 20px 0;
  text-align: center;
}

.wb-waiting-row {
  background: var(--oc-surface-2);
  border-radius: 6px;
  padding: 10px;
}

.wb-waiting-top {
  display: flex;
  justify-content: space-between;
  gap: 8px;
  font-size: 14px;
  margin-bottom: 6px;
}

.wb-queue {
  color: var(--oc-warning-text);
}

.wb-caller {
  flex: 1;
}

.wb-wait-time {
  color: var(--oc-text-2);
  font-variant-numeric: tabular-nums;
}

.wb-wait-time--warn {
  color: var(--oc-warning-text);
}

.wb-wait-time--danger {
  color: var(--oc-danger);
  font-weight: 600;
}

.wb-wait-progress {
  width: 100%;
}
.wb-pos {
  color: var(--oc-text-3);
  font-weight: 650;
}

.wb-heroes {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(190px, 1fr));
  gap: 12px;
}
.wb-hero {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 16px;
  border-radius: 10px;
  background: var(--oc-surface);
  border: 1px solid var(--oc-border);
}
.wb-hero__label {
  font-size: 14px;
  color: var(--oc-text-3);
}
.wb-hero__value {
  font-size: clamp(38px, 4vw, 56px);
  font-weight: 700;
  line-height: 1.1;
}
.wb-hero--warn .wb-hero__value { color: var(--oc-warning-text); }
.wb-hero--danger {
  border-color: var(--oc-danger);
}
.wb-hero--danger .wb-hero__value { color: var(--oc-danger); }
.wb-hero__sub {
  font-size: 12px;
  color: var(--oc-text-2);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.wb-hero--ring { align-items: center; justify-content: center; text-align: center; }
.wb-ring {
  --sla-pct: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 110px;
  height: 110px;
  border-radius: 50%;
  background: conic-gradient(var(--oc-success) calc(var(--sla-pct) * 1%), var(--oc-border) 0);
}
.wb-ring__value {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 86px;
  height: 86px;
  border-radius: 50%;
  background: var(--oc-surface-2);
  font-size: 20px;
  font-weight: 700;
}
.wb-kpi__text {
  font-size: 16px !important;
  padding-top: 6px;
}
.wb-trend { min-height: 0; }
.wb-tile-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(200px, 1fr));
  gap: 10px;
  overflow: auto;
  align-content: start;
  flex: 1;
  padding-right: 2px;
}

@media (max-width: 1100px) {
  .wb-main {
    grid-template-columns: 1fr;
  }
}
</style>
