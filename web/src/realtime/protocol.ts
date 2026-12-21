export type ConnectionStatus = 'idle' | 'connecting' | 'connected' | 'reconnecting' | 'closed'

export interface EventFilter {
  user_ids?: number[]
  device_numbers?: string[]
  queue_names?: string[]
  call_ids?: string[]
}

export interface SubscribeSpec {
  types: string[]
  filter?: EventFilter
  intervalMs?: number
}

export interface SubscribeFrame {
  op: 'subscribe'
  id: string
  types: string[]
  filter?: EventFilter
  interval_ms?: number
}

export interface UnsubscribeFrame {
  op: 'unsubscribe'
  id: string
}

export interface AckFrame {
  op: 'ack'
  id: string
  action: string
}

export interface UnsubscribedFrame {
  op: 'unsubscribed'
  id: string
}

export interface SnapshotFrame {
  op: 'snapshot'
  id: string
  type: string
  ts?: string
  revision?: number
  data: unknown[]
}

export interface DeltaFrame {
  op: 'delta'
  id: string
  type: string
  ts?: string
  revision?: number
  data: {
    upsert?: unknown[]
    remove?: string[]
  }
}

export interface EventFrame {
  op: 'event'
  id?: string
  type: string
  ts?: string
  data: unknown
}

export interface ErrorFrame {
  op: 'error'
  id?: string
  code: string
  message: string
}

export interface UnknownFrame {
  op: 'unknown'
  raw?: unknown
}

export type ServerFrame =
  | AckFrame
  | UnsubscribedFrame
  | SnapshotFrame
  | DeltaFrame
  | EventFrame
  | ErrorFrame
  | UnknownFrame

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function optString(value: unknown): string | undefined {
  return typeof value === 'string' ? value : undefined
}

function optNumber(value: unknown): number | undefined {
  return typeof value === 'number' && Number.isFinite(value) ? value : undefined
}

export function parseServerFrame(raw: string): ServerFrame | null {
  let decoded: unknown
  try {
    decoded = JSON.parse(raw)
  } catch {
    return null
  }
  if (!isRecord(decoded) || typeof decoded.op !== 'string') return null
  const op = decoded.op
  const id = optString(decoded.id)
  if (op === 'ack') {
    return { op: 'ack', id: id ?? '', action: optString(decoded.action) ?? '' }
  }
  if (op === 'unsubscribed') {
    return { op: 'unsubscribed', id: id ?? '' }
  }
  if (op === 'snapshot') {
    return {
      op: 'snapshot',
      id: id ?? '',
      type: optString(decoded.type) ?? '',
      ts: optString(decoded.ts),
      revision: optNumber(decoded.revision),
      data: Array.isArray(decoded.data) ? decoded.data : [],
    }
  }
  if (op === 'delta') {
    const data = isRecord(decoded.data) ? decoded.data : {}
    return {
      op: 'delta',
      id: id ?? '',
      type: optString(decoded.type) ?? '',
      ts: optString(decoded.ts),
      revision: optNumber(decoded.revision),
      data: {
        upsert: Array.isArray(data.upsert) ? data.upsert : undefined,
        remove: Array.isArray(data.remove)
          ? data.remove.filter((item): item is string => typeof item === 'string')
          : undefined,
      },
    }
  }
  if (op === 'event') {
    return {
      op: 'event',
      id,
      type: optString(decoded.type) ?? '',
      ts: optString(decoded.ts),
      data: decoded.data,
    }
  }
  if (op === 'error') {
    return {
      op: 'error',
      id,
      code: optString(decoded.code) ?? 'UNKNOWN',
      message: optString(decoded.message) ?? '',
    }
  }
  return { op: 'unknown', raw: decoded }
}
