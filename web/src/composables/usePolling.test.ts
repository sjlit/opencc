import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent, h, KeepAlive, nextTick, ref } from 'vue'

import { usePolling, type PollingOptions } from './usePolling'

function mountPolling(
  task: () => Promise<void> | void,
  options: PollingOptions,
): { wrapper: ReturnType<typeof mount>; refresh: () => void } {
  let refreshFn: (() => void) | null = null
  const Wrapper = defineComponent({
    setup() {
      const { refresh } = usePolling(task, options)
      refreshFn = refresh
      return () => null
    },
  })
  const wrapper = mount(Wrapper)
  return {
    wrapper,
    refresh: () => refreshFn?.(),
  }
}

describe('usePolling', () => {
  const originalHidden = Object.getOwnPropertyDescriptor(document, 'hidden')
  let hidden = false

  beforeEach(() => {
    vi.useFakeTimers()
    hidden = false
    Object.defineProperty(document, 'hidden', {
      configurable: true,
      get: () => hidden,
    })
  })

  afterEach(() => {
    vi.useRealTimers()
    if (originalHidden) Object.defineProperty(document, 'hidden', originalHidden)
    else Reflect.deleteProperty(document, 'hidden')
  })

  it('runs immediately and polls serially until unmounted', async () => {
    const task = vi.fn().mockResolvedValue(undefined)
    const { wrapper } = mountPolling(task, { intervalMs: 1000 })
    await flushPromises()
    expect(task).toHaveBeenCalledTimes(1)

    await vi.advanceTimersByTimeAsync(1000)
    await flushPromises()
    expect(task).toHaveBeenCalledTimes(2)

    wrapper.unmount()
    await vi.advanceTimersByTimeAsync(5000)
    expect(task).toHaveBeenCalledTimes(2)
  })

  it('never overlaps slow requests and queues at most one follow-up', async () => {
    const resolvers: Array<() => void> = []
    const task = vi.fn(
      () =>
        new Promise<void>((resolve) => {
          resolvers.push(resolve)
        }),
    )
    const { wrapper } = mountPolling(task, { intervalMs: 1000 })
    await Promise.resolve()
    expect(task).toHaveBeenCalledTimes(1)

    await vi.advanceTimersByTimeAsync(5000)
    expect(task).toHaveBeenCalledTimes(1)

    resolvers[0]()
    await flushPromises()
    await vi.advanceTimersByTimeAsync(1000)
    expect(task).toHaveBeenCalledTimes(2)

    resolvers[1]()
    await flushPromises()
    wrapper.unmount()
  })

  it('pauses while hidden and refreshes immediately when visible again', async () => {
    hidden = true
    const task = vi.fn().mockResolvedValue(undefined)
    const { wrapper } = mountPolling(task, { intervalMs: 1000 })
    await flushPromises()
    expect(task).not.toHaveBeenCalled()

    hidden = false
    document.dispatchEvent(new Event('visibilitychange'))
    await flushPromises()
    expect(task).toHaveBeenCalledTimes(1)

    hidden = true
    document.dispatchEvent(new Event('visibilitychange'))
    await vi.advanceTimersByTimeAsync(5000)
    expect(task).toHaveBeenCalledTimes(1)

    hidden = false
    document.dispatchEvent(new Event('visibilitychange'))
    await flushPromises()
    expect(task).toHaveBeenCalledTimes(2)

    wrapper.unmount()
  })

  it('supports manual refresh and enabled guards', async () => {
    const task = vi.fn().mockResolvedValue(undefined)
    let enabled = false
    const { wrapper, refresh } = mountPolling(task, {
      intervalMs: 1000,
      enabled: () => enabled,
    })
    await flushPromises()
    expect(task).not.toHaveBeenCalled()

    refresh()
    await flushPromises()
    expect(task).not.toHaveBeenCalled()

    enabled = true
    refresh()
    await flushPromises()
    expect(task).toHaveBeenCalledTimes(1)

    await vi.advanceTimersByTimeAsync(1000)
    await flushPromises()
    expect(task).toHaveBeenCalledTimes(2)

    enabled = false
    await vi.advanceTimersByTimeAsync(1000)
    await flushPromises()
    expect(task).toHaveBeenCalledTimes(2)

    wrapper.unmount()
  })

  it('pauses while deactivated in KeepAlive and refreshes on reactivation', async () => {
    const task = vi.fn().mockResolvedValue(undefined)
    const showFirst = ref(true)
    const First = defineComponent({
      name: 'first',
      setup() {
        usePolling(task, { intervalMs: 1000 })
        return () => h('div', 'first')
      },
    })
    const Second = defineComponent({
      name: 'second',
      setup() {
        return () => h('div', 'second')
      },
    })
    const Root = defineComponent({
      setup() {
        return () =>
          h(KeepAlive, { include: ['first', 'second'] }, () => [
            showFirst.value ? h(First, { key: 'first' }) : h(Second, { key: 'second' }),
          ])
      },
    })
    const wrapper = mount(Root)
    await flushPromises()
    expect(task).toHaveBeenCalledTimes(1)

    await vi.advanceTimersByTimeAsync(1000)
    await flushPromises()
    expect(task).toHaveBeenCalledTimes(2)

    // 切走（停用）：缓存实例不再轮询。
    showFirst.value = false
    await nextTick()
    await vi.advanceTimersByTimeAsync(5000)
    await flushPromises()
    expect(task).toHaveBeenCalledTimes(2)

    // 切回：立即刷新一次并恢复轮询。
    showFirst.value = true
    await nextTick()
    await flushPromises()
    expect(task).toHaveBeenCalledTimes(3)

    await vi.advanceTimersByTimeAsync(1000)
    await flushPromises()
    expect(task).toHaveBeenCalledTimes(4)

    wrapper.unmount()
  })

  it('keeps polling when the task rejects', async () => {
    const task = vi.fn().mockRejectedValueOnce(new Error('network')).mockResolvedValue(undefined)
    const { wrapper } = mountPolling(task, { intervalMs: 1000 })
    await flushPromises()
    expect(task).toHaveBeenCalledTimes(1)

    await vi.advanceTimersByTimeAsync(1000)
    await flushPromises()
    expect(task).toHaveBeenCalledTimes(2)

    wrapper.unmount()
  })
})
