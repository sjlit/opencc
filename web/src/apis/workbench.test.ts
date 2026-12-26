import { beforeEach, describe, expect, it, vi } from 'vitest'

vi.mock('./request', () => ({
  http: {
    get: vi.fn(),
    post: vi.fn(),
  },
}))

import { http } from './request'
import {
  getOwnDevice,
  listOwnDispositionCodes,
  ownAgentLogin,
  ownAgentPause,
  ownAgentWrapUp,
  rejectOwnDevice,
  sendOwnDTMF,
  transferOwnDevice,
} from './workbench'

const getMock = http.get as unknown as ReturnType<typeof vi.fn>
const postMock = http.post as unknown as ReturnType<typeof vi.fn>

describe('workbench API', () => {
  beforeEach(() => {
    getMock.mockReset()
    postMock.mockReset()
  })

  it('reads the own device and omits empty parameters', async () => {
    getMock.mockResolvedValueOnce({ number: '1002', state: 'idle' })
    await expect(getOwnDevice()).resolves.toEqual({ number: '1002', state: 'idle' })
    expect(getMock).toHaveBeenCalledWith('/me/device')

    postMock.mockResolvedValueOnce({ result: 'ok' })
    await ownAgentLogin('')
    expect(postMock).toHaveBeenCalledWith('/me/agent/login', undefined)
  })

  it('passes the pause reason as a query parameter', async () => {
    postMock.mockResolvedValueOnce({ result: 'paused' })
    await ownAgentPause(' 休息 ')
    expect(postMock).toHaveBeenCalledWith('/me/agent/pause', undefined, { params: { reason: '休息' } })

    postMock.mockResolvedValueOnce({ result: 'paused' })
    await ownAgentPause('   ')
    expect(postMock).toHaveBeenLastCalledWith('/me/agent/pause', undefined, { params: undefined })
  })

  it('rejects by dropping only the agent leg', async () => {
    postMock.mockResolvedValueOnce({ result: 'hangup_requested' })
    await rejectOwnDevice()
    expect(postMock).toHaveBeenCalledWith('/me/device/hangup', undefined, {
      params: { scope: 'leg', cause: 'CALL_REJECTED' },
    })
  })

  it('files the wrap-up and lists the codes offered to a queue', async () => {
    postMock.mockResolvedValueOnce({ result: 'wrap_up_finished' })
    await ownAgentWrapUp({ code: 'sold', note: '客户满意' })
    expect(postMock).toHaveBeenCalledWith('/me/agent/wrap-up', { code: 'sold', note: '客户满意' })

    getMock.mockResolvedValueOnce({ total: 1 })
    await expect(listOwnDispositionCodes(' sales ')).resolves.toEqual({ items: [], total: 1 })
    expect(getMock).toHaveBeenCalledWith('/me/disposition-codes', { params: { queue_name: 'sales' } })

    getMock.mockResolvedValueOnce({ items: [{ id: 1 }], total: 1 })
    await listOwnDispositionCodes()
    expect(getMock).toHaveBeenLastCalledWith('/me/disposition-codes', { params: undefined })
  })

  it('transfers from the own device without a source leg', async () => {
    postMock.mockResolvedValueOnce({ connect_id: 'c1' })
    await expect(
      transferOwnDevice({ target: '1003', transfer_mode: 'dialplan', context: 'default' }),
    ).resolves.toEqual({ connect_id: 'c1' })
    expect(postMock).toHaveBeenCalledWith('/me/device/transfer', {
      target: '1003',
      transfer_mode: 'dialplan',
      context: 'default',
    })
  })

  it('sends keypad digits from the own device', async () => {
    postMock.mockResolvedValueOnce({ result: 'dtmf_sent' })
    await sendOwnDTMF({ digits: '5' })
    expect(postMock).toHaveBeenCalledWith('/me/device/dtmf', { digits: '5' })
    postMock.mockResolvedValueOnce({ result: 'dtmf_sent' })
    await sendOwnDTMF({ digits: '123#', duration_ms: 300, target: 'peer' })
    expect(postMock).toHaveBeenLastCalledWith('/me/device/dtmf', { digits: '123#', duration_ms: 300, target: 'peer' })
  })
})
