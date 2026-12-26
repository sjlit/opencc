import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const { getAccessToken, refreshAccessToken } = vi.hoisted(() => ({
  getAccessToken: vi.fn(),
  refreshAccessToken: vi.fn(),
}))

vi.mock('./session', () => ({ getAccessToken, refreshAccessToken }))

import { exportCallerListCsv } from './callerLists'

const fetchMock = vi.fn()

describe('caller list CSV export', () => {
  beforeEach(() => {
    fetchMock.mockReset()
    getAccessToken.mockReset().mockReturnValue('old-token')
    refreshAccessToken.mockReset()
    vi.stubGlobal('fetch', fetchMock)
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('refreshes the access token once after a 401 and retries', async () => {
    refreshAccessToken.mockResolvedValue('new-token')
    fetchMock
      .mockResolvedValueOnce({ status: 401, ok: false, json: async () => ({ code: 'UNAUTHORIZED' }) })
      .mockResolvedValueOnce({ status: 200, ok: true, text: async () => 'number,note\n13800138000,vip\n' })

    await expect(exportCallerListCsv('vip')).resolves.toBe('number,note\n13800138000,vip\n')
    expect(fetchMock).toHaveBeenCalledTimes(2)
    expect(fetchMock).toHaveBeenNthCalledWith(1, '/api/v1/caller-lists/vip/export', {
      headers: { Authorization: 'Bearer old-token' },
    })
    expect(fetchMock).toHaveBeenNthCalledWith(2, '/api/v1/caller-lists/vip/export', {
      headers: { Authorization: 'Bearer new-token' },
    })
  })

  it('throws the parsed API error when export fails', async () => {
    fetchMock.mockResolvedValueOnce({
      status: 404,
      ok: false,
      json: async () => ({ code: 'CALLER_LIST_NOT_FOUND', message: 'missing', request_id: 'r1' }),
    })

    await expect(exportCallerListCsv('missing')).rejects.toMatchObject({
      status: 404,
      code: 'CALLER_LIST_NOT_FOUND',
      message: 'missing',
    })
    expect(refreshAccessToken).not.toHaveBeenCalled()
  })
})
