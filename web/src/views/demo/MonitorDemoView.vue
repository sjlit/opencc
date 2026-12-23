<script setup lang="ts">
defineOptions({ name: 'monitor-demo' })
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import {
  Clock,
  Microphone,
  PhoneFilled,
  RefreshRight,
  User,
  VideoPause,
  VideoPlay,
  WarningFilled,
} from '@element-plus/icons-vue'

import PageHeader from '@/components/PageHeader.vue'
import ReportChart from '@/components/ReportChart.vue'
import StatusTag from '@/components/StatusTag.vue'
import WaitProgress from '@/components/WaitProgress.vue'
import { getChartPalette } from '@/utils/chartTheme'
import { formatDuration } from '@/utils/format'
import { useThemeStore } from '@/stores/theme'
import { getWaitTone } from '@/utils/waitTone'
import AgentTile, { type AgentTileData } from '@/components/AgentTile.vue'
import KpiCard from '@/components/KpiCard.vue'
import QueueHealthCard, { type QueueHealthData } from '@/components/QueueHealthCard.vue'
import {
  burstDemoWaiting,
  createDemoState,
  stepDemo,
  type DemoAgent,
  type DemoEventType,
  type DemoState,
  type DemoStepResult,
} from './mock'

const theme = useThemeStore()
const palette = computed(() => getChartPalette(theme.resolved))

const state = ref<DemoState>(createDemoState())
const paused = ref(false)
const flashWaiting = ref<Record<string, boolean>>({})
const flashAgents = ref<Record<number, boolean>>({})
const hotEventIds = ref<number[]>([])
let timer: number | null = null

function applyResult(result: DemoStepResult): void {
  for (const id of result.enteredWaitingIds) {
    flashWaiting.value = { ...flashWaiting.value, [id]: true }
    window.setTimeout(() => {
      flashWaiting.value = { ...flashWaiting.value, [id]: false }
    }, 1400)
  }
  for (const id of result.changedAgentIds) {
    flashAgents.value = { ...flashAgents.value, [id]: true }
    window.setTimeout(() => {
      flashAgents.value = { ...flashAgents.value, [id]: false }
    }, 1400)
  }
  if (result.newEventIds.length > 0) {
    hotEventIds.value = result.newEventIds
    window.setTimeout(() => {
      hotEventIds.value = []
    }, 1600)
  }
}

function tick(): void {
  if (paused.value) return
  applyResult(stepDemo(state.value))
}

function handleBurst(): void {
  applyResult(burstDemoWaiting(state.value))
}

function handleReset(): void {
  state.value = createDemoState()
  flashWaiting.value = {}
  flashAgents.value = {}
  hotEventIds.value = []
}

onMounted(() => {
  timer = window.setInterval(tick, 1000)
})
onBeforeUnmount(() => {
  if (timer) window.clearInterval(timer)
  timer = null
})

const agents = computed(() => state.value.agents)
const summary = computed(() => {
  let online = 0
  let available = 0
  let pausedCount = 0
  let wrapUp = 0
  let busy = 0
  for (const agent of agents.value) {
    if (agent.state !== 'logged_out') online += 1
    if (agent.state === 'available') available += 1
    if (agent.state === 'paused') pausedCount += 1
    if (agent.state === 'wrap_up') wrapUp += 1
    if (agent.state === 'busy' || agent.state === 'ringing') busy += 1
  }
  return { total: agents.value.length, online, available, paused: pausedCount, wrapUp, busy }
})

const waitingSorted = computed(() =>
  [...state.value.waiting].sort((a, b) => a.enqueuedAt - b.enqueuedAt),
)
const longestAmong = (queueName?: string) => {
  const now = state.value.tick
  const list = state.value.waiting.filter((call) => !queueName || call.queueName === queueName)
  return list.reduce((max, call) => Math.max(max, now - call.enqueuedAt), 0)
}
const longestWaiting = computed(() => longestAmong())
const slaPct = computed(() =>
  state.value.answeredToday > 0
    ? Math.round((state.value.answeredWithinSla / state.value.answeredToday) * 1000) / 10
    : 0,
)
const abandonPct = computed(() => {
  const abandoned = state.value.offeredToday - state.value.answeredToday
  return state.value.offeredToday > 0
    ? Math.round((abandoned / state.value.offeredToday) * 1000) / 10
    : 0
})
const alertText = computed(() => {
  const dangerCall = waitingSorted.value.find(
    (call) => getWaitTone(state.value.tick - call.enqueuedAt, call.maxWaitSeconds) === 'danger',
  )
  return dangerCall
    ? `${dangerCall.queueName} 队列有电话等待超过上限 80%（${dangerCall.caller}，已等待 ${formatDuration(state.value.tick - dangerCall.enqueuedAt)}），请关注。`
    : ''
})

const QUEUE_BASE: Record<string, { answered: number; abandoned: number }> = {
  sales: { answered: 42, abandoned: 5 },
  support: { answered: 35, abandoned: 3 },
  billing: { answered: 19, abandoned: 2 },
}
const queueRows = computed<QueueHealthData[]>(() =>
  Object.keys(QUEUE_BASE).map((name) => {
    const members = agents.value.filter((agent) => agent.queues.includes(name))
    const count = (states: string[]) => members.filter((agent) => states.includes(agent.state)).length
    return {
      name,
      waiting: state.value.waiting.filter((call) => call.queueName === name).length,
      longestWaitSeconds: longestAmong(name),
      maxWaitSeconds: name === 'support' ? 90 : 60,
      available: count(['available']),
      busy: count(['busy', 'ringing']),
      paused: count(['paused']),
      wrapUp: count(['wrap_up']),
      loggedOut: count(['logged_out']),
      total: members.length || 1,
      answered: QUEUE_BASE[name]?.answered ?? 0,
      abandoned: QUEUE_BASE[name]?.abandoned ?? 0,
    }
  }),
)

const trendSpark = computed(() => ({
  waiting: state.value.trend.map((point) => point.waiting),
  active: state.value.trend.map((point) => point.activeCalls),
  available: state.value.trend.map((point) => point.available),
}))

function sparkDelta(values: number[]): number | undefined {
  return values.length > 1 ? values[values.length - 1] - values[0] : undefined
}
const availableDelta = computed(() => sparkDelta(trendSpark.value.available))
const waitingDelta = computed(() => sparkDelta(trendSpark.value.waiting))
const activeDelta = computed(() => sparkDelta(trendSpark.value.active))
const ringingCount = computed(() => agents.value.filter((a) => a.state === 'ringing').length)
const bridgedCount = computed(() => agents.value.filter((a) => a.state === 'busy').length)

const donutOption = computed(() => {
  const p = palette.value
  const slice = (label: string, states: string[], color: string) => ({
    name: label,
    value: agents.value.filter((agent) => states.includes(agent.state)).length,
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
          slice('可用', ['available'], p.success),
          slice('通话中', ['busy', 'ringing'], p.primary),
          slice('暂停', ['paused'], p.warning),
          slice('话后处理', ['wrap_up'], p.violet),
          slice('未登录', ['logged_out'], p.muted),
        ],
      },
    ],
  }
})

const trendOption = computed(() => {
  const p = palette.value
  const trend = state.value.trend
  return {
    tooltip: { trigger: 'axis' },
    legend: { data: ['排队等待', '活跃通话', '可用坐席'] },
    grid: { left: 36, right: 16, top: 36, bottom: 28 },
    xAxis: {
      type: 'category',
      boundaryGap: false,
      data: trend.map((point) => `T+${point.tick}s`),
      axisLabel: { show: false },
    },
    yAxis: { type: 'value', minInterval: 1 },
    series: [
      {
        name: '排队等待',
        type: 'line',
        smooth: true,
        symbol: 'none',
        data: trend.map((point) => point.waiting),
        itemStyle: { color: p.warning },
        lineStyle: { width: 2 },
        areaStyle: { opacity: 0.16 },
      },
      {
        name: '活跃通话',
        type: 'line',
        smooth: true,
        symbol: 'none',
        data: trend.map((point) => point.activeCalls),
        itemStyle: { color: p.primary },
        lineStyle: { width: 2 },
        areaStyle: { opacity: 0.12 },
      },
      {
        name: '可用坐席',
        type: 'line',
        smooth: true,
        symbol: 'none',
        data: trend.map((point) => point.available),
        itemStyle: { color: p.success },
        lineStyle: { width: 2, type: 'dashed' },
      },
    ],
  }
})


const TILE_LABELS: Record<DemoAgent['state'], string> = {
  available: '可用',
  busy: '通话中',
  ringing: '振铃中',
  paused: '暂停',
  wrap_up: '话后处理',
  logged_out: '未登录',
}

function tileData(agent: DemoAgent): AgentTileData {
  const elapsed = Math.max(0, state.value.tick - agent.stateSince)
  return {
    name: agent.name,
    device: agent.device,
    state: agent.state,
    stateLabel: TILE_LABELS[agent.state],
    elapsedSeconds: elapsed,
    callElapsedSeconds: elapsed,
    queueName: agent.queueName,
    caller: agent.caller,
    pauseReason: agent.pauseReason,
    wrapRemainingSeconds: Math.max(0, 10 - elapsed),
  }
}

const EVENT_META: Record<DemoEventType, { label: string; tone: 'warning' | 'primary' | 'success' | 'info' | 'danger' }> = {
  arrived: { label: '来电入队', tone: 'warning' },
  assigned: { label: '分配坐席', tone: 'primary' },
  answered: { label: '坐席应答', tone: 'success' },
  hungup: { label: '挂断', tone: 'info' },
  abandoned: { label: '放弃', tone: 'danger' },
}

function elapsedOf(enqueuedAt: number): number {
  return Math.max(0, state.value.tick - enqueuedAt)
}
</script>

<template>
  <div class="page">
    <PageHeader title="监控视觉改造 Demo" description="运营总览 + 监控大屏样板 · Mock 模拟数据，不接真实接口">
      <template #actions>
        <el-tag type="warning" effect="plain">Mock 数据</el-tag>
        <el-button :icon="paused ? VideoPlay : VideoPause" @click="paused = !paused">
          {{ paused ? '继续模拟' : '暂停模拟' }}
        </el-button>
        <el-button type="danger" plain :icon="WarningFilled" @click="handleBurst">注入突发等待</el-button>
        <el-button :icon="RefreshRight" @click="handleReset">重置</el-button>
      </template>
    </PageHeader>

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
        :value="state.waiting.length"
        unit="路"
        :tone="alertText ? 'danger' : 'warning'"
        :alert="Boolean(alertText)"
        :delta-value="waitingDelta"
        delta-good-when="down"
        :metrics="[
          { label: '最长等待', value: formatDuration(longestWaiting) },
          ...queueRows.filter((q) => q.waiting > 0).slice(0, 2).map((q) => ({ label: q.name, value: q.waiting, tone: 'warning' as const })),
        ]"
      >
        <template #icon><el-icon><Clock /></el-icon></template>
      </KpiCard>
      <KpiCard
        label="活跃通话"
        :value="summary.busy"
        unit="路"
        tone="primary"
        :delta-value="activeDelta"
        delta-tone="neutral"
        :spark="trendSpark.active"
        :metrics="[
          { label: '振铃中', value: ringingCount },
          { label: '已桥接', value: bridgedCount },
        ]"
      >
        <template #icon><el-icon><PhoneFilled /></el-icon></template>
      </KpiCard>
      <KpiCard
        label="活跃监听"
        :value="state.monitorsActive"
        unit="个"
        tone="violet"
        sub="监听 / 耳语 / 强插会话"
      >
        <template #icon><el-icon><Microphone /></el-icon></template>
      </KpiCard>
    </div>

    <div class="bento section">
      <el-card shadow="never" class="bento__cell bento__cell--7">
        <template #header>
          <div class="card-header"><span>队列健康</span><span class="muted">分段条 = 坐席状态构成</span></div>
        </template>
        <div class="queue-grid">
          <QueueHealthCard v-for="queue in queueRows" :key="queue.name" :queue="queue" />
        </div>
      </el-card>

      <el-card shadow="never" class="bento__cell bento__cell--5">
        <template #header>
          <div class="card-header"><span>坐席状态分布</span><span class="muted">共 {{ summary.total }} 人</span></div>
        </template>
        <ReportChart :option="donutOption" :height="224" />
      </el-card>
    </div>

    <div class="bento section">
      <el-card shadow="never" class="bento__cell bento__cell--7">
        <template #header>
          <div class="card-header"><span>实时趋势（最近 60 秒）</span><span class="muted">Mock 每秒采样</span></div>
        </template>
        <ReportChart :option="trendOption" :height="240" />
      </el-card>

      <el-card shadow="never" class="bento__cell bento__cell--5">
        <template #header>
          <div class="card-header"><span>坐席瓷砖墙</span><span class="muted">{{ agents.length }} 人</span></div>
        </template>
        <div class="tile-grid">
          <AgentTile
            v-for="agent in agents"
            :key="agent.id"
            :agent="tileData(agent)"
            :flash="Boolean(flashAgents[agent.id])"
          />
        </div>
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
            :key="call.id"
            class="waiting-row"
            :class="{ 'is-flash': flashWaiting[call.id] }"
          >
            <span class="waiting-row__pos num">#{{ index + 1 }}</span>
            <div class="waiting-row__main">
              <div class="waiting-row__caller">
                {{ call.caller }} <span class="muted">→ {{ call.callee }}</span>
                <el-tag size="small" type="warning" effect="plain">{{ call.queueName }}</el-tag>
              </div>
              <WaitProgress
                :elapsed-seconds="elapsedOf(call.enqueuedAt)"
                :max-wait-seconds="call.maxWaitSeconds"
                show-exceeded-label
                class="waiting-row__progress"
              />
            </div>
            <div class="waiting-row__time">
              <span class="num waiting-row__elapsed">{{ formatDuration(elapsedOf(call.enqueuedAt)) }}</span>
              <span class="muted small">上限 {{ formatDuration(call.maxWaitSeconds) }}</span>
            </div>
          </div>
        </TransitionGroup>
        <el-empty v-if="waitingSorted.length === 0" description="当前没有等待中的来电" :image-size="56" />
      </el-card>

      <el-card shadow="never" class="bento__cell bento__cell--5">
        <template #header>
          <div class="card-header"><span>最近事件</span><span class="muted">call.* 实时推送示意</span></div>
        </template>
        <div class="timeline">
          <TransitionGroup name="event-row" tag="div">
            <div
              v-for="event in state.events.slice(0, 10)"
              :key="event.id"
              class="timeline__item"
              :class="{ 'is-hot': hotEventIds.includes(event.id) }"
            >
              <span class="timeline__dot" :class="`tone-${EVENT_META[event.type].tone}`" />
              <div class="timeline__body">
                <div class="timeline__head">
                  <StatusTag :tone="EVENT_META[event.type].tone" :label="EVENT_META[event.type].label" />
                  <span class="muted small num">T+{{ event.at }}s</span>
                </div>
                <div class="timeline__summary">{{ event.summary }}</div>
              </div>
            </div>
          </TransitionGroup>
          <div v-if="state.events.length === 0" class="muted timeline__empty">模拟启动后事件将实时出现</div>
        </div>
      </el-card>
    </div>

    <section class="wallboard-sample section" aria-label="监控大屏样板">
      <div class="wb-sample__head">
        <span class="wb-sample__title">监控大屏样板（节选）</span>
        <span class="wb-sample__hint">远距层级：主指标大数字 + SLA 环</span>
      </div>
      <div class="wb-sample__grid">
        <div class="wb-hero">
          <span class="wb-hero__label">当前等待</span>
          <strong class="wb-hero__value num">{{ state.waiting.length }}</strong>
          <span class="wb-hero__sub">最长 {{ formatDuration(longestWaiting) }}</span>
        </div>
        <div class="wb-hero wb-hero--warn">
          <span class="wb-hero__label">可用坐席</span>
          <strong class="wb-hero__value num">{{ summary.available }}</strong>
          <span class="wb-hero__sub">在线 {{ summary.online }} / {{ summary.total }}</span>
        </div>
        <div class="wb-hero">
          <span class="wb-hero__label">今日人工应答</span>
          <strong class="wb-hero__value num">{{ state.answeredToday }}</strong>
          <span class="wb-hero__sub">进入队列 {{ state.offeredToday }} · 放弃率 {{ abandonPct }}%</span>
        </div>
        <div class="wb-hero wb-hero--ring">
          <div class="wb-ring" :style="`--sla-pct:${slaPct}`" role="img" :aria-label="`今日 SLA ${slaPct}%`">
            <span class="wb-ring__value num">{{ slaPct }}%</span>
          </div>
          <span class="wb-hero__label">今日 SLA</span>
        </div>
      </div>
    </section>
  </div>
</template>

<style scoped>
.section { margin-bottom: var(--oc-space-4); }
.muted { color: var(--oc-text-3); }
.small { font-size: var(--oc-fs-xs); }
.card-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--oc-space-3);
  font-size: var(--oc-fs-base);
  font-weight: 600;
  color: var(--oc-text-1);
}
.card-header .muted { font-weight: 400; font-size: var(--oc-fs-xs); }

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
.tile-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(210px, 1fr));
  gap: var(--oc-space-3);
  max-height: 300px;
  overflow: auto;
  padding-right: 2px;
}

/* 等待列表 */
.waiting-list { display: flex; flex-direction: column; gap: 8px; }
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
  max-height: 360px;
  overflow: auto;
  padding-left: 6px;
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
.tone-warning { background: var(--oc-warning); }
.tone-primary { background: var(--oc-primary); }
.tone-success { background: var(--oc-success); }
.tone-info { background: var(--oc-text-3); }
.tone-danger { background: var(--oc-danger); }
.timeline__body {
  flex: 1;
  min-width: 0;
  padding: 8px 10px;
  border-radius: var(--oc-radius-md);
  background: var(--oc-surface-2);
  border: 1px solid var(--oc-border);
}
.timeline__item.is-hot .timeline__body {
  animation: timeline-hot 1.6s ease-out;
}
@keyframes timeline-hot {
  0% { background: var(--oc-primary-soft); }
  100% { background: var(--oc-surface-2); }
}
.timeline__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 4px;
}
.timeline__summary { font-size: var(--oc-fs-sm); color: var(--oc-text-1); }
.timeline__empty { padding: 20px 0; text-align: center; }
.event-row-enter-active, .event-row-leave-active { transition: all 0.4s ease; }
.event-row-enter-from { opacity: 0; transform: translateY(-8px); }
.event-row-leave-to { opacity: 0; }
@media (prefers-reduced-motion: reduce) {
  .waiting-row-enter-active, .waiting-row-leave-active,
  .event-row-enter-active, .event-row-leave-active,
  .waiting-row-move { transition: none; }
  .timeline__item.is-hot .timeline__body { animation: none; }
}

/* 大屏样板（恒深色，局部覆写深色令牌集，与墙板页同口径） */
.wallboard-sample {
  color-scheme: dark;
  --oc-surface: #11161d;
  --oc-surface-2: #1b2330;
  --oc-border: #26303d;
  --oc-text-1: #e6edf3;
  --oc-text-2: #b8c2cc;
  --oc-text-3: #8b98a8;
  --oc-success: #22c55e;
  --oc-warning-text: #fbbf24;
  padding: 18px 20px;
  border-radius: var(--oc-radius-card);
  background: var(--oc-surface);
  border: 1px solid var(--oc-border);
  color: var(--oc-text-1);
}
.wb-sample__head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 14px;
}
.wb-sample__title { font-size: var(--oc-fs-lg); font-weight: 650; letter-spacing: 1px; }
.wb-sample__hint { font-size: var(--oc-fs-xs); color: var(--oc-text-3); }
.wb-sample__grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(180px, 1fr));
  gap: var(--oc-space-4);
  align-items: stretch;
}
.wb-hero {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 14px;
  border-radius: var(--oc-radius-md);
  background: var(--oc-surface-2);
  border: 1px solid var(--oc-border);
}
.wb-hero__label { font-size: var(--oc-fs-sm); color: var(--oc-text-3); }
.wb-hero__value {
  font-size: clamp(34px, 4vw, 52px);
  font-weight: 700;
  line-height: 1.1;
}
.wb-hero--warn .wb-hero__value { color: var(--oc-warning-text); }
.wb-hero__sub { font-size: var(--oc-fs-xs); color: var(--oc-text-2); }
.wb-hero--ring { align-items: center; justify-content: center; text-align: center; }
.wb-ring {
  --sla-pct: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 104px;
  height: 104px;
  border-radius: 50%;
  background: conic-gradient(var(--oc-success) calc(var(--sla-pct) * 1%), var(--oc-border) 0);
  transition: --sla-pct 0.6s ease;
}
.wb-ring__value {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 80px;
  height: 80px;
  border-radius: 50%;
  background: var(--oc-surface-2);
  font-size: var(--oc-fs-xl);
  font-weight: 700;
}
</style>
