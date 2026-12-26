import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'

const mocks = vi.hoisted(() => ({ clients: [] as Array<Record<string, any>> }))

vi.mock('@/realtime/client', () => {
  class FakeEventSocketClient {
    options: Record<string, any>
    started = false
    stopped = false
    sent: unknown[] = []

    constructor(options: Record<string, any>) {
      this.options = options
      mocks.clients.push(this as unknown as Record<string, any>)
    }

    start(): void {
      this.started = true
    }

    stop(): void {
      this.stopped = true
      this.options.onStatus?.('closed')
    }

    send(frame: unknown): boolean {
      this.sent.push(frame)
      return true
    }

    reconnectNow(): void {}
  }
  return {
    EventSocketClient: FakeEventSocketClient,
    buildEventWsUrl: (ticket: string) => `ws://test/events/ws?ticket=${ticket}`,
  }
})

vi.mock('@/apis/events', () => ({
  issueEventTicket: vi.fn().mockResolvedValue({ ticket: 'ticket', expires_at: '' }),
}))

import { buildSelfAgentChannel } from '@/realtime/channels'
import { useRealtimeStore } from './realtime'

function lastClient(): Record<string, any> {
  const client = mocks.clients.at(-1)
  if (!client) throw new Error('fake client was not created')
  return client
}

function connect(_store: ReturnType<typeof useRealtimeStore>): Record<string, any> {
  const client = lastClient()
  client.options.onStatus?.('connected')
  client.options.onOpen?.()
  return client
}

const agent = (userID: number, state: string) => ({
  user_id: userID,
  domain: 'example.com',
  username: `agent-${userID}`,
  acd_state: state,
  stats: { answered: 0, missed: 0, talk_seconds: 0 },
})

describe('realtime store', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    mocks.clients.length = 0
  })

  it('sends subscriptions on open and applies agent snapshots and deltas', () => {
    const store = useRealtimeStore()
    store.ensureSubscription('agents-live', {
      types: ['device.state.changed'],
      intervalMs: 1000,
    })
    store.start()
    expect(mocks.clients).toHaveLength(1)
    expect(lastClient().started).toBe(true)
    expect(lastClient().sent).toEqual([])

    const client = connect(store)
    expect(store.status).toBe('connected')
    expect(client.sent[0]).toEqual({
      op: 'subscribe',
      id: 'agents-live',
      types: ['device.state.changed'],
      interval_ms: 1000,
    })

    client.options.onFrame({
      op: 'snapshot',
      id: 'agents-live',
      type: 'device.state.changed',
      revision: 5,
      data: [agent(1, 'available')],
    })
    expect(store.agentsInitialized).toBe(true)
    expect(store.agentList).toHaveLength(1)
    expect(store.agentList[0].acd_state).toBe('available')

    // Stale revision is discarded.
    client.options.onFrame({
      op: 'delta',
      id: 'agents-live',
      type: 'device.state.changed',
      revision: 5,
      data: { upsert: [agent(1, 'paused')] },
    })
    expect(store.agentList[0].acd_state).toBe('available')

    client.options.onFrame({
      op: 'delta',
      id: 'agents-live',
      type: 'device.state.changed',
      revision: 6,
      data: { upsert: [agent(2, 'paused')], remove: ['1'] },
    })
    expect(store.agentList.map((item) => item.user_id)).toEqual([2])
    expect(store.agentList[0].acd_state).toBe('paused')

    // Frames for a subscription that is not registered are ignored.
    client.options.onFrame({
      op: 'delta',
      id: 'unknown',
      type: 'device.state.changed',
      revision: 99,
      data: { remove: ['2'] },
    })
    expect(store.agentList).toHaveLength(1)

    store.releaseSubscription('agents-live')
    expect(client.sent).toContainEqual({ op: 'unsubscribe', id: 'agents-live' })
    const sentCount = client.sent.length
    store.releaseSubscription('agents-live')
    expect(client.sent).toHaveLength(sentCount)

    store.stop()
    expect(lastClient().stopped).toBe(true)
    expect(store.status).toBe('idle')
    expect(store.agentList).toEqual([])
  })

  it('resets live collections on disconnect/reconnect until a fresh snapshot arrives', () => {
    const store = useRealtimeStore()
    store.ensureSubscription('agents-live', {
      types: ['device.state.changed'],
      intervalMs: 1000,
    })
    store.start()
    const client = connect(store)
    client.options.onFrame({
      op: 'snapshot',
      id: 'agents-live',
      type: 'device.state.changed',
      revision: 5,
      data: [agent(1, 'available')],
    })
    expect(store.agentsInitialized).toBe(true)
    expect(store.agentList).toHaveLength(1)

    client.options.onStatus?.('reconnecting')
    expect(store.agentsInitialized).toBe(false)
    expect(store.agentList).toEqual([])

    client.options.onStatus?.('connected')
    client.options.onOpen?.()
    expect(store.agentsInitialized).toBe(false)
    expect(store.agentList).toEqual([])

    client.options.onFrame({
      op: 'snapshot',
      id: 'agents-live',
      type: 'device.state.changed',
      revision: 1,
      data: [agent(2, 'paused')],
    })
    expect(store.agentsInitialized).toBe(true)
    expect(store.agentList.map((item) => item.user_id)).toEqual([2])
  })

  it('tracks refcounted subscriptions and resends them on reconnect', () => {
    const store = useRealtimeStore()
    const spec = { types: ['queue.waiting.changed'], filter: { queue_names: ['support'] }, intervalMs: 1000 }
    store.ensureSubscription('waiting-live', spec)
    store.ensureSubscription('waiting-live', spec)
    store.start()
    const client = connect(store)
    expect(client.sent).toHaveLength(1)

    store.releaseSubscription('waiting-live')
    expect(client.sent).toHaveLength(1)
    store.releaseSubscription('waiting-live')
    expect(client.sent).toHaveLength(2)
    expect(client.sent[1]).toEqual({ op: 'unsubscribe', id: 'waiting-live' })

    client.options.onOpen?.()
    expect(client.sent).toHaveLength(2)
  })

  it('applies waiting snapshots/deltas, call events and protocol errors', () => {
    const store = useRealtimeStore()
    store.ensureSubscription('waiting-live', {
      types: ['queue.waiting.changed'],
      intervalMs: 1000,
    })
    store.ensureSubscription('call-events', { types: ['call.*'] })
    store.start()
    const client = connect(store)
    expect(client.sent).toEqual([
      { op: 'subscribe', id: 'waiting-live', types: ['queue.waiting.changed'], interval_ms: 1000 },
      { op: 'subscribe', id: 'call-events', types: ['call.*'] },
    ])

    client.options.onFrame({
      op: 'snapshot',
      id: 'waiting-live',
      type: 'queue.waiting.changed',
      revision: 3,
      data: [
        {
          call_id: 'c1',
          queue_name: 'support',
          caller: '100',
          callee: '9999',
          enqueued_at: '2026-12-21T10:00:00Z',
          max_wait_seconds: 120,
        },
      ],
    })
    expect(store.waitingInitialized).toBe(true)
    expect(store.waitingList.map((item) => item.call_id)).toEqual(['c1'])

    client.options.onFrame({
      op: 'delta',
      id: 'waiting-live',
      type: 'queue.waiting.changed',
      revision: 4,
      data: {
        upsert: [
          {
            call_id: 'c2',
            queue_name: 'support',
            enqueued_at: '2026-12-21T09:59:00Z',
            max_wait_seconds: 120,
          },
        ],
        remove: ['c1'],
      },
    })
    expect(store.waitingList.map((item) => item.call_id)).toEqual(['c2'])

    const event = {
      op: 'event',
      id: 'ev-1',
      type: 'call.answered',
      ts: '2026-12-21T10:00:02Z',
      data: { call_id: 'c1', user_id: 1, device_number: '1001', answered_at: '2026-12-21T10:00:02Z' },
    } as const
    client.options.onFrame(event)
    expect(store.callEvents).toHaveLength(1)
    expect(store.callEventSeq).toBe(1)
    client.options.onFrame(event)
    expect(store.callEvents).toHaveLength(1)
    expect(store.callEventSeq).toBe(1)

    client.options.onFrame({
      op: 'event',
      id: 'ev-2',
      type: 'call.hungup',
      ts: '2026-12-21T10:00:10Z',
      data: { call_id: 'c1', user_id: 1, talk_seconds: 8, answered: true },
    })
    expect(store.callEvents.map((item) => item.id)).toEqual(['ev-2', 'ev-1'])
    expect(store.callEventSeq).toBe(2)

    client.options.onFrame({
      op: 'event',
      id: 'ev-3',
      type: 'device.state.changed',
      data: {},
    })
    expect(store.callEvents).toHaveLength(2)

    client.options.onFrame({ op: 'error', id: 'waiting-live', code: 'INVALID_FILTER', message: 'bad filter' })
    expect(store.lastError).toBe('bad filter')
    expect(store.errorSeq).toBe(1)
    client.options.onFrame({ op: 'error', id: 'x', code: 'LIMIT_EXCEEDED', message: '' })
    expect(store.lastError).toBe('LIMIT_EXCEEDED')
    expect(store.errorSeq).toBe(2)

    store.releaseSubscription('call-events')
    client.options.onFrame({
      op: 'event',
      id: 'ev-4',
      type: 'call.assigned',
      data: { call_id: 'c3' },
    })
    expect(store.callEvents).toHaveLength(2)
    expect(store.callEventSeq).toBe(2)
  })

  it('routes the self-scoped agent channel into its own collection', () => {
    const store = useRealtimeStore()
    const channel = buildSelfAgentChannel(7)
    store.ensureSubscription('agents-live', { types: ['device.state.changed'], intervalMs: 1000 })
    store.ensureSubscription(channel.id, channel.spec)
    store.start()
    const client = connect(store)
    expect(client.sent[1]).toEqual({
      op: 'subscribe',
      id: 'self-agent',
      types: ['device.state.changed', 'call.assigned', 'call.answered', 'call.hungup'],
      filter: { user_ids: [7] },
      interval_ms: 250,
    })

    client.options.onFrame({
      op: 'snapshot',
      id: 'agents-live',
      type: 'device.state.changed',
      revision: 1,
      data: [agent(1, 'available'), agent(7, 'available')],
    })
    client.options.onFrame({
      op: 'snapshot',
      id: 'self-agent',
      type: 'device.state.changed',
      revision: 1,
      data: [agent(7, 'available')],
    })
    expect(store.agentList.map((item) => item.user_id)).toEqual([1, 7])
    expect(store.selfAgent?.user_id).toBe(7)
    expect(store.selfAgentInitialized).toBe(true)

    // The workspace sees its own assignment; the domain-wide list is untouched.
    const assigned = {
      ...agent(7, 'available'),
      assignment: { queue_name: 'sales', call_id: 'c7', offered_at: '2026-12-21T10:00:00Z' },
    }
    client.options.onFrame({
      op: 'delta',
      id: 'self-agent',
      type: 'device.state.changed',
      revision: 2,
      data: { upsert: [assigned] },
    })
    expect(store.selfAgent?.assignment?.call_id).toBe('c7')
    expect(store.agentList.map((item) => item.user_id)).toEqual([1, 7])
    expect(store.agentList.find((item) => item.user_id === 7)?.assignment).toBeUndefined()

    // And the other way round: the supervisor list changes, the workspace keeps its state.
    client.options.onFrame({
      op: 'delta',
      id: 'agents-live',
      type: 'device.state.changed',
      revision: 2,
      data: { remove: ['1'] },
    })
    expect(store.agentList.map((item) => item.user_id)).toEqual([7])
    expect(store.selfAgent?.assignment?.call_id).toBe('c7')

    client.options.onStatus?.('reconnecting')
    expect(store.selfAgent).toBeNull()
    expect(store.selfAgentInitialized).toBe(false)
  })
})
