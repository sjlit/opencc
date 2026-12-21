import { describe, expect, it } from 'vitest'

import { parseServerFrame } from './protocol'

describe('parseServerFrame', () => {
  it('returns null for invalid JSON or missing op', () => {
    expect(parseServerFrame('not-json')).toBeNull()
    expect(parseServerFrame('[]')).toBeNull()
    expect(parseServerFrame('{}')).toBeNull()
  })

  it('parses ack and unsubscribed frames', () => {
    expect(parseServerFrame('{"op":"ack","id":"a","action":"subscribe"}')).toEqual({
      op: 'ack',
      id: 'a',
      action: 'subscribe',
    })
    expect(parseServerFrame('{"op":"unsubscribed","id":"a"}')).toEqual({
      op: 'unsubscribed',
      id: 'a',
    })
  })

  it('normalizes snapshot frames', () => {
    const frame = parseServerFrame(
      '{"op":"snapshot","id":"agents","type":"device.state.changed","revision":3,"data":[{"user_id":1}]}',
    )
    expect(frame).toEqual({
      op: 'snapshot',
      id: 'agents',
      type: 'device.state.changed',
      ts: undefined,
      revision: 3,
      data: [{ user_id: 1 }],
    })
    const malformed = parseServerFrame(
      '{"op":"snapshot","id":"agents","type":"device.state.changed","data":"oops"}',
    )
    expect(malformed).toMatchObject({ op: 'snapshot', data: [] })
  })

  it('normalizes delta frames', () => {
    const frame = parseServerFrame(
      '{"op":"delta","id":"agents","type":"device.state.changed","revision":4,"data":{"upsert":[{"user_id":2}],"remove":["1",7,"3"]}}',
    )
    expect(frame).toEqual({
      op: 'delta',
      id: 'agents',
      type: 'device.state.changed',
      ts: undefined,
      revision: 4,
      data: { upsert: [{ user_id: 2 }], remove: ['1', '3'] },
    })
    const noData = parseServerFrame('{"op":"delta","id":"x","type":"t"}')
    expect(noData).toMatchObject({ op: 'delta', data: { upsert: undefined, remove: undefined } })
  })

  it('parses event, error and unknown frames', () => {
    expect(
      parseServerFrame(
        '{"op":"event","id":"ev-1","type":"call.answered","ts":"2026-12-21T10:00:00Z","data":{"call_id":"c1"}}',
      ),
    ).toEqual({
      op: 'event',
      id: 'ev-1',
      type: 'call.answered',
      ts: '2026-12-21T10:00:00Z',
      data: { call_id: 'c1' },
    })
    expect(parseServerFrame('{"op":"error","id":"s","code":"INVALID_FILTER","message":"bad"}')).toEqual({
      op: 'error',
      id: 's',
      code: 'INVALID_FILTER',
      message: 'bad',
    })
    expect(parseServerFrame('{"op":"something-else"}')).toEqual({
      op: 'unknown',
      raw: { op: 'something-else' },
    })
  })
})
