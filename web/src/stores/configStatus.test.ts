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
    device_count: 0,
    inbound_route_count: 0,
    trunk_count: 0,
    outbound_route_count: 0,
    queue_count: 0,
    last_error: '',
    consecutive_failures: 0,
    stale: false,
    recovery_pending: false,
    recovery_base_generation: 0,
    last_recovery_error: '',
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

  it('polls while a reload is pending and stops after recovery', async () => {
    getConfigStatusMock
      .mockResolvedValueOnce(status({ stale: true, last_error: 'reload failed' }))
      .mockResolvedValueOnce(status())
    const store = useConfigStatusStore()
    store.start()
    await vi.waitFor(() => expect(store.status?.stale).toBe(true))
    expect(store.needsAttention).toBe(true)
    expect(store.polling).toBe(true)

    await vi.advanceTimersByTimeAsync(2000)
    await vi.waitFor(() => expect(getConfigStatusMock).toHaveBeenCalledTimes(2))
    expect(store.status?.stale).toBe(false)
    expect(store.needsAttention).toBe(false)
    expect(store.polling).toBe(false)
    store.stop()
  })

  it('marks pending on applied-but-not-reloaded writes', async () => {
    getConfigStatusMock.mockResolvedValue(status({ recovery_pending: true }))
    const store = useConfigStatusStore()
    store.markPending()
    expect(store.pending).toBe(true)
    await vi.waitFor(() => expect(getConfigStatusMock).toHaveBeenCalledTimes(1))
    expect(store.needsAttention).toBe(true)
    expect(store.polling).toBe(true)
    store.stop()
  })

  it('surfaces status fetch errors and keeps polling when marked pending', async () => {
    getConfigStatusMock.mockRejectedValueOnce(new Error('offline'))
    const store = useConfigStatusStore()
    store.markPending()
    await vi.waitFor(() => expect(store.error).toBeTruthy())
    expect(store.needsAttention).toBe(true)
    expect(store.pending).toBe(true)
    expect(store.polling).toBe(true)
    store.stop()
  })
})
