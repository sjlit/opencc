import { computed, ref } from 'vue'
import { defineStore } from 'pinia'

import { issueEventTicket } from '@/apis/events'
import type { AgentState, CallInfo, MonitorState, QueueWaitingCall } from '@/apis/types'
import { EventSocketClient, buildEventWsUrl } from '@/realtime/client'
import { SELF_AGENT_CHANNEL_ID } from '@/realtime/channels'
import {
  appendCallEvent,
  applyDelta,
  emptyCollection,
  snapshotCollection,
  type CallEventEntry,
  type StateCollection,
} from '@/realtime/reducers'
import type {
  ConnectionStatus,
  EventFrame,
  ServerFrame,
  SubscribeFrame,
  SubscribeSpec,
} from '@/realtime/protocol'

interface SubscriptionEntry {
  spec: SubscribeSpec
  count: number
}

const agentKey = (item: AgentState): string =>
  typeof item.user_id === 'number' && item.user_id > 0 ? String(item.user_id) : ''

const waitingKey = (item: QueueWaitingCall): string =>
  typeof item.call_id === 'string' ? item.call_id : ''

const callKeyOf = (item: CallInfo): string =>
  typeof item.call_id === 'string' && item.call_id
    ? `${typeof item.node === 'string' ? item.node : ''}:${item.call_id}`
    : ''

const monitorKeyOf = (item: MonitorState): string =>
  typeof item.id === 'string' ? item.id : ''

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

// Agent-state frames of the workspace's self-scoped subscription are routed to
// their own collection so they never replace the domain-wide agent list.
function isSelfAgentFrame(frame: { id: string; type: string }): boolean {
  return frame.id === SELF_AGENT_CHANNEL_ID && frame.type === 'device.state.changed'
}

export const useRealtimeStore = defineStore('realtime', () => {
  const status = ref<ConnectionStatus>('idle')
  const lastMessageAt = ref('')
  const lastError = ref('')
  const errorSeq = ref(0)

  const agentState = ref<StateCollection<AgentState>>(emptyCollection())
  // The agent workspace subscribes to its own state with a self-scoped filter.
  // That snapshot only contains one agent, so it gets its own collection: it
  // must never replace the domain-wide one the supervisor pages render from.
  const selfAgentState = ref<StateCollection<AgentState>>(emptyCollection())
  const waitingState = ref<StateCollection<QueueWaitingCall>>(emptyCollection())
  const callState = ref<StateCollection<CallInfo>>(emptyCollection())
  const monitorState = ref<StateCollection<MonitorState>>(emptyCollection())
  const callEvents = ref<CallEventEntry[]>([])
  const callEventSeq = ref(0)

  const agentList = computed(() =>
    Object.values(agentState.value.items).sort((a, b) => a.user_id - b.user_id),
  )
  const waitingList = computed(() =>
    Object.values(waitingState.value.items).sort((a, b) => {
      const diff = Date.parse(a.enqueued_at) - Date.parse(b.enqueued_at)
      return diff !== 0 ? diff : a.call_id.localeCompare(b.call_id)
    }),
  )
  const callList = computed(() =>
    Object.values(callState.value.items).sort((a, b) => {
      const diff = Date.parse(a.started_at) - Date.parse(b.started_at)
      return diff !== 0 ? diff : callKeyOf(a).localeCompare(callKeyOf(b))
    }),
  )
  const monitorList = computed(() =>
    Object.values(monitorState.value.items).sort((a, b) => {
      const diff = Date.parse(b.requested_at) - Date.parse(a.requested_at)
      return diff !== 0 ? diff : a.id.localeCompare(b.id)
    }),
  )
  const agentsInitialized = computed(() => agentState.value.initialized)
  const selfAgent = computed(() => {
    const items = Object.values(selfAgentState.value.items)
    return items.length > 0 ? items[0] : null
  })
  const selfAgentInitialized = computed(() => selfAgentState.value.initialized)
  const waitingInitialized = computed(() => waitingState.value.initialized)
  const callsInitialized = computed(() => callState.value.initialized)
  const monitorsInitialized = computed(() => monitorState.value.initialized)
  const connected = computed(() => status.value === 'connected')

  const subscriptions = new Map<string, SubscriptionEntry>()
  let client: EventSocketClient | null = null
  let listenersAttached = false

  function handleOnline(): void {
    client?.reconnectNow()
  }

  function handleVisibility(): void {
    if (typeof document !== 'undefined' && document.visibilityState === 'visible') {
      client?.reconnectNow()
    }
  }

  function removeBrowserListeners(): void {
    if (!listenersAttached) return
    window.removeEventListener('online', handleOnline)
    document.removeEventListener('visibilitychange', handleVisibility)
    listenersAttached = false
  }

  function attachBrowserListeners(): void {
    if (listenersAttached || typeof window === 'undefined') return
    window.addEventListener('online', handleOnline)
    document.addEventListener('visibilitychange', handleVisibility)
    listenersAttached = true
  }

  function sendSubscribe(id: string, spec: SubscribeSpec): void {
    if (!client || status.value !== 'connected') return
    const frame: SubscribeFrame = { op: 'subscribe', id, types: spec.types }
    if (spec.filter && Object.keys(spec.filter).length > 0) frame.filter = spec.filter
    if (spec.intervalMs && spec.intervalMs > 0) frame.interval_ms = spec.intervalMs
    client.send(frame)
  }

  function wantsCallEvents(): boolean {
    for (const entry of subscriptions.values()) {
      if (
        entry.spec.types.some(
          (type) => type === 'call.*' || type === 'call' || type.startsWith('call.'),
        )
      ) {
        return true
      }
    }
    return false
  }

  function handleCallEvent(frame: EventFrame): void {
    if (!wantsCallEvents()) return
    const data = isRecord(frame.data) ? frame.data : {}
    const callId = typeof data.call_id === 'string' ? data.call_id : ''
    const ts = frame.ts ?? new Date().toISOString()
    const id =
      frame.id ||
      `${frame.type}:${callId}:${ts}:${callEvents.value.length}:${Date.now()}`
    const next = appendCallEvent(callEvents.value, {
      id,
      type: frame.type,
      ts,
      data: frame.data,
    })
    if (next !== callEvents.value) {
      callEvents.value = next
      callEventSeq.value += 1
    }
  }

  function resetCollections(): void {
    agentState.value = emptyCollection()
    selfAgentState.value = emptyCollection()
    waitingState.value = emptyCollection()
    callState.value = emptyCollection()
    monitorState.value = emptyCollection()
    callEvents.value = []
    callEventSeq.value = 0
  }

  function handleStatus(next: ConnectionStatus): void {
    const previous = status.value
    status.value = next
    // A new connection or a reconnect invalidates all previous snapshots.
    // Views must fall back until each subscription receives its new snapshot.
    if (next !== 'connected' || previous !== 'connected') {
      resetCollections()
    }
  }

  function handleFrame(frame: ServerFrame): void {
    switch (frame.op) {
      case 'ack':
      case 'unsubscribed':
        return
      case 'error':
        lastError.value = frame.message || frame.code
        errorSeq.value += 1
        return
      case 'unknown':
        return
      case 'snapshot': {
        if (!subscriptions.has(frame.id)) return
        if (isSelfAgentFrame(frame)) {
          selfAgentState.value = snapshotCollection<AgentState>(frame, agentKey)
        } else if (frame.type === 'device.state.changed') {
          agentState.value = snapshotCollection<AgentState>(frame, agentKey)
        } else if (frame.type === 'queue.waiting.changed') {
          waitingState.value = snapshotCollection<QueueWaitingCall>(frame, waitingKey)
        } else if (frame.type === 'call.state.changed') {
          callState.value = snapshotCollection<CallInfo>(frame, callKeyOf)
        } else if (frame.type === 'monitor.state.changed') {
          monitorState.value = snapshotCollection<MonitorState>(frame, monitorKeyOf)
        }
        lastMessageAt.value = frame.ts ?? new Date().toISOString()
        return
      }
      case 'delta': {
        if (!subscriptions.has(frame.id)) return
        if (isSelfAgentFrame(frame)) {
          selfAgentState.value = applyDelta<AgentState>(selfAgentState.value, frame, agentKey)
        } else if (frame.type === 'device.state.changed') {
          agentState.value = applyDelta<AgentState>(agentState.value, frame, agentKey)
        } else if (frame.type === 'queue.waiting.changed') {
          waitingState.value = applyDelta<QueueWaitingCall>(waitingState.value, frame, waitingKey)
        } else if (frame.type === 'call.state.changed') {
          callState.value = applyDelta<CallInfo>(callState.value, frame, callKeyOf)
        } else if (frame.type === 'monitor.state.changed') {
          monitorState.value = applyDelta<MonitorState>(monitorState.value, frame, monitorKeyOf)
        }
        lastMessageAt.value = frame.ts ?? new Date().toISOString()
        return
      }
      case 'event': {
        if (frame.type.startsWith('call.')) {
          handleCallEvent(frame)
          lastMessageAt.value = frame.ts ?? new Date().toISOString()
        }
        return
      }
      default:
        return
    }
  }

  function ensureClient(): EventSocketClient {
    if (client) return client
    client = new EventSocketClient({
      fetchTicket: async () => (await issueEventTicket()).ticket,
      buildUrl: (ticket) => buildEventWsUrl(ticket),
      onStatus: handleStatus,
      onOpen: () => {
        for (const [id, entry] of subscriptions) {
          sendSubscribe(id, entry.spec)
        }
      },
      onFrame: handleFrame,
    })
    return client
  }

  function start(): void {
    attachBrowserListeners()
    ensureClient().start()
  }

  function stop(): void {
    removeBrowserListeners()
    subscriptions.clear()
    const current = client
    client = null
    current?.stop()
    status.value = 'idle'
    lastMessageAt.value = ''
    lastError.value = ''
    errorSeq.value = 0
    resetCollections()
  }

  function ensureSubscription(id: string, spec: SubscribeSpec): void {
    const existing = subscriptions.get(id)
    if (existing) {
      existing.count += 1
      return
    }
    subscriptions.set(id, { spec, count: 1 })
    sendSubscribe(id, spec)
  }

  function releaseSubscription(id: string): void {
    const entry = subscriptions.get(id)
    if (!entry) return
    entry.count -= 1
    if (entry.count > 0) return
    subscriptions.delete(id)
    if (client && status.value === 'connected') {
      client.send({ op: 'unsubscribe', id })
    }
  }

  return {
    status,
    connected,
    lastMessageAt,
    lastError,
    errorSeq,
    agentList,
    agentsInitialized,
    selfAgent,
    selfAgentInitialized,
    waitingList,
    waitingInitialized,
    callList,
    callsInitialized,
    monitorList,
    monitorsInitialized,
    callEvents,
    callEventSeq,
    start,
    stop,
    ensureSubscription,
    releaseSubscription,
  }
})
