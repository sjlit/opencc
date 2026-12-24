import { beforeEach, describe, expect, it, vi } from 'vitest'

vi.mock('./request', () => ({
  http: { get: vi.fn() },
}))

import { http } from './request'
import { listFlowVersionOptions, listUserOptions } from './options'

const getMock = http.get as unknown as ReturnType<typeof vi.fn>

describe('options API', () => {
  beforeEach(() => {
    getMock.mockReset()
  })

  it('loads all option pages and forwards filters', async () => {
    getMock
      .mockResolvedValueOnce({
        items: [{ value: 1, label: 'a', enabled: true, acd_enabled: true, role_id: 2, role: { id: 2, code: 'agent', name: '坐席' }, username: 'a' }],
        total: 2,
        limit: 1,
      })
      .mockResolvedValueOnce({
        items: [{ value: 2, label: 'b', enabled: true, acd_enabled: true, role_id: 2, role: { id: 2, code: 'agent', name: '坐席' }, username: 'b' }],
        total: 2,
        limit: 1,
      })
    const items = await listUserOptions({ q: ' a ', role_id: 2, limit: 1 })
    expect(items.map((item) => item.value)).toEqual([1, 2])
    expect(getMock).toHaveBeenNthCalledWith(1, '/users/options', {
      params: { q: 'a', role_id: 2, limit: 1, offset: 0 },
    })
    expect(getMock).toHaveBeenNthCalledWith(2, '/users/options', {
      params: { q: 'a', role_id: 2, limit: 1, offset: 1 },
    })
  })

  it('loads every flow version page', async () => {
    getMock
      .mockResolvedValueOnce({
        items: [{ value: 2, label: 'v2', enabled: true, version: 2, active: true }],
        total: 2,
        limit: 1,
      })
      .mockResolvedValueOnce({
        items: [{ value: 1, label: 'v1', enabled: true, version: 1, active: false }],
        total: 2,
        limit: 1,
      })
    const items = await listFlowVersionOptions('main', { limit: 1 })
    expect(items.map((item) => item.version)).toEqual([2, 1])
  })
})
