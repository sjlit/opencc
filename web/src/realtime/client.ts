import { parseServerFrame, type ConnectionStatus, type ServerFrame } from './protocol'

export interface WebSocketLike {
  readonly readyState: number
  onopen: ((event: Event) => void) | null
  onmessage: ((event: MessageEvent) => void) | null
  onclose: ((event: CloseEvent) => void) | null
  onerror: ((event: Event) => void) | null
  send(data: string): void
  close(code?: number, reason?: string): void
}

export interface EventSocketOptions {
  fetchTicket: () => Promise<string>
  buildUrl: (ticket: string) => string
  onFrame: (frame: ServerFrame) => void
  onStatus?: (status: ConnectionStatus) => void
  onOpen?: () => void
  createSocket?: (url: string) => WebSocketLike
  minDelayMs?: number
  maxDelayMs?: number
  jitterRatio?: number
  random?: () => number
}

const WS_OPEN = 1

export function buildEventWsUrl(
  ticket: string,
  locationLike: Pick<Location, 'protocol' | 'host'> = window.location,
): string {
  const protocol = locationLike.protocol === 'https:' ? 'wss:' : 'ws:'
  return `${protocol}//${locationLike.host}/api/v1/events/ws?ticket=${encodeURIComponent(ticket)}`
}

export function reconnectDelay(
  attempt: number,
  options: { minDelayMs: number; maxDelayMs: number; jitterRatio: number; random: () => number },
): number {
  const base = Math.min(
    options.maxDelayMs,
    options.minDelayMs * Math.pow(2, Math.min(Math.max(attempt, 0), 10)),
  )
  const jitter = base * options.jitterRatio * options.random()
  return Math.round(base + jitter)
}

export class EventSocketClient {
  private readonly minDelayMs: number
  private readonly maxDelayMs: number
  private readonly jitterRatio: number
  private readonly random: () => number
  private readonly createSocket: (url: string) => WebSocketLike

  private status: ConnectionStatus = 'idle'
  private running = false
  private socket: WebSocketLike | null = null
  private timer: ReturnType<typeof setTimeout> | null = null
  private attempt = 0
  private fetching = false
  private epoch = 0

  constructor(private readonly options: EventSocketOptions) {
    this.minDelayMs = options.minDelayMs ?? 1000
    this.maxDelayMs = options.maxDelayMs ?? 15000
    this.jitterRatio = options.jitterRatio ?? 0.2
    this.random = options.random ?? Math.random
    this.createSocket =
      options.createSocket ??
      ((url: string) => {
        const Ctor = globalThis.WebSocket
        return new Ctor(url) as unknown as WebSocketLike
      })
  }

  getStatus(): ConnectionStatus {
    return this.status
  }

  start(): void {
    if (this.running) return
    this.running = true
    this.attempt = 0
    void this.open()
  }

  stop(): void {
    if (!this.running && this.status === 'closed') return
    this.running = false
    this.epoch += 1
    this.fetching = false
    this.clearTimer()
    const socket = this.socket
    this.socket = null
    if (socket) {
      this.detach(socket)
      try {
        socket.close(1000, 'client stopping')
      } catch {
        // Socket may already be closed or still connecting.
      }
    }
    this.setStatus('closed')
  }

  reconnectNow(): void {
    if (!this.running) return
    if (this.socket) return
    if (this.fetching) return
    this.clearTimer()
    void this.open()
  }

  send(frame: unknown): boolean {
    const socket = this.socket
    if (!socket || socket.readyState !== WS_OPEN) return false
    try {
      socket.send(JSON.stringify(frame))
      return true
    } catch {
      return false
    }
  }

  private async open(): Promise<void> {
    if (!this.running || this.fetching || this.socket) return
    const epoch = this.epoch
    this.fetching = true
    const initial = this.attempt === 0 && (this.status === 'idle' || this.status === 'closed')
    this.setStatus(initial ? 'connecting' : 'reconnecting')
    let ticket: string
    try {
      ticket = await this.options.fetchTicket()
    } catch {
      if (!this.running || epoch !== this.epoch) return
      this.fetching = false
      this.scheduleReconnect()
      return
    }
    if (!this.running || epoch !== this.epoch) return
    this.fetching = false
    if (!ticket) {
      this.scheduleReconnect()
      return
    }
    let socket: WebSocketLike
    try {
      socket = this.createSocket(this.options.buildUrl(ticket))
    } catch {
      this.scheduleReconnect()
      return
    }
    this.socket = socket
    socket.onopen = () => {
      if (this.socket !== socket) return
      this.attempt = 0
      this.setStatus('connected')
      this.options.onOpen?.()
    }
    socket.onmessage = (event: MessageEvent) => {
      if (this.socket !== socket) return
      if (typeof event.data !== 'string') return
      const frame = parseServerFrame(event.data)
      if (frame) this.options.onFrame(frame)
    }
    socket.onclose = () => {
      if (this.socket !== socket) return
      this.detach(socket)
      this.socket = null
      if (this.running) this.scheduleReconnect()
    }
    socket.onerror = () => {
      // Browsers follow a socket error with close; reconnect is driven by onclose.
    }
  }

  private detach(socket: WebSocketLike): void {
    socket.onopen = null
    socket.onmessage = null
    socket.onclose = null
    socket.onerror = null
  }

  private scheduleReconnect(): void {
    if (!this.running) return
    this.clearTimer()
    const delay = reconnectDelay(this.attempt, {
      minDelayMs: this.minDelayMs,
      maxDelayMs: this.maxDelayMs,
      jitterRatio: this.jitterRatio,
      random: this.random,
    })
    this.attempt += 1
    this.setStatus('reconnecting')
    this.timer = setTimeout(() => {
      this.timer = null
      void this.open()
    }, delay)
  }

  private clearTimer(): void {
    if (this.timer !== null) {
      clearTimeout(this.timer)
      this.timer = null
    }
  }

  private setStatus(status: ConnectionStatus): void {
    if (this.status === status) return
    this.status = status
    this.options.onStatus?.(status)
  }
}
