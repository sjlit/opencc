import { beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import { nextTick } from 'vue'

import type { FlowKindInfo } from '@/apis/types'
import { toEditableFlow } from './graph'
import FlowCanvas from './FlowCanvas.vue'

class ResizeObserverStub {
  observe(): void {}
  unobserve(): void {}
  disconnect(): void {}
}

const kinds: Record<string, FlowKindInfo> = {
  playback: {
    name: 'playback',
    ends_run: false,
    takes_input: false,
    outcomes: [
      { value: '@success', failure: false },
      { value: '@error', failure: true },
    ],
    fields: [{ name: 'sound', type: 'string', required: true }],
  },
  hangup: { name: 'hangup', ends_run: true, takes_input: false, outcomes: [], fields: [] },
}

const flow = toEditableFlow({
  id: 'x',
  name: 'x',
  start: 'play',
  nodes: [
    {
      id: 'play',
      title: '欢迎语',
      runnable: 'playback',
      arguments: { sound: 'a.wav' },
      transitions: [{ result: '@success', next: 'bye' }],
    },
    { id: 'bye', runnable: 'hangup' },
  ],
})

describe('FlowCanvas', () => {
  beforeEach(() => {
    vi.stubGlobal('ResizeObserver', ResizeObserverStub)
    vi.stubGlobal('DOMMatrixReadOnly', class { m22 = 1 })
    if (!window.matchMedia) {
      vi.stubGlobal('matchMedia', () => ({
        matches: false,
        addListener: () => undefined,
        removeListener: () => undefined,
        addEventListener: () => undefined,
        removeEventListener: () => undefined,
      }))
    }
  })

  it('renders nodes, titles and outcome handles', async () => {
    const wrapper = mount(FlowCanvas, {
      props: {
        flow,
        layout: { nodes: { play: { x: 10, y: 20 }, bye: { x: 300, y: 20 } } },
        kinds,
        errorIssues: [],
        warningIssues: [],
      },
      attachTo: document.body,
      global: { plugins: [createPinia()] },
    })
    await nextTick()
    await nextTick()
    expect(wrapper.text()).toContain('欢迎语')
    expect(wrapper.text()).toContain('@success')
    expect(wrapper.text()).toContain('流程在此结束')
    wrapper.unmount()
  })
})
