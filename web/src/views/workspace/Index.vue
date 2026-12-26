<script setup lang="ts">
defineOptions({ name: 'workspace' })
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { CoffeeCup, Headset, PhoneFilled } from '@element-plus/icons-vue'

import { ApiError } from '@/apis/request'
import type { AgentActionResponse, AgentState, ConsultView, DeviceInfo } from '@/apis/types'
import {
  answerOwnDevice,
  cancelOwnConsult,
  completeOwnConsult,
  getOwnConsult,
  getOwnDevice,
  hangupOwnDevice,
  holdOwnDevice,
  muteOwnDevice,
  ownAgentLogout,
  ownAgentResume,
  ownAgentWrapUpDone,
  rejectOwnDevice,
  sendOwnDTMF,
  unholdOwnDevice,
  unmuteOwnDevice,
} from '@/apis/workbench'
import AgentLoginDialog from '@/components/AgentLoginDialog.vue'
import AgentPauseDialog from '@/components/AgentPauseDialog.vue'
import KpiCard from '@/components/KpiCard.vue'
import PageHeader from '@/components/PageHeader.vue'
import { useNow } from '@/composables/useNow'
import { usePolling } from '@/composables/usePolling'
import {
  notifyIncomingCall,
  requestNotificationPermission,
  startRingtone,
  unlockAudio,
} from '@/composables/useRingtone'
import { SELF_AGENT_CHANNEL_ID, buildSelfAgentChannel } from '@/realtime/channels'
import { useAuthStore } from '@/stores/auth'
import { useRealtimeStore } from '@/stores/realtime'
import { describeError } from '@/utils/errors'
import { formatDuration, secondsUntil } from '@/utils/format'
import CallPanel from './components/CallPanel.vue'
import IncomingCall from './components/IncomingCall.vue'
import StatusBar from './components/StatusBar.vue'
import TransferDialog from './components/TransferDialog.vue'
import WrapUpPanel from './components/WrapUpPanel.vue'
import { deriveWorkbenchView } from './workbenchState'

// Outcomes already filed in this tab, so the "file late" link does not come
// back for a call after a reload.
const FILED_KEY = 'opencc:disposition-filed'

function loadFiledCallIds(): Set<string> {
  try {
    const raw = sessionStorage.getItem(FILED_KEY)
    const parsed = raw ? (JSON.parse(raw) as unknown) : []
    return new Set(Array.isArray(parsed) ? parsed.filter((item): item is string => typeof item === 'string') : [])
  } catch {
    return new Set()
  }
}

const auth = useAuthStore()
const realtime = useRealtimeStore()
const now = useNow(1000)
const userId = computed(() => auth.user?.id ?? 0)

// The self-scoped channel is the fast path for ACD state; everything else
// (hold/mute flags, direct calls, channel outages) comes from the poll.
const live = computed(() => realtime.connected && realtime.selfAgentInitialized)
const restAgent = ref<AgentState | null>(null)
const device = ref<DeviceInfo | null>(null)
const deviceError = ref('')
// The device keeps reporting a call for a moment after its ACD assignment
// ended; it must not reappear as a "direct call" in that window.
const endedCallId = ref('')
let endedCallTimer: ReturnType<typeof setTimeout> | null = null
const busyKey = ref('')
// Hold/mute the agent just asked for. FreeSWITCH applies it asynchronously, so
// the buttons flip at once; the poll confirms it, or after the TTL wins.
const pendingFlags = ref<{
  callId: string
  held?: boolean
  muted?: boolean
  expires: number
} | null>(null)
const FLAG_TTL_MS = 6000

// The call the workspace is showing right now, whichever source reported it.
const callId = computed(
  () => realtime.selfAgent?.assignment?.call_id ?? device.value?.call?.call_id ?? '',
)
const activeFlags = computed(() => {
  const pending = pendingFlags.value
  if (!pending || pending.callId !== callId.value) return undefined
  return now.value <= pending.expires ? pending : undefined
})

const view = computed(() =>
  deriveWorkbenchView({
    live: live.value,
    agent: realtime.selfAgent,
    restAgent: restAgent.value,
    device: device.value,
    userId: userId.value,
    endedCallId: endedCallId.value,
    flags: activeFlags.value,
  }),
)
const phase = computed(() => view.value.phase)
const call = computed(() => view.value.call)
// The richer of the two agent states, for stats, pause reason and the last call.
const agent = computed(() => (live.value ? realtime.selfAgent : restAgent.value) ?? restAgent.value)
const busy = computed(() => busyKey.value !== '')

const notifyState = computed<'granted' | 'ask' | 'unsupported'>(() => {
  if (typeof Notification === 'undefined') return 'unsupported'
  if (Notification.permission === 'granted') return 'granted'
  return Notification.permission === 'default' ? 'ask' : 'unsupported'
})

const consult = ref<ConsultView | null>(null)
let refreshSoonTimer: ReturnType<typeof setTimeout> | null = null

async function loadConsult(): Promise<void> {
  try {
    consult.value = await getOwnConsult()
  } catch {
    // The consult endpoint is optional for non-workbench accounts; a failed
    // poll must never hide the device state.
    consult.value = null
  }
}

function refreshSoon(delay = 1000): void {
  if (refreshSoonTimer !== null) clearTimeout(refreshSoonTimer)
  refreshSoonTimer = setTimeout(() => {
    refreshSoonTimer = null
    polling.refresh()
  }, delay)
}

async function loadDevice(): Promise<void> {
  try {
    const info = await getOwnDevice()
    device.value = info
    deviceError.value = ''
  } catch (error) {
    // Without a device there is nothing to poll; anything else is worth showing.
    device.value = null
    deviceError.value =
      error instanceof ApiError && error.code === 'DEVICE_REQUIRED'
        ? ''
        : describeError(error, '读取分机状态失败')
  } finally {
    await loadConsult()
  }
}

// Always on: it is the fallback while the channel is down, and the only source
// of hold/mute flags and of calls that go straight to the device.
const polling = usePolling(() => loadDevice(), { intervalMs: 5000 })

watch(
  () => realtime.selfAgent?.assignment?.call_id ?? '',
  (current, previous) => {
    if (previous && previous !== current) {
      endedCallId.value = previous
      if (endedCallTimer !== null) clearTimeout(endedCallTimer)
      endedCallTimer = setTimeout(() => {
        endedCallTimer = null
        endedCallId.value = ''
      }, 3000)
    }
    polling.refresh()
  },
)

// ---- Ring tone and desktop notification ----

let stopRing: (() => void) | null = null
const audioReady = ref(false)

watch(phase, (next) => {
  stopRing?.()
  stopRing = null
  if (next !== 'ringing' || !call.value) return
  stopRing = startRingtone()
  const current = call.value
  const who = current.caller || '未知号码'
  notifyIncomingCall('来电', current.queueName ? `${who} · ${current.queueName}` : who)
})

// Browsers only let audio start after a gesture, so any click or key on the
// page unlocks it for the next ring.
function onGesture(): void {
  void unlockAudio().then((ready) => {
    if (ready) audioReady.value = true
  })
}

async function enableNotify(): Promise<void> {
  await requestNotificationPermission()
  if (notifyState.value === 'granted') ElMessage.success('来电通知已开启')
  else if (notifyState.value === 'unsupported') ElMessage.warning('浏览器未允许通知，来电仍会在页面内弹屏响铃')
}

// ---- Actions ----

async function runAction(key: string, action: () => Promise<void>, success?: string): Promise<void> {
  if (busyKey.value) return
  busyKey.value = key
  try {
    await action()
    if (success) ElMessage.success(success)
  } catch (error) {
    ElMessage.error(describeError(error))
  } finally {
    busyKey.value = ''
    // Re-read the device so hold/mute and the end of a call do not wait for the next poll.
    polling.refresh()
  }
}

function applyAgentResponse(response: AgentActionResponse): void {
  restAgent.value = response.agent
}

async function resume(): Promise<void> {
  await runAction(
    'resume',
    async () => applyAgentResponse(await ownAgentResume()),
    '已恢复接单',
  )
}

async function logout(): Promise<void> {
  try {
    await ElMessageBox.confirm('登出后将不再接收队列来电，确认登出？', '坐席登出', {
      type: 'warning',
      confirmButtonText: '确认登出',
      cancelButtonText: '取消',
    })
  } catch {
    return
  }
  await runAction(
    'logout',
    async () => applyAgentResponse(await ownAgentLogout()),
    '已登出',
  )
}

async function finishWrapUp(): Promise<void> {
  await runAction(
    'finish-wrap-up',
    async () => applyAgentResponse(await ownAgentWrapUpDone()),
    '话后处理已完成',
  )
}

function answer(): void {
  void runAction('answer', () => answerOwnDevice())
}

function reject(): void {
  void runAction('reject', () => rejectOwnDevice(), '已拒接，客户将回到队列')
}

function hangup(): void {
  void runAction('hangup', () => hangupOwnDevice())
}

async function completeConsult(): Promise<void> {
  if (busyKey.value) return
  busyKey.value = 'complete-consult'
  try {
    const response = await completeOwnConsult()
    consult.value = response.consult
    ElMessage.success('正在完成转接')
    refreshSoon(1000)
  } catch (error) {
    ElMessage.error(describeError(error, '完成转接失败'))
  } finally {
    busyKey.value = ''
    polling.refresh()
  }
}

async function cancelConsult(): Promise<void> {
  if (busyKey.value) return
  busyKey.value = 'cancel-consult'
  try {
    const response = await cancelOwnConsult()
    consult.value = response.consult
    ElMessage.success('正在取消咨询')
    refreshSoon(1000)
  } catch (error) {
    ElMessage.error(describeError(error, '取消咨询失败'))
  } finally {
    busyKey.value = ''
    polling.refresh()
  }
}

function handleTransferDone(): void {
  polling.refresh()
  refreshSoon(800)
}

function toggleFlag(key: 'held' | 'muted'): void {
  const current = call.value
  if (!current) return
  const expires = Date.now() + FLAG_TTL_MS
  pendingFlags.value =
    key === 'held'
      ? { callId: current.callId, held: !current.held, expires }
      : { callId: current.callId, muted: !current.muted, expires }
  const target = current[key]
  void runAction(key, () => {
    if (key === 'held') return target ? unholdOwnDevice() : holdOwnDevice()
    return target ? unmuteOwnDevice() : muteOwnDevice()
  })
}

function toggleHold(): void {
  toggleFlag('held')
}

function toggleMute(): void {
  toggleFlag('muted')
}

// Keypad keys go out one by one and must not queue behind each other, so they
// bypass the single-action lock the other buttons share.
function sendDTMF(digit: string): void {
  void sendOwnDTMF({ digits: digit }).catch((error) => {
    ElMessage.error(describeError(error, '发送按键失败'))
  })
}

// ---- Dialogs ----

const loginVisible = ref(false)
const pauseVisible = ref(false)
const transferVisible = ref(false)
const backfillOpen = ref(false)

const filedCallIds = ref<Set<string>>(loadFiledCallIds())

function markFiled(callId: string | undefined): void {
  if (!callId) return
  const next = new Set(filedCallIds.value)
  next.add(callId)
  filedCallIds.value = new Set([...next].slice(-50))
  try {
    sessionStorage.setItem(FILED_KEY, JSON.stringify([...filedCallIds.value]))
  } catch {
    // Restricted storage: the link may reappear after a reload, which is harmless.
  }
}

function handleWrapUpSaved(next: AgentState): void {
  restAgent.value = next
  markFiled(next.last_call_id)
  backfillOpen.value = false
  polling.refresh()
}

// ---- Idle view ----

const deviceNumber = computed(() => agent.value?.current_device_number || device.value?.number || '')
const registered = computed(() => Boolean(device.value?.registration?.registered))
const lastCallId = computed(() => agent.value?.last_call_id || '')
const canBackfill = computed(
  () => phase.value === 'idle' && lastCallId.value !== '' && !filedCallIds.value.has(lastCallId.value),
)

const idle = computed(() => {
  switch (phase.value) {
    case 'logged_out':
      return { icon: Headset, title: '未登录坐席', hint: '登录分机后开始接收队列来电' }
    case 'paused':
      return {
        icon: CoffeeCup,
        title: '已暂停接单',
        hint: agent.value?.pause_reason ? `原因：${agent.value.pause_reason}` : '暂停期间不会分配来电',
      }
    default: {
      const cooldown = secondsUntil(agent.value?.next_eligible_at, now.value)
      return {
        icon: PhoneFilled,
        title: '可用，等待来电',
        hint:
          cooldown > 0
            ? `冷却中，${Math.ceil(cooldown)} 秒后可再次接单`
            : '来电时会在页面内弹屏并响铃，请保持控制台开启',
      }
    }
  }
})

const stats = computed(() => ({
  answered: agent.value?.stats?.answered ?? 0,
  missed: agent.value?.stats?.missed ?? 0,
  talkSeconds: agent.value?.stats?.talk_seconds ?? 0,
}))

onMounted(() => {
  const channel = buildSelfAgentChannel(userId.value)
  realtime.ensureSubscription(channel.id, channel.spec)
  window.addEventListener('pointerdown', onGesture, { passive: true })
  window.addEventListener('keydown', onGesture)
})

onBeforeUnmount(() => {
  realtime.releaseSubscription(SELF_AGENT_CHANNEL_ID)
  window.removeEventListener('pointerdown', onGesture)
  window.removeEventListener('keydown', onGesture)
  stopRing?.()
  stopRing = null
  if (endedCallTimer !== null) clearTimeout(endedCallTimer)
  if (refreshSoonTimer !== null) clearTimeout(refreshSoonTimer)
})
</script>

<template>
  <div class="page workspace">
    <PageHeader title="坐席工作台" description="登录后接收队列来电；来电时弹屏、响铃，通话中可保持、静音、转接" />

    <el-alert
      v-if="deviceError"
      :title="deviceError"
      type="warning"
      show-icon
      :closable="false"
      class="section"
    />

    <StatusBar
      :agent="agent"
      :acd-state="view.acdState"
      :device="device"
      :phase="phase"
      :live="live"
      :now="now"
      :busy="busy"
      :notify="notifyState"
      @login="loginVisible = true"
      @logout="logout"
      @pause="pauseVisible = true"
      @resume="resume"
      @finish-wrap-up="finishWrapUp"
      @enable-notify="enableNotify"
    />

    <IncomingCall
      v-if="phase === 'ringing' && call"
      :call="call"
      :now="now"
      :busy="busy"
      @answer="answer"
      @reject="reject"
    />

    <CallPanel
      v-else-if="phase === 'active' && call"
      :call="call"
      :consult="consult"
      :now="now"
      :busy="busy"
      @toggle-hold="toggleHold"
      @toggle-mute="toggleMute"
      @transfer="transferVisible = true"
      @hangup="hangup"
      @dtmf="sendDTMF"
      @complete-consult="completeConsult"
      @cancel-consult="cancelConsult"
    />

    <WrapUpPanel
      v-else-if="phase === 'wrap_up'"
      :agent="agent"
      :now="now"
      :busy="busy"
      @saved="handleWrapUpSaved"
    />
    <WrapUpPanel
      v-else-if="backfillOpen"
      :agent="agent"
      :now="now"
      late
      @saved="handleWrapUpSaved"
      @cancel="backfillOpen = false"
    />

    <el-card v-else shadow="never" class="idle-card">
      <div class="idle-card__body">
        <span class="idle-card__icon" aria-hidden="true">
          <el-icon :size="40"><component :is="idle.icon" /></el-icon>
        </span>
        <div class="idle-card__title">{{ idle.title }}</div>
        <div class="idle-card__hint">{{ idle.hint }}</div>
        <div class="idle-card__actions">
          <el-button
            v-if="phase === 'logged_out'"
            type="primary"
            size="large"
            :icon="Headset"
            :disabled="busy"
            @click="loginVisible = true"
          >登录坐席</el-button>
          <el-button
            v-else-if="phase === 'paused'"
            type="primary"
            size="large"
            :disabled="busy"
            @click="resume"
          >恢复接单</el-button>
          <el-button v-else-if="canBackfill" link type="primary" @click="backfillOpen = true">
            补录上一通小结
          </el-button>
        </div>
        <el-alert
          v-if="phase === 'idle' && deviceNumber && !registered"
          title="分机未注册：话机离线时无法接听来电"
          type="warning"
          show-icon
          :closable="false"
          class="idle-card__alert"
        />
        <div v-else-if="phase !== 'logged_out' && !audioReady" class="idle-card__tip">
          点击页面任意位置即可启用来电铃声
        </div>
      </div>
    </el-card>

    <div v-if="phase !== 'logged_out'" class="stats-grid section">
      <KpiCard label="已接听" :value="stats.answered" unit="通" tone="success" sub="自本次登录起" />
      <KpiCard label="未接" :value="stats.missed" unit="通" tone="warning" sub="含振铃未接与拒接" />
      <KpiCard
        label="累计通话"
        :value="formatDuration(stats.talkSeconds)"
        tone="primary"
        sub="自本次登录起"
      />
    </div>

    <AgentLoginDialog
      v-model="loginVisible"
      self-service
      :agent="agent"
      @done="polling.refresh()"
    />
    <AgentPauseDialog v-model="pauseVisible" self-service :agent="agent" @done="polling.refresh()" />
    <TransferDialog v-model="transferVisible" :call="call" @done="handleTransferDone" />
  </div>
</template>

<style scoped>
.section {
  margin-bottom: var(--oc-space-4);
}

.idle-card__body {
  display: flex;
  flex-direction: column;
  align-items: center;
  padding: var(--oc-space-6) var(--oc-space-4);
  text-align: center;
}

.idle-card__icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 80px;
  height: 80px;
  margin-bottom: var(--oc-space-4);
  border-radius: 50%;
  color: var(--oc-success-text);
  background: var(--oc-success-soft);
}

.idle-card__title {
  font-size: var(--oc-fs-xl);
  font-weight: 600;
  color: var(--oc-text-1);
}

.idle-card__hint {
  margin-top: var(--oc-space-2);
  font-size: var(--oc-fs-sm);
  color: var(--oc-text-3);
}

.idle-card__actions {
  display: flex;
  justify-content: center;
  margin-top: var(--oc-space-4);
  min-height: 32px;
}

.idle-card__alert {
  margin-top: var(--oc-space-4);
  width: 100%;
  max-width: 520px;
}

.idle-card__tip {
  margin-top: var(--oc-space-3);
  font-size: var(--oc-fs-xs);
  color: var(--oc-text-3);
}

.stats-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(180px, 1fr));
  gap: var(--oc-space-4);
}
</style>
