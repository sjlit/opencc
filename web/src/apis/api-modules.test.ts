import { beforeEach, describe, expect, it, vi } from 'vitest'

vi.mock('./request', () => ({
  http: {
    get: vi.fn(),
    post: vi.fn(),
    put: vi.fn(),
    delete: vi.fn(),
  },
}))

import { http } from './request'
import { getCall, hangupCall, holdCallLeg, listAllCalls, listCalls, muteCallLeg, transferCall } from './calls'
import { pauseAgent } from './agents'
import { getSystemNodes } from './system'

const getMock = http.get as unknown as ReturnType<typeof vi.fn>
const postMock = http.post as unknown as ReturnType<typeof vi.fn>
const putMock = http.put as unknown as ReturnType<typeof vi.fn>

describe('API modules', () => {
  beforeEach(() => {
    getMock.mockReset()
    postMock.mockReset()
    putMock.mockReset()
  })

  it('passes only non-empty call filters and normalizes missing arrays', async () => {
    getMock.mockResolvedValueOnce({ total: 2 })
    const page = await listCalls({
      node: ' fs1 ',
      device_number: '',
      user_id: 0,
      limit: 20,
      offset: 40,
    })
    expect(getMock).toHaveBeenCalledWith('/calls', {
      params: { node: 'fs1', device_number: undefined, user_id: undefined, limit: 20, offset: 40 },
    })
    expect(page).toEqual({ items: [], total: 2, limit: 0, offset: 0 })
  })

  it('loads all active call pages for snapshot consumers', async () => {
    getMock
      .mockResolvedValueOnce({
        items: [{ call_id: 'c1', node: 'fs1' }],
        total: 2,
        limit: 200,
        offset: 0,
      })
      .mockResolvedValueOnce({
        items: [{ call_id: 'c2', node: 'fs1' }],
        total: 2,
        limit: 200,
        offset: 1,
      })
    const page = await listAllCalls()
    expect(page.items.map((item) => item.call_id)).toEqual(['c1', 'c2'])
    expect(getMock).toHaveBeenNthCalledWith(1, '/calls', {
      params: { node: undefined, device_number: undefined, user_id: undefined, limit: 200, offset: 0 },
    })
    expect(getMock).toHaveBeenNthCalledWith(2, '/calls', {
      params: { node: undefined, device_number: undefined, user_id: undefined, limit: 200, offset: 1 },
    })
  })

  it('encodes call ids and sends control payloads', async () => {
    getMock.mockResolvedValueOnce({ call_id: 'a/b' })
    await getCall('a/b', 'fs1')
    expect(getMock).toHaveBeenCalledWith('/calls/a%2Fb', { params: { node: 'fs1' } })

    postMock.mockResolvedValueOnce({ result: 'hangup_requested' })
    await hangupCall('a/b', 'fs1', ' USER_BUSY ')
    expect(postMock).toHaveBeenCalledWith('/calls/a%2Fb/hangup', undefined, {
      params: { node: 'fs1', cause: 'USER_BUSY' },
    })

    postMock.mockResolvedValueOnce({ result: 'transfer_requested' })
    await transferCall('c1', 'fs1', {
      target: '1002',
      transfer_mode: 'device',
      source_leg_id: 'leg-b',
    })
    expect(postMock).toHaveBeenCalledWith(
      '/calls/c1/transfer',
      { target: '1002', transfer_mode: 'device', source_leg_id: 'leg-b' },
      { params: { node: 'fs1' } },
    )

    postMock.mockResolvedValueOnce({ result: 'hold_requested' })
    await holdCallLeg('c1', 'fs1', 'leg-b')
    expect(postMock).toHaveBeenCalledWith('/calls/c1/legs/leg-b/hold', undefined, {
      params: { node: 'fs1' },
    })
    postMock.mockResolvedValueOnce({ result: 'mute_requested' })
    await muteCallLeg('c1', 'fs1', 'leg-b')
    expect(postMock).toHaveBeenCalledWith('/calls/c1/legs/leg-b/mute', undefined, {
      params: { node: 'fs1' },
    })
  })

  it('passes agent pause reason as a query parameter only when present', async () => {
    postMock.mockResolvedValue({ result: 'agent_paused' })
    await pauseAgent(7, ' break ')
    expect(postMock).toHaveBeenLastCalledWith('/users/7/agent/pause', undefined, {
      params: { reason: 'break' },
    })
    await pauseAgent(7, '')
    expect(postMock).toHaveBeenLastCalledWith('/users/7/agent/pause', undefined, {
      params: undefined,
    })
  })

  it('normalizes system node responses', async () => {
    getMock.mockResolvedValueOnce({})
    await expect(getSystemNodes()).resolves.toEqual({ nodes: [] })
  })
})
