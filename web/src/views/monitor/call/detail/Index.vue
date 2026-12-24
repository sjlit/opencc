<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import { ArrowLeft, Microphone, Refresh } from '@element-plus/icons-vue'

import {
  getCall,
  hangupCall,
  holdCallLeg,
  muteCallLeg,
  unholdCallLeg,
  unmuteCallLeg,
} from '@/apis/calls'
import { listMonitors, stopMonitor } from '@/apis/monitors'
import type { CallInfo, LegInfo, MonitorState } from '@/apis/types'
import MonitorCreateDialog from '@/components/MonitorCreateDialog.vue'
import { useNow } from '@/composables/useNow'
import { REALTIME_CHANNELS } from '@/realtime/channels'
import { matchNewCallEvents } from '@/realtime/reducers'
import { useRealtimeStore } from '@/stores/realtime'
import { useAuthStore } from '@/stores/auth'
import { describeError } from '@/utils/errors'
import { formatDateTime } from '@/utils/format'
import {
  callEndReasonLabel,
  callStateLabel,
  callStateTagType,
  directionLabel,
  legRoleLabel,
  legStateLabel,
  legStateTagType,
  monitorModeLabel,
  monitorStateLabel,
  monitorStateTagType,
  whisperSideLabel,
} from '@/utils/telephony'

import TransferDialog from '../components/TransferDialog.vue'

const route = useRoute()
const router = useRouter()
const realtime = useRealtimeStore()
const auth = useAuthStore()
const now = useNow(1000)

const node = computed(() => String(route.params.node ?? ''))
const callId = computed(() => String(route.params.callId ?? ''))

const call = ref<CallInfo | null>(null)
const monitors = ref<MonitorState[]>([])
const loading = ref(false)
const errorMessage = ref('')
const actionLoading = ref<Record<string, boolean>>({})
const transferVisible = ref(false)
const transferSource = ref<LegInfo | null>(null)
const monitorVisible = ref(false)

let requestSeq = 0
let refreshTimer: ReturnType<typeof setTimeout> | null = null
let seenEventIds = new Set(realtime.callEvents.map((entry) => entry.id))
let callGoneFromLive = false

const legs = computed(() => call.value?.legs ?? [])

const activeMonitorStates = new Set(['starting', 'originating', 'active', 'ending'])

const activeCall = computed(
  () =>
    Boolean(call.value) &&
    call.value?.state !== 'ended' &&
    (call.value?.active_leg_count ?? 0) > 0,
)

const canMonitor = computed(
  () =>
    activeCall.value &&
    call.value?.state === 'bridged' &&
    (auth.canAction('monitor.listen') ||
      auth.canAction('monitor.whisper') ||
      auth.canAction('monitor.barge')),
)

function canLegAction(action: 'hold' | 'unhold' | 'mute' | 'unmute'): boolean {
  return auth.canAction(`monitor.call.${action}`)
}

function canLegHold(leg: LegInfo): boolean {
  return canLegAction(leg.held ? 'unhold' : 'hold')
}

function canLegMute(leg: LegInfo): boolean {
  return canLegAction(leg.muted ? 'unmute' : 'mute')
}

function isActionLoading(key: string): boolean {
  return Boolean(actionLoading.value[key])
}

function shortId(id?: string): string {
  if (!id) return '-'
  return id.length > 14 ? `${id.slice(0, 8)}…${id.slice(-4)}` : id
}

function legUser(leg: { device_number?: string; username?: string; user_id?: number }): string {
  const parts: string[] = []
  if (leg.device_number) parts.push(leg.device_number)
  if (leg.username) parts.push(leg.username)
  else if (leg.user_id) parts.push(`#${leg.user_id}`)
  return parts.length > 0 ? parts.join(' / ') : '-'
}

async function refreshAll(silent = false): Promise<void> {
  const seq = ++requestSeq
  if (!silent) loading.value = true
  try {
    const [callResult, monitorsResult] = await Promise.allSettled([
      getCall(callId.value, node.value),
      listMonitors(false),
    ])
    if (seq !== requestSeq) return
    if (callResult.status === 'fulfilled') {
      call.value = callResult.value
      if (callResult.value.state === 'ended') {
        callGoneFromLive = true
      } else {
        callGoneFromLive = false
      }
      errorMessage.value = ''
    } else if (callGoneFromLive) {
      // The call has left the live snapshot (normally ended or expired); keep
      // the last rendered snapshot instead of replacing it with an error.
      errorMessage.value = ''
    } else {
      errorMessage.value = describeError(callResult.reason, '加载通话详情失败')
    }
    if (monitorsResult.status === 'fulfilled') {
      monitors.value = monitorsResult.value.monitors.filter(
        (monitor) => monitor.target_call_id === callId.value,
      )
    }
  } finally {
    if (seq === requestSeq) loading.value = false
  }
}

function scheduleRefresh(): void {
  if (refreshTimer) clearTimeout(refreshTimer)
  refreshTimer = setTimeout(() => {
    refreshTimer = null
    void refreshAll(true)
  }, 200)
}

async function runAction(
  key: string,
  action: () => Promise<unknown>,
  successMessage: string,
): Promise<void> {
  if (actionLoading.value[key]) return
  actionLoading.value = { ...actionLoading.value, [key]: true }
  try {
    await action()
    ElMessage.success(successMessage)
    scheduleRefresh()
  } catch (error) {
    ElMessage.error(describeError(error))
  } finally {
    const next = { ...actionLoading.value }
    delete next[key]
    actionLoading.value = next
  }
}

async function handleHangup(): Promise<void> {
  const current = call.value
  if (!current) return
  try {
    await ElMessageBox.confirm(
      `确认挂断 ${current.caller || '-'} → ${current.callee || '-'} 整通电话？`,
      '挂断通话',
      { type: 'warning', confirmButtonText: '确认挂断', cancelButtonText: '取消' },
    )
  } catch {
    return
  }
  await runAction('hangup', () => hangupCall(current.call_id, current.node), '挂断请求已提交')
}

async function stopActiveMonitor(monitor: MonitorState): Promise<void> {
  const key = `stop-monitor:${monitor.id}`
  if (actionLoading.value[key]) return
  actionLoading.value = { ...actionLoading.value, [key]: true }
  try {
    await stopMonitor(monitor.id)
    ElMessage.success('监听停止请求已提交')
    scheduleRefresh()
  } catch (error) {
    ElMessage.error(describeError(error, '停止监听失败'))
  } finally {
    const next = { ...actionLoading.value }
    delete next[key]
    actionLoading.value = next
  }
}

function handleTransferDone(): void {
  scheduleRefresh()
}

function handleMonitorCreated(): void {
  scheduleRefresh()
}

function handleLegToggle(leg: LegInfo, action: 'hold' | 'unhold' | 'mute' | 'unmute'): void {
  const current = call.value
  if (!current) return
  const key = `${action}:${leg.leg_id}`
  const messages: Record<typeof action, string> = {
    hold: '保持请求已提交',
    unhold: '取消保持请求已提交',
    mute: '静音请求已提交',
    unmute: '取消静音请求已提交',
  }
  let task: Promise<unknown>
  switch (action) {
    case 'hold':
      task = holdCallLeg(current.call_id, current.node, leg.leg_id)
      break
    case 'unhold':
      task = unholdCallLeg(current.call_id, current.node, leg.leg_id)
      break
    case 'mute':
      task = muteCallLeg(current.call_id, current.node, leg.leg_id)
      break
    default:
      task = unmuteCallLeg(current.call_id, current.node, leg.leg_id)
  }
  void runAction(key, () => task, messages[action])
}

function openTransfer(leg: LegInfo): void {
  if (!call.value || leg.state === 'ended') return
  transferSource.value = leg
  transferVisible.value = true
}

function backToList(): void {
  void router.push({ name: 'monitor-call' })
}

function handleCallEventChange(): void {
  const result = matchNewCallEvents(realtime.callEvents, seenEventIds, callId.value)
  seenEventIds = result.seenIDs
  if (result.matched) scheduleRefresh()
}

function syncLiveCall(): void {
  if (!realtime.callsInitialized) return
  const live = realtime.callList.find(
    (item) => item.node === node.value && item.call_id === callId.value,
  )
  if (live) {
    callGoneFromLive = false
    call.value = live
    return
  }
  if (!call.value || callGoneFromLive) return
  callGoneFromLive = true
  if (call.value.state !== 'ended') {
    call.value = {
      ...call.value,
      state: 'ended',
      active_leg_count: 0,
      legs: (call.value.legs ?? []).map((leg) =>
        leg.state === 'ended' ? leg : { ...leg, state: 'ended' },
      ),
    }
  }
  // Finalize the snapshot once; the actor may still exist for a short while
  // or may already be gone (in which case the local ended state is retained).
  scheduleRefresh()
}

function syncLiveMonitors(): void {
  if (!realtime.monitorsInitialized) return
  monitors.value = realtime.monitorList.filter(
    (monitor) => monitor.target_call_id === callId.value && activeMonitorStates.has(monitor.state),
  )
}

watch(
  () => realtime.callList,
  () => syncLiveCall(),
)
watch(
  () => realtime.monitorList,
  () => syncLiveMonitors(),
)

function resetForRouteChange(): void {
  requestSeq += 1
  if (refreshTimer) {
    clearTimeout(refreshTimer)
    refreshTimer = null
  }
  call.value = null
  callGoneFromLive = false
  monitors.value = []
  errorMessage.value = ''
  transferVisible.value = false
  transferSource.value = null
  monitorVisible.value = false
  actionLoading.value = {}
  seenEventIds = new Set(realtime.callEvents.map((entry) => entry.id))
  void refreshAll()
  syncLiveCall()
  syncLiveMonitors()
}

watch([node, callId], resetForRouteChange)
watch(() => realtime.callEventSeq, handleCallEventChange)

onMounted(() => {
  realtime.ensureSubscription(REALTIME_CHANNELS.callEvents.id, REALTIME_CHANNELS.callEvents.spec)
  realtime.ensureSubscription(REALTIME_CHANNELS.calls.id, REALTIME_CHANNELS.calls.spec)
  realtime.ensureSubscription(REALTIME_CHANNELS.monitors.id, REALTIME_CHANNELS.monitors.spec)
  void refreshAll()
  syncLiveCall()
  syncLiveMonitors()
})

onBeforeUnmount(() => {
  requestSeq += 1
  realtime.releaseSubscription(REALTIME_CHANNELS.callEvents.id)
  realtime.releaseSubscription(REALTIME_CHANNELS.calls.id)
  realtime.releaseSubscription(REALTIME_CHANNELS.monitors.id)
  if (refreshTimer) {
    clearTimeout(refreshTimer)
    refreshTimer = null
  }
})
</script>

<template>
  <div class="page">
    <div class="page-header">
      <div class="title-row">
        <el-button :icon="ArrowLeft" circle plain aria-label="返回通话列表" @click="backToList" />
        <h2 class="page-title">实时通话详情</h2>
        <el-tag v-if="call" size="small" :type="callStateTagType(call.state)">
          {{ callStateLabel(call.state) }}
        </el-tag>
      </div>
      <el-button :loading="loading" :icon="Refresh" @click="refreshAll()">刷新</el-button>
    </div>

    <el-alert
      v-if="errorMessage"
      :title="errorMessage"
      type="error"
      show-icon
      :closable="false"
      class="section"
    />

    <el-skeleton v-if="loading && !call" :rows="6" animated class="section" />

    <template v-if="call">
      <el-card shadow="never" class="section" v-loading="loading">
        <template #header>
          <div class="card-header">
            <div class="mono-title">{{ call.call_id }}</div>
            <div class="header-actions">
              <el-button
                v-if="auth.canAction('monitor.call.hangup')"
                size="small"
                type="danger"
                plain
                :disabled="!activeCall"
                :loading="isActionLoading('hangup')"
                @click="handleHangup"
              >
                挂断
              </el-button>
              <el-button
                v-if="canMonitor"
                size="small"
                type="warning"
                plain
                :icon="Microphone"
                :disabled="!canMonitor"
                @click="monitorVisible = true"
              >
                监听 / 耳语 / 强插
              </el-button>
            </div>
          </div>
        </template>

        <el-descriptions :column="3" border size="small">
          <el-descriptions-item label="状态">
            <el-tag size="small" :type="callStateTagType(call.state)">
              {{ callStateLabel(call.state) }}
            </el-tag>
          </el-descriptions-item>
          <el-descriptions-item label="方向">{{ directionLabel(call.direction) }}</el-descriptions-item>
          <el-descriptions-item label="节点 / domain">
            {{ call.node || '-' }} / {{ call.domain || '-' }}
          </el-descriptions-item>
          <el-descriptions-item label="主叫">{{ call.caller || '-' }}</el-descriptions-item>
          <el-descriptions-item label="被叫">{{ call.callee || '-' }}</el-descriptions-item>
          <el-descriptions-item label="Leg（活跃 / 总数）">
            {{ call.active_leg_count }} / {{ call.leg_count }}
          </el-descriptions-item>
          <el-descriptions-item label="开始时间">{{ formatDateTime(call.started_at) }}</el-descriptions-item>
          <el-descriptions-item label="应答时间">{{ formatDateTime(call.answered_at) }}</el-descriptions-item>
          <el-descriptions-item label="挂断时间">{{ formatDateTime(call.hangup_at) }}</el-descriptions-item>
          <el-descriptions-item label="结束原因">
            {{ call.end_reason ? callEndReasonLabel(call.end_reason) : '-' }}
          </el-descriptions-item>
          <el-descriptions-item label="Hangup Cause">{{ call.hangup_cause || '-' }}</el-descriptions-item>
          <el-descriptions-item label="当前时间">{{ formatDateTime(new Date(now).toISOString()) }}</el-descriptions-item>
        </el-descriptions>
      </el-card>

      <el-card v-if="monitors.length > 0" shadow="never" class="section">
        <template #header>
          <div class="card-header">
            <span>本通话的监听会话</span>
            <el-button link type="primary" @click="router.push({ name: 'monitor-agent' })">
              前往通话监听
            </el-button>
          </div>
        </template>
        <el-table border :data="monitors" size="small" empty-text="暂无监听会话">
          <el-table-column label="状态" width="110">
            <template #default="{ row }">
              <el-tag size="small" :type="monitorStateTagType(row.state)">
                {{ monitorStateLabel(row.state) }}
              </el-tag>
            </template>
          </el-table-column>
          <el-table-column label="模式" min-width="160">
            <template #default="{ row }">
              {{ monitorModeLabel(row.mode) }}
              <span v-if="row.mode === 'whisper'" class="muted">
                （{{ whisperSideLabel(row.whisper_side) }}）
              </span>
            </template>
          </el-table-column>
          <el-table-column label="班长分机" width="120">
            <template #default="{ row }">{{ row.supervisor_device_number || '-' }}</template>
          </el-table-column>
          <el-table-column label="请求时间" width="165">
            <template #default="{ row }">{{ formatDateTime(row.requested_at) }}</template>
          </el-table-column>
          <el-table-column label="接听时间" width="165">
            <template #default="{ row }">{{ formatDateTime(row.answered_at) }}</template>
          </el-table-column>
          <el-table-column label="操作" width="100">
            <template #default="{ row }">
              <el-button
                v-if="activeMonitorStates.has(row.state) && auth.canAction('monitor.stop')"
                link
                type="danger"
                :loading="isActionLoading(`stop-monitor:${row.id}`)"
                @click="stopActiveMonitor(row)"
              >
                停止
              </el-button>
              <span v-else class="muted">{{ row.end_reason || '-' }}</span>
            </template>
          </el-table-column>
        </el-table>
      </el-card>

      <el-card shadow="never" class="section">
        <template #header>
          <span>Leg 明细（{{ legs.length }}）</span>
        </template>
        <el-table border :data="legs" size="small" empty-text="暂无 Leg">
          <el-table-column label="角色" min-width="130">
            <template #default="{ row }">
              <div class="tag-row">
                <el-tag v-if="row.primary" size="small" type="primary">Primary</el-tag>
                <span>{{ legRoleLabel(row.leg_role) }}</span>
              </div>
            </template>
          </el-table-column>
          <el-table-column label="状态" width="95">
            <template #default="{ row }">
              <el-tag size="small" :type="legStateTagType(row.state)">
                {{ legStateLabel(row.state) }}
              </el-tag>
            </template>
          </el-table-column>
          <el-table-column label="Leg ID" min-width="150">
            <template #default="{ row }">
              <el-tooltip :content="row.leg_id" placement="top">
                <span class="mono">{{ shortId(row.leg_id) }}</span>
              </el-tooltip>
            </template>
          </el-table-column>
          <el-table-column label="桥接对端" min-width="150">
            <template #default="{ row }">
              <el-tooltip v-if="row.bridged_to_leg_id" :content="row.bridged_to_leg_id" placement="top">
                <span class="mono">{{ shortId(row.bridged_to_leg_id) }}</span>
              </el-tooltip>
              <span v-else class="muted">-</span>
            </template>
          </el-table-column>
          <el-table-column label="分机 / 用户" min-width="140">
            <template #default="{ row }">{{ legUser(row) }}</template>
          </el-table-column>
          <el-table-column label="队列 / 录音" min-width="150">
            <template #default="{ row }">
              <div v-if="row.queue_name">
                <el-tag size="small" type="warning">{{ row.queue_name }}</el-tag>
              </div>
              <div v-if="row.recording_id" class="muted small mono">
                录音 {{ shortId(row.recording_id) }}
              </div>
              <span v-if="!row.queue_name && !row.recording_id" class="muted">-</span>
            </template>
          </el-table-column>
          <el-table-column label="保持 / 静音" width="130">
            <template #default="{ row }">
              <div class="tag-row">
                <el-tag v-if="row.held" size="small" type="warning">保持中</el-tag>
                <el-tag v-if="row.muted" size="small" type="info">静音中</el-tag>
                <span v-if="!row.held && !row.muted" class="muted">-</span>
              </div>
            </template>
          </el-table-column>
          <el-table-column label="开始" width="155">
            <template #default="{ row }">{{ formatDateTime(row.started_at) }}</template>
          </el-table-column>
          <el-table-column label="应答" width="155">
            <template #default="{ row }">{{ formatDateTime(row.answered_at) }}</template>
          </el-table-column>
          <el-table-column label="桥接" width="155">
            <template #default="{ row }">{{ formatDateTime(row.bridged_at) }}</template>
          </el-table-column>
          <el-table-column label="挂断" width="155">
            <template #default="{ row }">{{ formatDateTime(row.hangup_at) }}</template>
          </el-table-column>
          <el-table-column label="Hangup Cause" min-width="140">
            <template #default="{ row }">
              {{ row.hangup_cause || '-' }}
              <span v-if="row.force_closed" class="muted">（强制结束）</span>
            </template>
          </el-table-column>
          <el-table-column label="操作" min-width="220" fixed="right">
            <template #default="{ row }">
              <div class="leg-actions">
                <el-button
                  v-if="canLegHold(row)"
                  link
                  type="primary"
                  size="small"
                  :disabled="row.state === 'ended'"
                  :loading="isActionLoading('hold:' + row.leg_id) || isActionLoading('unhold:' + row.leg_id)"
                  @click="handleLegToggle(row, row.held ? 'unhold' : 'hold')"
                >
                  {{ row.held ? '取消保持' : '保持' }}
                </el-button>
                <el-button
                  v-if="canLegMute(row)"
                  link
                  type="primary"
                  size="small"
                  :disabled="row.state === 'ended'"
                  :loading="isActionLoading('mute:' + row.leg_id) || isActionLoading('unmute:' + row.leg_id)"
                  @click="handleLegToggle(row, row.muted ? 'unmute' : 'mute')"
                >
                  {{ row.muted ? '取消静音' : '静音' }}
                </el-button>
                <el-button
                  v-if="auth.canAction('monitor.call.transfer')"
                  link
                  type="primary"
                  size="small"
                  :disabled="row.state === 'ended'"
                  @click="openTransfer(row)"
                >
                  转接
                </el-button>
              </div>
            </template>
          </el-table-column>
        </el-table>
      </el-card>
    </template>

    <TransferDialog v-model="transferVisible" :call="call" :source-leg="transferSource" @done="handleTransferDone" />
    <MonitorCreateDialog
      v-model="monitorVisible"
      :target-call-id="callId"
      :node="node"
      title="监听 / 耳语 / 强插"
      @created="handleMonitorCreated"
    />
  </div>
</template>

<style scoped>
.section {
  margin-bottom: 16px;
}

.leg-actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}

.title-row {
  display: flex;
  align-items: center;
  gap: 10px;
}

.card-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}

.header-actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}

.header-actions :deep(.el-button + .el-button) {
  margin-left: 0;
}

.mono-title {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 13px;
  word-break: break-all;
}

.mono {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 12px;
}

.muted {
  color: var(--oc-text-3);
  font-size: 12px;
}

.small {
  font-size: 12px;
}

.tag-row {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}
</style>
