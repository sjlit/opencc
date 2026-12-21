import type { DeltaFrame, SnapshotFrame } from './protocol'

export interface StateCollection<T> {
  items: Record<string, T>
  revision: number
  initialized: boolean
}

export function emptyCollection<T>(): StateCollection<T> {
  return { items: {}, revision: 0, initialized: false }
}

export function snapshotCollection<T>(
  frame: Pick<SnapshotFrame, 'data' | 'revision'>,
  keyOf: (item: T) => string,
): StateCollection<T> {
  const items: Record<string, T> = {}
  for (const raw of frame.data) {
    if (raw === null || typeof raw !== 'object') continue
    const item = raw as T
    const key = keyOf(item)
    if (key) items[key] = item
  }
  return {
    items,
    revision: frame.revision ?? 0,
    initialized: true,
  }
}

export function applyDelta<T>(
  current: StateCollection<T>,
  frame: Pick<DeltaFrame, 'data' | 'revision'>,
  keyOf: (item: T) => string,
): StateCollection<T> {
  if (!current.initialized) return current
  const revision = frame.revision ?? 0
  // Frames are ordered per subscription; a delta at or below the applied
  // snapshot revision is stale (e.g. replayed before a reconnect snapshot).
  if (revision !== 0 && revision <= current.revision) return current
  const items = { ...current.items }
  let changed = false
  for (const raw of frame.data.upsert ?? []) {
    if (raw === null || typeof raw !== 'object') continue
    const item = raw as T
    const key = keyOf(item)
    if (!key) continue
    items[key] = item
    changed = true
  }
  for (const key of frame.data.remove ?? []) {
    if (key in items) {
      delete items[key]
      changed = true
    }
  }
  if (!changed && revision !== 0 && revision <= current.revision) return current
  return {
    items,
    revision: revision || current.revision,
    initialized: true,
  }
}

export interface CallEventEntry {
  id: string
  type: string
  ts: string
  data: unknown
}

export const MAX_CALL_EVENTS = 100

export function appendCallEvent(
  current: CallEventEntry[],
  entry: CallEventEntry,
  limit = MAX_CALL_EVENTS,
): CallEventEntry[] {
  if (entry.id) {
    const duplicate = current.some((item) => item.id === entry.id)
    if (duplicate) return current
  }
  const next = [entry, ...current]
  return next.length > limit ? next.slice(0, limit) : next
}

export interface NewCallEventMatch {
  matched: boolean
  seenIDs: Set<string>
}

/** Scans newly arrived call events (deduped by id) for one call_id. */
export function matchNewCallEvents(
  events: readonly CallEventEntry[],
  seenIDs: ReadonlySet<string>,
  callId: string,
): NewCallEventMatch {
  const nextSeen = new Set<string>()
  let matched = false
  for (const entry of events) {
    nextSeen.add(entry.id)
    if (seenIDs.has(entry.id)) continue
    if (entry.data === null || typeof entry.data !== 'object') continue
    const data = entry.data as Record<string, unknown>
    if (data.call_id === callId) matched = true
  }
  return { matched, seenIDs: nextSeen }
}
