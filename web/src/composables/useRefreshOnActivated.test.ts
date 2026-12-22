import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { defineComponent, h, KeepAlive, nextTick, ref } from 'vue'

import { useRefreshOnActivated } from './useRefreshOnActivated'

function mountKeepAlive(task: () => Promise<void> | void) {
  const showFirst = ref(true)
  const First = defineComponent({
    name: 'first',
    setup() {
      useRefreshOnActivated(task)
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
    toggle: async () => {
      showFirst.value = !showFirst.value
      await nextTick()
    },
  }
}

describe('useRefreshOnActivated', () => {
  it('skips the first activation after mount and refreshes on later reactivations', async () => {
    const task = vi.fn().mockResolvedValue(undefined)
    const { wrapper, toggle } = mountKeepAlive(task)
    await nextTick()
    // 首次挂载后的激活不重复拉数据（页面已在 onMounted 拉过）。
    expect(task).not.toHaveBeenCalled()

    await toggle()
    await toggle()
    expect(task).toHaveBeenCalledTimes(1)

    await toggle()
    await toggle()
    expect(task).toHaveBeenCalledTimes(2)

    wrapper.unmount()
  })
})
