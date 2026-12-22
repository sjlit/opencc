<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import dayjs from 'dayjs'
import { Back, FullScreen } from '@element-plus/icons-vue'

import { listAgents } from '@/apis/agents'
import { listCalls } from '@/apis/calls'
import { listMonitors } from '@/apis/monitors'
import { listWaitingCalls } from '@/apis/queues'
import { getCallReport, getQueueReport } from '@/apis/reports'
import type { CallReport, QueueReport } from '@/apis/reports'
import type { AgentState, CallInfo, MonitorState, QueueWaitingCall } from '@/apis/types'
import { useNow } from '@/composables/useNow'
import { usePolling } from '@/composables/usePolling'
import { REALTIME_CHANNELS } from '@/realtime/channels'
import { useRealtimeStore } from '@/stores/realtime'
import { formatDuration, secondsSince } from '@/utils/format'
import { agentIsBusy, agentIsReady } from '@/utils/telephony'
import { getWaitTone } from '@/utils/waitTone'

const route = useRoute()
const router = useRouter()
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

const browserTimezone = Intl.DateTimeFormat().resolvedOptions().timeZone || undefined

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

const longestWaitingSeconds = computed(() => {
  if (waitingCalls.value.length === 0) return 0
  return Math.max(...waitingCalls.value.map((call) => secondsSince(call.enqueued_at, now.value)))
})

const waitProgress = (enqueuedAt: string, maxWaitSeconds: number): number => {
  if (!maxWaitSeconds || maxWaitSeconds <= 0) return 0
  return Math.min(100, Math.round((secondsSince(enqueuedAt, now.value) / maxWaitSeconds) * 100))
}

const waitToneClass = (enqueuedAt: string, maxWaitSeconds: number): string => {
  const tone = getWaitTone(secondsSince(enqueuedAt, now.value), maxWaitSeconds)
  return tone === 'neutral' ? '' : `wb-wait-time--${tone}`
}

const STATE_LABELS: Record<string, string> = {
  logged_out: '未登录',
  available: '空闲',
  paused: '暂停',
  wrap_up: '话后/冷却',
}

function agentStateLabel(acdState: string): string {
  return STATE_LABELS[acdState] ?? acdState
}

function agentStatusClass(acdState: string, hasAssignment: boolean): string {
  if (acdState === 'logged_out') return 'offline'
  if (acdState === 'paused') return 'paused'
  if (acdState === 'wrap_up') return 'wrapup'
  if (hasAssignment) return 'busy'
  return 'available'
}

function agentAssignmentLabel(assignment?: { call_id?: string; queue_name?: string }): string {
  if (!assignment) return ''
  return assignment.queue_name ? `队列 ${assignment.queue_name}` : '通话中'
}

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
  const from = dayjs().startOf('day')
  const to = dayjs().add(1, 'second')
  const base = { from: from.toISOString(), to: to.toISOString(), tz: browserTimezone }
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
    listCalls({ limit: 500 }),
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
  void router.push({ name: 'realtime' })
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
        <h1>值班大屏</h1>
        <span class="wb-time">{{ dayjs(now).format('YYYY-MM-DD HH:mm:ss') }}</span>
      </div>
      <div class="wb-actions">
        <span v-if="!realtime.connected" class="wb-disconnected">实时连接已断开，数据可能过期</span>
        <el-button size="small" :icon="FullScreen" @click="enterFullscreen">全屏</el-button>
        <el-button size="small" :icon="Back" @click="leave">返回控制台</el-button>
      </div>
    </header>

    <el-alert v-if="summaryError" :title="summaryError" type="warning" :closable="false" class="wb-alert" />
    <el-alert v-if="fallbackError" :title="fallbackError" type="warning" :closable="false" class="wb-alert" />

    <section class="wb-kpis">
      <div class="wb-kpi"><span>当前等待</span><strong>{{ summary.waiting }}</strong></div>
      <div class="wb-kpi highlight"><span>最长等待</span><strong>{{ formatDuration(longestWaitingSeconds) }}</strong></div>
      <div class="wb-kpi"><span>活跃通话</span><strong>{{ summary.calls }}</strong></div>
      <div class="wb-kpi"><span>在线坐席</span><strong>{{ summary.online }}</strong></div>
      <div class="wb-kpi"><span>空闲可接单</span><strong>{{ summary.available }}</strong></div>
      <div class="wb-kpi"><span>通话/占用</span><strong>{{ summary.busy }}</strong></div>
      <div class="wb-kpi"><span>暂停</span><strong>{{ summary.paused }}</strong></div>
      <div class="wb-kpi"><span>话后/冷却</span><strong>{{ summary.wrapUp }}</strong></div>
      <div class="wb-kpi"><span>今日人工应答</span><strong>{{ todaySummary.answered ?? '-' }}</strong></div>
      <div class="wb-kpi"><span>今日队列进入</span><strong>{{ todaySummary.offered ?? '-' }}</strong></div>
      <div class="wb-kpi"><span>今日 SLA</span><strong>{{ todaySummary.sla != null ? `${todaySummary.sla}%` : '-' }}</strong></div>
      <div class="wb-kpi"><span>今日放弃率</span><strong>{{ todaySummary.abandon != null ? `${todaySummary.abandon}%` : '-' }}</strong></div>
    </section>

    <section class="wb-main">
      <div class="wb-panel">
        <h2>排队电话（{{ waitingCalls.length }}）</h2>
        <div class="wb-scroll">
          <div v-if="waitingCalls.length === 0" class="wb-empty">当前没有排队电话</div>
          <div v-for="call in waitingCalls" :key="call.call_id" class="wb-waiting-row">
            <div class="wb-waiting-top">
              <span class="wb-queue">{{ call.queue_name }}</span>
              <span class="wb-caller">{{ call.caller || call.call_id }}</span>
              <span class="wb-wait-time" :class="waitToneClass(call.enqueued_at, call.max_wait_seconds)">{{ formatDuration(secondsSince(call.enqueued_at, now)) }}</span>
            </div>
            <div class="wb-progress"><div class="wb-progress-bar" :style="{ width: `${waitProgress(call.enqueued_at, call.max_wait_seconds)}%` }" /></div>
          </div>
        </div>
      </div>

      <div class="wb-panel">
        <h2>坐席状态（{{ agents.length }}）</h2>
        <div class="wb-agent-grid">
          <div
            v-for="agent in agents"
            :key="agent.user_id"
            class="wb-agent"
            :class="agentStatusClass(agent.acd_state, Boolean(agent.assignment))"
          >
            <div class="wb-agent-name">{{ agent.display_name || agent.username || `#${agent.user_id}` }}</div>
            <div class="wb-agent-state">
              {{ agentStateLabel(agent.acd_state) }}
              <template v-if="agent.pause_reason"> · {{ agent.pause_reason }}</template>
            </div>
            <div class="wb-agent-meta">
              {{ agent.current_device_number || '-' }}
              <template v-if="agent.registered"> · 已注册</template>
            </div>
            <div v-if="agent.assignment" class="wb-agent-assign">
              {{ agentAssignmentLabel(agent.assignment) }}
            </div>
          </div>
        </div>
      </div>

      <div class="wb-panel">
        <h2>活跃通话（{{ activeCallList.length }}）· 监听 {{ summary.monitors }}</h2>
        <div class="wb-scroll">
          <div v-if="activeCallList.length === 0" class="wb-empty">当前没有活跃通话</div>
          <div v-for="call in activeCallList" :key="`${call.node}:${call.call_id}`" class="wb-call-row">
            <span class="wb-caller">{{ call.caller || '-' }} → {{ call.callee || '-' }}</span>
            <span class="wb-call-meta">{{ call.node }} · {{ call.state }} · {{ formatDuration(secondsSince(call.started_at, now)) }}</span>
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

.wb-progress {
  height: 4px;
  background: var(--oc-border-strong);
  border-radius: 2px;
  overflow: hidden;
}

.wb-progress-bar {
  height: 100%;
  background: var(--oc-warning-text);
}

.wb-agent-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(140px, 1fr));
  gap: 10px;
  overflow: auto;
  align-content: start;
  flex: 1;
}

.wb-agent {
  border-radius: 6px;
  padding: 10px;
  background: var(--oc-surface-2);
  border-left: 4px solid var(--oc-text-3);
}

.wb-agent.available { border-left-color: var(--oc-success); }
.wb-agent.busy { border-left-color: var(--oc-primary); }
.wb-agent.paused { border-left-color: var(--oc-warning); }
.wb-agent.wrapup { border-left-color: var(--oc-status-wrapup); }
.wb-agent.offline { opacity: 0.55; }

.wb-agent-name {
  font-weight: 600;
  margin-bottom: 4px;
}

.wb-agent-state {
  font-size: 12px;
  color: var(--oc-text-2);
}

.wb-agent-meta,
.wb-agent-assign {
  margin-top: 4px;
  font-size: 12px;
  color: var(--oc-text-3);
}

.wb-call-row {
  display: flex;
  flex-direction: column;
  gap: 2px;
  background: var(--oc-surface-2);
  border-radius: 6px;
  padding: 8px 10px;
}

.wb-call-meta {
  color: var(--oc-text-3);
  font-size: 12px;
}

@media (max-width: 1100px) {
  .wb-main {
    grid-template-columns: 1fr;
  }
}
</style>
