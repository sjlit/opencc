import { beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import ElementPlus from 'element-plus'
import { nextTick } from 'vue'

import type { FlowKindInfo, FlowKindsLimits } from '@/apis/types'
import { useFlowEditorStore } from '@/stores/flowEditor'
import FlowSettingsPanel from './FlowSettingsPanel.vue'
import NodePropertyPanel from './NodePropertyPanel.vue'

vi.mock('@/apis/flows', () => ({
  listFlows: vi.fn().mockResolvedValue({ flows: [] }),
}))
vi.mock('@/apis/queues', () => ({
  listQueues: vi.fn().mockResolvedValue({ queues: [] }),
}))

const kinds: FlowKindInfo[] = [
  {
    name: 'playback',
    ends_run: false,
    takes_input: false,
    outcomes: [
      { value: '@success', failure: false },
      { value: '@error', failure: true },
    ],
    fields: [
      { name: 'sound', type: 'string', required: true, template: true },
      { name: 'timeout_seconds', type: 'seconds', min: 1, max: 300, default: 60 },
    ],
  },
  { name: 'hangup', ends_run: true, takes_input: false, outcomes: [], fields: [] },
]
const limits: FlowKindsLimits = {
  max_nodes: 500,
  max_exports: 30,
  node_id_pattern: '^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$',
  call_attributes: ['call.caller_number'],
}

function setupStore() {
  const store = useFlowEditorStore()
  store.setKinds(kinds, limits)
  store.loadFromDefinition({
    id: 'x',
    name: 'support',
    start: 'play',
    fallback: 'bye',
    nodes: [
      {
        id: 'play',
        title: '欢迎语',
        runnable: 'playback',
        arguments: { sound: 'spec/welcome.wav' },
        transitions: [{ result: '@success', next: 'bye' }],
      },
      { id: 'bye', runnable: 'hangup' },
    ],
  })
  return store
}

function mountWithPlugins(component: object) {
  return mount(component, {
    global: { plugins: [ElementPlus] },
  })
}

describe('flow editor panels', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  it('renders node properties and edits fields', async () => {
    const store = setupStore()
    store.selectNode('play')
    const wrapper = mountWithPlugins(NodePropertyPanel)
    await nextTick()
    expect(wrapper.text()).toContain('播放语音')
    expect(wrapper.text()).toContain('提示音')
    expect(wrapper.text()).toContain('@success')
    wrapper.unmount()
  })

  it('renders edge properties for a transition', async () => {
    const store = setupStore()
    store.selectEdge({ nodeId: 'play', result: '@success' })
    const wrapper = mountWithPlugins(NodePropertyPanel)
    await nextTick()
    expect(wrapper.text()).toContain('连线属性')
    expect(wrapper.text()).toContain('@success')
    wrapper.unmount()
  })

  it('renders flow settings with start, fallback and variables', async () => {
    setupStore()
    const wrapper = mountWithPlugins(FlowSettingsPanel)
    await nextTick()
    expect(wrapper.text()).toContain('流程名称')
    expect(wrapper.text()).toContain('入口节点')
    expect(wrapper.text()).toContain('兜底节点')
    expect(wrapper.text()).toContain('流程变量')
    wrapper.unmount()
  })
})
