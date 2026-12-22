import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { defineComponent, h, KeepAlive, nextTick, ref, type Ref } from 'vue'

import { useNow } from './useNow'

function mountKeepAlive() {
  const showFirst = ref(true)
  let nowRef: Ref<number> | null = null
  const First = defineComponent({
    name: 'first',
    setup() {
      nowRef = useNow(1000)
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
  return {
    wrapper,
    now: () => nowRef?.value ?? -1,
    toggle: async () => {
      showFirst.value = !showFirst.value
      await nextTick()
    },
  }
}

describe('useNow', () => {
  beforeEach(() => {
    vi.useFakeTimers()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('ticks while active, freezes while deactivated, and jumps to current time on reactivation', async () => {
    const { wrapper, now, toggle } = mountKeepAlive()
    const t0 = now()
    expect(t0).toBeGreaterThan(0)

    await vi.advanceTimersByTimeAsync(2000)
    expect(now()).toBe(t0 + 2000)

    // 停用（切走页签）：时钟冻结，不再推进。
    await toggle()
    const frozen = now()
    await vi.advanceTimersByTimeAsync(5000)
    expect(now()).toBe(frozen)

    // 重新激活：立即跳到当前时间，并恢复走时。
    await toggle()
    expect(now()).toBe(t0 + 7000)
    await vi.advanceTimersByTimeAsync(1000)
    expect(now()).toBe(t0 + 8000)

    wrapper.unmount()
  })
})
