<script setup lang="ts">
defineOptions({ name: 'monitor-agent' })
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import { CircleCheck, Clock, Connection, Refresh, User, View } from '@element-plus/icons-vue'

import { listAgents, logoutAgent, resumeAgent } from '@/apis/agents'
import { listDeviceOptions, listQueueOptions } from '@/apis/options'
import type { AgentState, DeviceOptionItem, QueueOptionItem } from '@/apis/types'
import AgentTile from '@/components/AgentTile.vue'
import KpiCard from '@/components/KpiCard.vue'
import MonitorCreateDialog from '@/components/MonitorCreateDialog.vue'
import { useMetricTrend } from '@/composables/useMetricTrend'
import { toAgentTileData } from '@/utils/agentTileData'
import TablePagination from '@/components/TablePagination.vue'
import RowActionButton from '@/components/RowActionButton.vue'
import StatusTag from '@/components/StatusTag.vue'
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
  secondsUntil,
} from '@/utils/format'
import {
  acdStateLabel,
  acdStateTone,
  agentIsBusy,
  agentIsReady,
  legRoleLabel,
} from '@/utils/telephony'


function agentTone(agent: AgentState) {
  if (agentIsBusy(agent)) return 'busy' as const
  return acdStateTone(agent.acd_state)
}

import MonitorsPanel from './components/MonitorsPanel.vue'
import AgentLoginDialog from './components/AgentLoginDialog.vue'
import AgentPauseDialog from './components/AgentPauseDialog.vue'

const router = useRouter()
const realtime = useRealtimeStore()
const auth = useAuthStore()
const now = useNow(1000)

const loading = ref(false)
const metaError = ref('')
const restAgents = ref<AgentState[]>([])
const queues = ref<QueueOptionItem[]>([])
const devices = ref<DeviceOptionItem[]>([])

const keyword = ref('')
const stateFilter = ref('all')
const queueFilter = ref('all')
const registrationFilter = ref('all')

const loginDialogVisible = ref(false)
const pauseDialogVisible = ref(false)
const selectedAgent = ref<AgentState | null>(null)

const detailVisible = ref(false)
const detailUserId = ref<number | null>(null)

const monitorDialogVisible = ref(false)
const monitorTarget = ref<{ callId: string; node: string } | null>(null)

const loadingActions = ref<Record<string, boolean>>({})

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

const liveAgents = computed(() => realtime.agentsInitialized && realtime.connected)

const agents = computed<AgentState[]>(() => {
  const source = liveAgents.value ? realtime.agentList : restAgents.value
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
  for (const agent of agents.value) {
    if (agent.acd_state !== 'logged_out') online += 1
    if (agentIsReady(agent, now.value)) available += 1
    if (agent.acd_state === 'paused') paused += 1
    if (agent.acd_state === 'wrap_up') wrapUp += 1
  }
  return { total: agents.value.length, online, available, paused, wrapUp }
})

const viewMode = ref<'table' | 'tiles'>('table')

const trendPoints = useMetricTrend(
  () => ({
    waiting: 0,
    activeCalls: agents.value.filter((agent) => agentIsBusy(agent)).length,
    available: summary.value.available,
  }),
  now,
)
const availableSpark = computed(() => trendPoints.value.map((point) => point.available))
const availableDelta = computed(() => {
  const values = availableSpark.value
  return values.length > 1 ? values[values.length - 1] - values[0] : undefined
})
const busyCount = computed(() => agents.value.filter((agent) => agentIsBusy(agent)).length)

const filteredAgents = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  return agents.value.filter((agent) => {
    if (stateFilter.value !== 'all' && agent.acd_state !== stateFilter.value) return false
    if (queueFilter.value !== 'all' && !(agent.queues ?? []).includes(queueFilter.value)) {
      return false
    }
    if (registrationFilter.value === 'registered' && !agent.registered) return false
    if (registrationFilter.value === 'unregistered' && agent.registered) return false
    if (kw) {
      const haystack = [
        agent.username,
        agent.display_name,
        agent.current_device_number,
        String(agent.user_id),
        ...(agent.queues ?? []),
      ]
        .filter(Boolean)
        .join(' ')
        .toLowerCase()
      if (!haystack.includes(kw)) return false
    }
    return true
  })
})

const clientPage = ref(1)
const clientPageSize = ref(20)
const pagedAgents = computed(() => {
  const start = (clientPage.value - 1) * clientPageSize.value
  return filteredAgents.value.slice(start, start + clientPageSize.value)
})

watch([keyword, stateFilter, queueFilter, registrationFilter], () => {
  clientPage.value = 1
})

function setClientPage(next: number): void {
  clientPage.value = next
}

function setClientPageSize(size: number): void {
  clientPageSize.value = size
  clientPage.value = 1
}

const detailAgent = computed(
  () => agents.value.find((agent) => agent.user_id === detailUserId.value) ?? null,
)

function agentName(agent: AgentState): string {
  return agent.display_name || agent.username || `用户 ${agent.user_id}`
}

function isActionLoading(key: string): boolean {
  return Boolean(loadingActions.value[key])
}

function wrapUpRemaining(agent: AgentState): number {
  if (agent.acd_state !== 'wrap_up' || !agent.wrap_up_until) return 0
  return secondsUntil(agent.wrap_up_until, now.value)
}

function cooldownRemaining(agent: AgentState): number {
  if (!agent.next_eligible_at) return 0
  return secondsUntil(agent.next_eligible_at, now.value)
}

function resetFilters(): void {
  keyword.value = ''
  stateFilter.value = 'all'
  queueFilter.value = 'all'
  registrationFilter.value = 'all'
}

async function loadRestAgents(): Promise<void> {
  const response = await listAgents()
  restAgents.value = response.agents
}

async function refresh(showLoading = true): Promise<void> {
  if (showLoading) loading.value = true
  metaError.value = ''
  try {
    const results = await Promise.allSettled([
      listQueueOptions({ limit: 200 }).then((items) => {
        queues.value = items
      }),
      listDeviceOptions({ limit: 200 }).then((items) => {
        devices.value = items
      }),
      loadRestAgents(),
    ])
    const failed = results.find(
      (result): result is PromiseRejectedResult => result.status === 'rejected',
    )
    if (failed) metaError.value = describeError(failed.reason, '加载坐席元数据失败')
  } finally {
    if (showLoading) loading.value = false
  }
}

async function runAction(
  key: string,
  action: () => Promise<unknown>,
  successMessage: string,
): Promise<void> {
  if (loadingActions.value[key]) return
  loadingActions.value = { ...loadingActions.value, [key]: true }
  try {
    await action()
    ElMessage.success(successMessage)
    void loadRestAgents().catch(() => undefined)
  } catch (error) {
    ElMessage.error(describeError(error))
  } finally {
    const next = { ...loadingActions.value }
    delete next[key]
    loadingActions.value = next
  }
}

function openLogin(agent: AgentState): void {
  selectedAgent.value = agent
  loginDialogVisible.value = true
}

function openPause(agent: AgentState): void {
  selectedAgent.value = agent
  pauseDialogVisible.value = true
}

async function handleResume(agent: AgentState): Promise<void> {
  await runAction(
    `resume:${agent.user_id}`,
    () => resumeAgent(agent.user_id),
    `坐席 ${agentName(agent)} 已恢复`,
  )
}

async function handleLogout(agent: AgentState): Promise<void> {
  try {
    await ElMessageBox.confirm(`确认让坐席「${agentName(agent)}」登出？`, '坐席登出', {
      type: 'warning',
      confirmButtonText: '确认登出',
      cancelButtonText: '取消',
    })
  } catch {
    return
  }
  await runAction(
    `logout:${agent.user_id}`,
    () => logoutAgent(agent.user_id),
    `坐席 ${agentName(agent)} 已登出`,
  )
}

function openDetail(agent: AgentState): void {
  detailUserId.value = agent.user_id
  detailVisible.value = true
}

function openCall(node?: string, callId?: string): void {
  if (!node || !callId) return
  void router.push({ name: 'monitor-call-detail', params: { node, callId } })
}

function canMonitorAny(): boolean {
  return auth.canAction('monitor.listen') || auth.canAction('monitor.whisper') || auth.canAction('monitor.barge')
}

function openMonitor(agent: AgentState): void {
  const assignment = agent.assignment
  if (!assignment?.call_id || !assignment.connected_at) return
  monitorTarget.value = { callId: assignment.call_id, node: assignment.node ?? '' }
  monitorDialogVisible.value = true
}

function handleActionDone(): void {
  void loadRestAgents().catch(() => undefined)
}

function talkDuration(agent: AgentState): string {
  return formatDuration(agent.stats?.talk_seconds ?? 0)
}

const fallbackPolling = usePolling(() => loadRestAgents(), {
  intervalMs: 5000,
  immediate: false,
  enabled: () => !liveAgents.value,
})
watch(liveAgents, (live) => {
  if (!live) fallbackPolling.refresh()
})

onMounted(() => {
  realtime.ensureSubscription(REALTIME_CHANNELS.agents.id, REALTIME_CHANNELS.agents.spec)
  void refresh()
})

onBeforeUnmount(() => {
  realtime.releaseSubscription(REALTIME_CHANNELS.agents.id)
})
</script>

<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">坐席状态</h2>
      <el-button :loading="loading" :icon="Refresh" @click="refresh()">刷新</el-button>
    </div>

    <el-alert
      v-if="metaError"
      :title="metaError"
      type="warning"
      show-icon
      :closable="false"
      class="section"
    />

    <div class="kpi-grid section">
      <KpiCard
        label="全部坐席"
        :value="summary.total"
        unit="人"
        tone="primary"
        :metrics="[{ label: '未登录', value: summary.total - summary.online }]"
      >
        <template #icon><el-icon><User /></el-icon></template>
      </KpiCard>
      <KpiCard
        label="已登录"
        :value="summary.online"
        unit="人"
        tone="primary"
        :metrics="[
          { label: '暂停', value: summary.paused, tone: 'warning' },
          { label: '话后', value: summary.wrapUp, tone: 'violet' },
        ]"
      >
        <template #icon><el-icon><Connection /></el-icon></template>
      </KpiCard>
      <KpiCard
        label="可用"
        :value="summary.available"
        unit="人"
        tone="success"
        :delta-value="availableDelta"
        delta-good-when="up"
        :metrics="[
          { label: '暂停', value: summary.paused, tone: 'warning' },
          { label: '话后', value: summary.wrapUp, tone: 'violet' },
          { label: '占用', value: busyCount, tone: 'primary' },
        ]"
      >
        <template #icon><el-icon><CircleCheck /></el-icon></template>
      </KpiCard>
      <KpiCard label="暂停 / 话后" :value="`${summary.paused} / ${summary.wrapUp}`" sub="暂停原因与话后冷却中人数" tone="warning">
        <template #icon><el-icon><Clock /></el-icon></template>
      </KpiCard>
    </div>

    <el-card shadow="never">
      <div class="filters">
        <label class="filter-field"><span class="filter-field__label">关键字</span><el-input
          v-model="keyword"
          placeholder="搜索姓名 / 用户名 / 分机 / 用户 ID"
          clearable
          class="filter-input"
        /></label>
        <label class="filter-field"><span class="filter-field__label">状态</span><el-select v-model="stateFilter" placeholder="状态" class="filter-select">
          <el-option label="全部状态" value="all" />
          <el-option label="未登录" value="logged_out" />
          <el-option label="可用" value="available" />
          <el-option label="暂停" value="paused" />
          <el-option label="话后处理" value="wrap_up" />
        </el-select></label>
        <label class="filter-field"><span class="filter-field__label">队列</span><el-select v-model="queueFilter" placeholder="队列" class="filter-select">
          <el-option label="全部队列" value="all" />
          <el-option
            v-for="queue in queues"
            :key="queue.name"
            :label="queue.name"
            :value="queue.name"
          />
        </el-select></label>
        <label class="filter-field"><span class="filter-field__label">注册状态</span><el-select v-model="registrationFilter" placeholder="注册状态" class="filter-select">
          <el-option label="全部注册状态" value="all" />
          <el-option label="已注册" value="registered" />
          <el-option label="未注册" value="unregistered" />
        </el-select></label>
        <el-button @click="resetFilters">重置</el-button>
        <el-segmented
          v-model="viewMode"
          :options="[
            { label: '列表', value: 'table' },
            { label: '瓷砖', value: 'tiles' },
          ]"
          aria-label="坐席视图"
        />
        <span class="muted filter-count">共 {{ filteredAgents.length }} 条</span>
      </div>

      <div v-if="viewMode === 'tiles'" class="tile-grid" v-loading="loading">
        <AgentTile
          v-for="agent in pagedAgents"
          :key="agent.user_id"
          :agent="toAgentTileData(agent, now)"
        />
        <el-empty v-if="pagedAgents.length === 0" description="暂无坐席数据" :image-size="56" />
      </div>
      <el-table v-else border :data="pagedAgents" v-loading="loading" empty-text="暂无坐席数据">
        <el-table-column label="坐席" min-width="170" fixed="left">
          <template #default="{ row }">
            <div class="agent-name">{{ agentName(row) }}</div>
            <div class="muted small">
              #{{ row.user_id }}
              <template v-if="row.username"> · {{ row.username }}</template>
            </div>
          </template>
        </el-table-column>

        <el-table-column label="状态" min-width="150">
          <template #default="{ row }">
            <div class="cell-stack">
              <StatusTag :tone="agentTone(row)" :label="acdStateLabel(row.acd_state)" />
              <span v-if="row.acd_state === 'paused'" class="muted small">
                原因：{{ row.pause_reason || '未填写' }}
              </span>
              <span v-if="row.acd_state === 'wrap_up'" class="muted small">
                剩余 {{ formatDuration(wrapUpRemaining(row)) }}
              </span>
              <span
                v-if="row.acd_state === 'available' && cooldownRemaining(row) > 0"
                class="muted small"
              >
                冷却剩余 {{ formatDuration(cooldownRemaining(row)) }}
              </span>
              <span class="muted small">
                已持续 {{ formatDuration(secondsSince(row.state_since, now)) }}
              </span>
            </div>
          </template>
        </el-table-column>

        <el-table-column label="分机 / 注册" min-width="150">
          <template #default="{ row }">
            <template v-if="row.current_device_number">
              <div class="agent-name">{{ row.current_device_number }}</div>
              <div class="cell-stack">
                <el-tag size="small" :type="row.registered ? 'success' : 'info'">
                  {{ row.registered ? '已注册' : '未注册' }}
                </el-tag>
                <span v-if="row.registrar" class="muted small">
                  {{ row.registrar }}
                </span>
              </div>
            </template>
            <span v-else class="muted">-</span>
          </template>
        </el-table-column>

        <el-table-column label="当前分配" min-width="210">
          <template #default="{ row }">
            <template v-if="row.assignment">
              <div class="cell-row">
                <el-tag size="small" type="warning">{{ row.assignment.queue_name }}</el-tag>
                <el-button
                  link
                  type="primary"
                  size="small"
                  :disabled="!row.assignment.node"
                  @click="openCall(row.assignment.node, row.assignment.call_id)"
                >
                  查看通话
                </el-button>
              </div>
              <div class="muted small">Call {{ row.assignment.call_id }}</div>
              <div class="muted small">
                分配 {{ formatDateTime(row.assignment.offered_at) }}
                <template v-if="row.assignment.answered_at">
                  · 应答 {{ formatDateTime(row.assignment.answered_at) }}
                </template>
              </div>
            </template>
            <span v-else class="muted">-</span>
          </template>
        </el-table-column>

        <el-table-column label="队列" min-width="140">
          <template #default="{ row }">
            <div v-if="row.queues && row.queues.length > 0" class="tag-list">
              <el-tag v-for="queue in row.queues" :key="queue" size="small" type="info">
                {{ queue }}
              </el-tag>
            </div>
            <span v-else class="muted">-</span>
          </template>
        </el-table-column>

        <el-table-column label="统计（接听 / 未接 / 通话）" min-width="190">
          <template #default="{ row }">
            <div>
              {{ row.stats?.answered ?? 0 }} / {{ row.stats?.missed ?? 0 }} /
              {{ talkDuration(row) }}
            </div>
          </template>
        </el-table-column>

        <el-table-column label="操作" width="240" fixed="right">
          <template #default="{ row }">
            <div class="row-actions">
              <el-button
                v-if="row.acd_state === 'logged_out' && auth.canAction('monitor.agent.login')"
                type="primary"
                size="small"
                @click="openLogin(row)"
              >
                登录
              </el-button>
              <el-button
                v-if="row.acd_state === 'available' && auth.canAction('monitor.agent.pause')"
                size="small"
                :disabled="Boolean(row.assignment)"
                @click="openPause(row)"
              >
                暂停
              </el-button>
              <el-button
                v-if="row.acd_state === 'paused' && auth.canAction('monitor.agent.resume')"
                size="small"
                :loading="isActionLoading(`resume:${row.user_id}`)"
                @click="handleResume(row)"
              >
                恢复
              </el-button>
              <el-button
                v-if="row.acd_state !== 'logged_out' && auth.canAction('monitor.agent.logout')"
                size="small"
                :loading="isActionLoading(`logout:${row.user_id}`)"
                :disabled="Boolean(row.assignment)"
                @click="handleLogout(row)"
              >
                登出
              </el-button>
              <el-button
                v-if="row.assignment?.call_id && row.assignment?.connected_at && canMonitorAny()"
                size="small"
                type="warning"
                plain
                @click="openMonitor(row)"
              >
                监听
              </el-button>
              <RowActionButton :icon="View" label="详情" @click="openDetail(row)" />
            </div>
          </template>
        </el-table-column>
      </el-table>
      <TablePagination
        :page="clientPage"
        :page-size="clientPageSize"
        :total="filteredAgents.length"
        @update:page="setClientPage"
        @update:page-size="setClientPageSize"
      />
    </el-card>

    <MonitorsPanel />

    <AgentLoginDialog
      v-model="loginDialogVisible"
      :agent="selectedAgent"
      :devices="devices"
      @done="handleActionDone"
    />
    <AgentPauseDialog v-model="pauseDialogVisible" :agent="selectedAgent" @done="handleActionDone" />

    <MonitorCreateDialog
      v-model="monitorDialogVisible"
      :target-call-id="monitorTarget?.callId ?? ''"
      :node="monitorTarget?.node ?? ''"
      title="监听坐席通话"
    />

    <el-drawer v-model="detailVisible" title="坐席详情" size="480px" destroy-on-close>
      <template v-if="detailAgent">
        <el-descriptions :column="1" border size="small">
          <el-descriptions-item label="坐席">
            {{ agentName(detailAgent) }}（#{{ detailAgent.user_id }}）
          </el-descriptions-item>
          <el-descriptions-item label="账号 / domain">
            {{ detailAgent.username || '-' }} / {{ detailAgent.domain || '-' }}
          </el-descriptions-item>
          <el-descriptions-item label="ACD 状态">
            <StatusTag :tone="agentTone(detailAgent)" :label="acdStateLabel(detailAgent.acd_state)" />
            <span v-if="detailAgent.pause_reason" class="muted">
              （{{ detailAgent.pause_reason }}）
            </span>
          </el-descriptions-item>
          <el-descriptions-item label="当前分机">
            {{ detailAgent.current_device_number || '-' }}
          </el-descriptions-item>
          <el-descriptions-item label="SIP 注册">
            {{ detailAgent.registered ? '已注册' : '未注册' }}
            <template v-if="detailAgent.registrar"> · {{ detailAgent.registrar }}</template>
          </el-descriptions-item>
          <el-descriptions-item label="状态开始">{{ formatDateTime(detailAgent.state_since) }}</el-descriptions-item>
          <el-descriptions-item label="可再次接单">{{ formatDateTime(detailAgent.idle_since) }}</el-descriptions-item>
          <el-descriptions-item label="话后处理截止">{{ formatDateTime(detailAgent.wrap_up_until) }}</el-descriptions-item>
          <el-descriptions-item label="冷却截止">{{ formatDateTime(detailAgent.next_eligible_at) }}</el-descriptions-item>
          <el-descriptions-item label="上次分配">{{ formatDateTime(detailAgent.last_assigned_at) }}</el-descriptions-item>
          <el-descriptions-item label="上次通话结束">{{ formatDateTime(detailAgent.last_call_ended_at) }}</el-descriptions-item>
          <el-descriptions-item label="所属队列">
            <template v-if="detailAgent.queues && detailAgent.queues.length > 0">
              <el-tag
                v-for="queue in detailAgent.queues"
                :key="queue"
                size="small"
                type="info"
                class="detail-tag"
              >
                {{ queue }}
              </el-tag>
            </template>
            <span v-else>-</span>
          </el-descriptions-item>
          <el-descriptions-item label="累计统计">
            接听 {{ detailAgent.stats?.answered ?? 0 }} · 未接
            {{ detailAgent.stats?.missed ?? 0 }} · 通话
            {{ formatDuration(detailAgent.stats?.talk_seconds ?? 0) }}
          </el-descriptions-item>
        </el-descriptions>

        <template v-if="detailAgent.assignment">
          <h4 class="detail-section-title">当前分配</h4>
          <el-descriptions :column="1" border size="small">
            <el-descriptions-item label="队列">{{ detailAgent.assignment.queue_name }}</el-descriptions-item>
            <el-descriptions-item label="Call ID">{{ detailAgent.assignment.call_id }}</el-descriptions-item>
            <el-descriptions-item label="节点">{{ detailAgent.assignment.node || '-' }}</el-descriptions-item>
            <el-descriptions-item label="角色">{{ legRoleLabel('agent') }}</el-descriptions-item>
            <el-descriptions-item label="分配时间">{{ formatDateTime(detailAgent.assignment.offered_at) }}</el-descriptions-item>
            <el-descriptions-item label="应答时间">{{ formatDateTime(detailAgent.assignment.answered_at) }}</el-descriptions-item>
            <el-descriptions-item label="桥接时间">{{ formatDateTime(detailAgent.assignment.connected_at) }}</el-descriptions-item>
          </el-descriptions>
        </template>
      </template>
    </el-drawer>
  </div>
</template>

<style scoped>
.section {
  margin-bottom: 16px;
}






.filter-count {
  margin-left: auto;
}

.kpi-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(180px, 1fr));
  gap: var(--oc-space-4);
}

.tile-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(240px, 1fr));
  gap: var(--oc-space-3);
}

.muted {
  color: var(--oc-text-3);
  font-size: 12px;
}

.small {
  font-size: 12px;
}

.agent-name {
  font-weight: 500;
  color: var(--oc-text-1);
}

.cell-stack {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 4px;
}

.cell-row {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.tag-list {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
}

.row-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.row-actions :deep(.el-button + .el-button) {
  margin-left: 0;
}

.detail-tag {
  margin-right: 4px;
}

.detail-section-title {
  margin: 20px 0 10px;
  font-size: 14px;
  font-weight: 600;
}
</style>
