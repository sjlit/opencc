import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

vi.mock('@/apis/system', () => ({
  getConfigStatus: vi.fn(),
}))

import { getConfigStatus } from '@/apis/system'
import type { ConfigStatus } from '@/apis/types'
import { useConfigStatusStore } from './configStatus'

const getConfigStatusMock = getConfigStatus as unknown as ReturnType<typeof vi.fn>

function status(overrides: Partial<ConfigStatus> = {}): ConfigStatus {
  return {
    generation: 1,
    routing_generation: 1,
    queues_applied_generation: 1,
    gateways_applied_generation: 1,
    pending: false,
    device_count: 0,
    inbound_route_count: 0,
    trunk_count: 0,
    outbound_route_count: 0,
    queue_count: 0,
    last_error: '',
    consecutive_failures: 0,
    ...overrides,
  }
}

describe('config status store', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    getConfigStatusMock.mockReset()
    vi.useFakeTimers()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('polls while configuration is pending and stops after convergence', async () => {
    getConfigStatusMock
      .mockResolvedValueOnce(status({ pending: true, last_error: 'database is down' }))
      .mockResolvedValueOnce(status())
    const store = useConfigStatusStore()
    store.start()
    await vi.waitFor(() => expect(store.status?.pending).toBe(true))
    expect(store.needsAttention).toBe(true)
    expect(store.polling).toBe(true)

    await vi.advanceTimersByTimeAsync(2000)
    await vi.waitFor(() => expect(getConfigStatusMock).toHaveBeenCalledTimes(2))
    expect(store.status?.pending).toBe(false)
    expect(store.needsAttention).toBe(false)
    expect(store.polling).toBe(false)
    store.stop()
  })

  it('surfaces status fetch errors and keeps polling', async () => {
    getConfigStatusMock.mockRejectedValueOnce(new Error('offline'))
    const store = useConfigStatusStore()
    store.start()
    await vi.waitFor(() => expect(store.error).toBeTruthy())
    expect(store.needsAttention).toBe(true)
    expect(store.polling).toBe(true)
    store.stop()
  })
})
