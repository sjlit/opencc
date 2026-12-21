import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import {
  EventSocketClient,
  buildEventWsUrl,
  reconnectDelay,
  type EventSocketOptions,
  type WebSocketLike,
} from './client'
import type { ConnectionStatus, ServerFrame } from './protocol'

class FakeSocket implements WebSocketLike {
  readyState = 0
  onopen: ((event: Event) => void) | null = null
  onmessage: ((event: MessageEvent) => void) | null = null
  onclose: ((event: CloseEvent) => void) | null = null
  onerror: ((event: Event) => void) | null = null
  sent: string[] = []
  closed = false
  closeCode?: number

  send(data: string): void {
    if (this.readyState === 1) this.sent.push(data)
  }

  close(code?: number): void {
    this.closed = true
    this.readyState = 3
    this.closeCode = code
  }

  open(): void {
    this.readyState = 1
    this.onopen?.(new Event('open'))
  }

  message(data: unknown): void {
    this.onmessage?.(new MessageEvent('message', { data }))
  }

  serverClose(): void {
    this.readyState = 3
    this.onclose?.(new CloseEvent('close'))
  }
}

async function flushMicrotasks(): Promise<void> {
  await Promise.resolve()
  await Promise.resolve()
  await Promise.resolve()
}

function createHarness(overrides: Partial<EventSocketOptions> = {}) {
  const sockets: FakeSocket[] = []
  const urls: string[] = []
  const statuses: ConnectionStatus[] = []
  const frames: ServerFrame[] = []
  const fetchTicket = vi
    .fn<() => Promise<string>>()
    .mockResolvedValueOnce('ticket-1')
    .mockResolvedValueOnce('ticket-2')
    .mockResolvedValue('ticket-3')
  const onOpen = vi.fn()
  const options: EventSocketOptions = {
    fetchTicket,
    buildUrl: (ticket) => `ws://test/events/ws?ticket=${ticket}`,
    onFrame: (frame) => frames.push(frame),
    onStatus: (status) => statuses.push(status),
    onOpen,
    createSocket: (url) => {
      urls.push(url)
      const socket = new FakeSocket()
      sockets.push(socket)
      return socket
    },
    random: () => 0,
    ...overrides,
  }
  const client = new EventSocketClient(options)
  return { client, sockets, urls, statuses, frames, fetchTicket, onOpen }
}

describe('EventSocketClient', () => {
  beforeEach(() => {
    vi.useFakeTimers()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('builds the websocket URL from the current location', () => {
    expect(buildEventWsUrl('a b', { protocol: 'https:', host: 'cc.example.com' })).toBe(
      'wss://cc.example.com/api/v1/events/ws?ticket=a%20b',
    )
    expect(buildEventWsUrl('t', { protocol: 'http:', host: '127.0.0.1:5173' })).toBe(
      'ws://127.0.0.1:5173/api/v1/events/ws?ticket=t',
    )
  })

  it('computes bounded exponential backoff with jitter', () => {
    const base = { minDelayMs: 1000, maxDelayMs: 15000, jitterRatio: 0.2, random: () => 0.5 }
    expect(reconnectDelay(0, base)).toBe(1100)
    expect(reconnectDelay(1, base)).toBe(2200)
    expect(reconnectDelay(5, base)).toBe(16500)
    expect(reconnectDelay(50, base)).toBe(16500)
  })

  it('connects with a fresh ticket, forwards frames and reconnects on close', async () => {
    const { client, sockets, urls, statuses, frames, fetchTicket, onOpen } = createHarness()
    client.start()
    expect(statuses).toEqual(['connecting'])
    await flushMicrotasks()
    expect(fetchTicket).toHaveBeenCalledTimes(1)
    expect(urls).toEqual(['ws://test/events/ws?ticket=ticket-1'])
    expect(sockets).toHaveLength(1)

    sockets[0].open()
    expect(statuses).toEqual(['connecting', 'connected'])
    expect(onOpen).toHaveBeenCalledTimes(1)

    sockets[0].message('{"op":"ack","id":"agents","action":"subscribe"}')
    sockets[0].message('not-json')
    sockets[0].message('{"op":"snapshot","id":"agents","type":"device.state.changed","revision":1,"data":[]}')
    expect(frames).toHaveLength(2)

    sockets[0].message(new Blob(['ignored']))
    expect(frames).toHaveLength(2)

    expect(client.send({ op: 'subscribe', id: 'events', types: ['call.*'] })).toBe(true)
    expect(sockets[0].sent).toEqual([
      JSON.stringify({ op: 'subscribe', id: 'events', types: ['call.*'] }),
    ])

    sockets[0].serverClose()
    expect(statuses.at(-1)).toBe('reconnecting')
    await vi.advanceTimersByTimeAsync(999)
    expect(fetchTicket).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(1)
    await flushMicrotasks()
    expect(fetchTicket).toHaveBeenCalledTimes(2)
    expect(urls.at(-1)).toBe('ws://test/events/ws?ticket=ticket-2')
    expect(sockets).toHaveLength(2)

    sockets[1].open()
    expect(statuses.at(-1)).toBe('connected')
    expect(onOpen).toHaveBeenCalledTimes(2)
  })

  it('retries when ticket fetch fails', async () => {
    const fetchTicket = vi
      .fn<() => Promise<string>>()
      .mockRejectedValueOnce(new Error('401'))
      .mockResolvedValueOnce('ticket-2')
    const { client, sockets, statuses } = createHarness({ fetchTicket })
    client.start()
    await flushMicrotasks()
    expect(statuses).toEqual(['connecting', 'reconnecting'])
    expect(sockets).toHaveLength(0)

    await vi.advanceTimersByTimeAsync(1000)
    await flushMicrotasks()
    expect(sockets).toHaveLength(1)
    sockets[0].open()
    expect(statuses.at(-1)).toBe('connected')
  })

  it('reconnectNow bypasses the backoff timer', async () => {
    const { client, sockets, fetchTicket } = createHarness()
    client.start()
    await flushMicrotasks()
    sockets[0].open()
    sockets[0].serverClose()

    client.reconnectNow()
    await flushMicrotasks()
    expect(sockets).toHaveLength(2)
    expect(fetchTicket).toHaveBeenCalledTimes(2)

    sockets[1].open()
    await vi.advanceTimersByTimeAsync(5000)
    expect(sockets).toHaveLength(2)
  })

  it('stop closes the socket and prevents further reconnects', async () => {
    const { client, sockets, fetchTicket } = createHarness()
    client.start()
    await flushMicrotasks()
    sockets[0].open()
    client.stop()
    expect(sockets[0].closed).toBe(true)
    expect(sockets[0].closeCode).toBe(1000)
    expect(client.send({ op: 'unsubscribe', id: 'x' })).toBe(false)
    await vi.advanceTimersByTimeAsync(10000)
    expect(sockets).toHaveLength(1)
    expect(fetchTicket).toHaveBeenCalledTimes(1)
  })

  it('ignores an in-flight ticket after stop and restart', async () => {
    const resolvers: Array<(ticket: string) => void> = []
    const fetchTicket = vi.fn(
      () =>
        new Promise<string>((resolve) => {
          resolvers.push(resolve)
        }),
    )
    const { client, sockets } = createHarness({ fetchTicket })
    client.start()
    client.stop()
    client.start()
    expect(resolvers).toHaveLength(2)

    resolvers[0]('stale-ticket')
    await flushMicrotasks()
    expect(sockets).toHaveLength(0)
    expect(client.getStatus()).toBe('connecting')

    resolvers[1]('fresh-ticket')
    await flushMicrotasks()
    expect(sockets).toHaveLength(1)
  })
})
