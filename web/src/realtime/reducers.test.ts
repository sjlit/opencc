import { describe, expect, it } from 'vitest'

import {
  appendCallEvent,
  applyDelta,
  emptyCollection,
  matchNewCallEvents,
  snapshotCollection,
  type StateCollection,
} from './reducers'

interface Item {
  id: number
  name: string
}

describe('state collection reducers', () => {
  const keyOf = (item: Item) => String(item.id)

  it('replaces the whole collection on snapshot even with a lower revision', () => {
    const current: StateCollection<Item> = {
      items: { '1': { id: 1, name: 'old' } },
      revision: 10,
      initialized: true,
    }
    const next = snapshotCollection<Item>(
      { revision: 2, data: [{ id: 2, name: 'fresh' }, { id: 3, name: 'also' }] },
      keyOf,
    )
    expect(current.items).toHaveProperty('1')
    expect(next.items).toEqual({
      '2': { id: 2, name: 'fresh' },
      '3': { id: 3, name: 'also' },
    })
    expect(next.revision).toBe(2)
    expect(next.initialized).toBe(true)
  })

  it('ignores deltas before the initial snapshot', () => {
    const current = emptyCollection<Item>()
    const next = applyDelta(current, { revision: 1, data: { upsert: [{ id: 1, name: 'a' }] } }, keyOf)
    expect(next).toBe(current)
    expect(next.items).toEqual({})
  })

  it('applies upserts and removes and advances the revision', () => {
    const current = snapshotCollection<Item>(
      { revision: 5, data: [{ id: 1, name: 'a' }, { id: 2, name: 'b' }] },
      keyOf,
    )
    const next = applyDelta(
      current,
      {
        revision: 6,
        data: { upsert: [{ id: 2, name: 'b2' }, { id: 3, name: 'c' }], remove: ['1', 'missing'] },
      },
      keyOf,
    )
    expect(next.items).toEqual({
      '2': { id: 2, name: 'b2' },
      '3': { id: 3, name: 'c' },
    })
    expect(next.revision).toBe(6)
    // Original state was not mutated in place.
    expect(current.items).toHaveProperty('1')
  })

  it('discards stale deltas at or below the applied revision', () => {
    const current = snapshotCollection<Item>(
      { revision: 5, data: [{ id: 1, name: 'a' }] },
      keyOf,
    )
    expect(
      applyDelta(current, { revision: 5, data: { upsert: [{ id: 1, name: 'stale' }] } }, keyOf),
    ).toBe(current)
    expect(
      applyDelta(current, { revision: 4, data: { remove: ['1'] } }, keyOf),
    ).toBe(current)
  })

  it('handles a zero revision delta after initialization', () => {
    const current = snapshotCollection<Item>({ revision: 0, data: [] }, keyOf)
    const next = applyDelta(current, { revision: 0, data: { upsert: [{ id: 9, name: 'z' }] } }, keyOf)
    expect(next.items).toEqual({ '9': { id: 9, name: 'z' } })
    expect(next.revision).toBe(0)
  })
})

describe('appendCallEvent', () => {
  const base = { type: 'call.answered', ts: '2026-12-21T10:00:00Z', data: {} }

  it('prepends events and ignores duplicate event ids', () => {
    const first = appendCallEvent([], { ...base, id: 'e1' })
    expect(first.map((item) => item.id)).toEqual(['e1'])
    expect(appendCallEvent(first, { ...base, id: 'e1' })).toBe(first)
    const second = appendCallEvent(first, { ...base, id: 'e2' })
    expect(second.map((item) => item.id)).toEqual(['e2', 'e1'])
  })

  it('caps retained events', () => {
    let list = appendCallEvent([], { ...base, id: 'e0' }, 2)
    list = appendCallEvent(list, { ...base, id: 'e1' }, 2)
    list = appendCallEvent(list, { ...base, id: 'e2' }, 2)
    expect(list.map((item) => item.id)).toEqual(['e2', 'e1'])
  })
})

describe('matchNewCallEvents', () => {
  const event = (id: string, callId: string) => ({
    id,
    type: 'call.answered',
    ts: '2026-12-21T10:00:00Z',
    data: { call_id: callId },
  })

  it('detects new events for the requested call only once', () => {
    const initial = [event('e1', 'other')]
    const first = matchNewCallEvents(
      [event('e2', 'target'), event('e1', 'other')],
      new Set(['e1']),
      'target',
    )
    expect(first.matched).toBe(true)
    expect([...first.seenIDs].sort()).toEqual(['e1', 'e2'])

    const second = matchNewCallEvents(
      [event('e3', 'other'), event('e2', 'target')],
      first.seenIDs,
      'target',
    )
    expect(second.matched).toBe(false)
    expect([...second.seenIDs].sort()).toEqual(['e2', 'e3'])

    const older = matchNewCallEvents(initial, new Set(['e1']), 'other')
    expect(older.matched).toBe(false)
  })

  it('ignores non-object data and never mutates the seen set', () => {
    const seen = new Set(['e1'])
    const result = matchNewCallEvents(
      [
        { id: 'e2', type: 'call.answered', ts: '2026-12-21T10:00:00Z', data: null },
        { id: 'e1', type: 'call.answered', ts: '2026-12-21T10:00:00Z', data: { call_id: 'x' } },
      ],
      seen,
      'x',
    )
    expect(result.matched).toBe(false)
    expect(seen.has('e2')).toBe(false)
    expect(result.seenIDs.has('e2')).toBe(true)
  })
})
