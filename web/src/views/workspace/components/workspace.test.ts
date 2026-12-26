import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { ApiError } from '@/apis/request'
import type { AgentState, DeviceInfo, DispositionCode } from '@/apis/types'
import type { WorkbenchCall, WorkbenchPhase } from '../workbenchState'
import CallPanel from './CallPanel.vue'
import IncomingCall from './IncomingCall.vue'
import StatusBar from './StatusBar.vue'
import WrapUpPanel from './WrapUpPanel.vue'

const mocks = vi.hoisted(() => ({
  listOwnDispositionCodes: vi.fn(),
  ownAgentWrapUp: vi.fn(),
}))

vi.mock('@/apis/workbench', () => ({
  listOwnDispositionCodes: mocks.listOwnDispositionCodes,
  ownAgentWrapUp: mocks.ownAgentWrapUp,
}))

// Minimal stand-ins so the assertions can stay on text and native clicks.
const stubs = {
  ElDialog: { template: '<div><slot /><slot name="footer" /></div>' },
  ElCard: { template: '<div><slot /></div>' },
  ElButton: { template: '<button><slot /></button>' },
  ElTag: { template: '<span><slot /></span>' },
  ElIcon: { template: '<i><slot /></i>' },
  ElTooltip: { template: '<div><slot /></div>' },
  ElAlert: { props: ['title'], template: '<div class="alert">{{ title }}</div>' },
  ElForm: { template: '<form><slot /></form>' },
  ElFormItem: { props: ['label'], template: '<label><span>{{ label }}</span><slot /></label>' },
  ElSelect: {
    props: ['modelValue'],
    emits: ['update:modelValue'],
    template:
      '<select :value="modelValue" @change="$emit(\'update:modelValue\', $event.target.value)"><slot /></select>',
  },
  ElOption: { props: ['value', 'label'], template: '<option :value="value">{{ label }}</option>' },
  ElInput: {
    props: ['modelValue'],
    emits: ['update:modelValue'],
    template:
      '<textarea :value="modelValue" @input="$emit(\'update:modelValue\', $event.target.value)" />',
  },
}

const NOW = Date.parse('2026-12-26T10:00:00Z')

const call: WorkbenchCall = {
  source: 'acd',
  callId: 'call-1',
  node: 'fs1',
  queueName: 'sales',
  caller: '13800138000',
  callee: '9999',
  direction: 'inbound',
  enqueuedAt: '2026-12-26T09:59:00Z',
  offeredAt: '2026-12-26T09:59:30Z',
  answeredAt: '2026-12-26T09:59:40Z',
  waitSeconds: 30,
  held: false,
  muted: false,
}

const agent = (overrides: Partial<AgentState> = {}): AgentState => ({
  user_id: 7,
  domain: 'test.local',
  username: '1002',
  display_name: '小王',
  acd_state: 'available',
  current_device_number: '1002',
  ...overrides,
})

const codes: DispositionCode[] = [
  { id: 1, queue_name: 'sales', code: 'sold', label: '成交', require_note: false, enabled: true, sort: 0, revision: 1 },
  { id: 2, queue_name: 'sales', code: 'callback', label: '回访', require_note: true, enabled: true, sort: 1, revision: 1 },
]

function buttonByText(wrapper: ReturnType<typeof mount>, text: string) {
  const button = wrapper.findAll('button').find((item) => item.text() === text)
  if (!button) throw new Error(`button "${text}" not found`)
  return button
}

describe('workspace components', () => {
  beforeEach(() => {
    mocks.listOwnDispositionCodes.mockReset()
    mocks.ownAgentWrapUp.mockReset()
    vi.restoreAllMocks()
  })

  it('IncomingCall shows who is calling and answers or rejects', async () => {
    const wrapper = mount(IncomingCall, {
      props: { call: { ...call, answeredAt: undefined }, now: NOW, busy: false },
      global: { stubs },
    })
    expect(wrapper.text()).toContain('13800138000')
    expect(wrapper.text()).toContain('sales')
    // 30s in the queue plus the 30s the agent's phone has been ringing.
    expect(wrapper.text()).toContain('客户已等待 01:00')

    await buttonByText(wrapper, '拒接').trigger('click')
    await buttonByText(wrapper, '接听').trigger('click')
    expect(wrapper.emitted('reject')).toHaveLength(1)
    expect(wrapper.emitted('answer')).toHaveLength(1)
  })

  it('CallPanel tracks the call and forwards each action', async () => {
    const wrapper = mount(CallPanel, { props: { call, now: NOW, busy: false }, global: { stubs } })
    expect(wrapper.text()).toContain('13800138000')
    expect(wrapper.text()).toContain('00:20')

    await buttonByText(wrapper, '保持').trigger('click')
    await buttonByText(wrapper, '静音').trigger('click')
    await buttonByText(wrapper, '转接').trigger('click')
    await buttonByText(wrapper, '挂断').trigger('click')
    expect(wrapper.emitted('toggle-hold')).toHaveLength(1)
    expect(wrapper.emitted('toggle-mute')).toHaveLength(1)
    expect(wrapper.emitted('transfer')).toHaveLength(1)
    expect(wrapper.emitted('hangup')).toHaveLength(1)

    await wrapper.setProps({ call: { ...call, held: true, muted: true } })
    expect(wrapper.text()).toContain('取消保持')
    expect(wrapper.text()).toContain('取消静音')
    expect(wrapper.text()).toContain('对方已保持')
  })

  it('CallPanel opens a keypad that sends one digit per key', async () => {
    const wrapper = mount(CallPanel, { props: { call, now: NOW, busy: false }, global: { stubs } })
    expect(wrapper.text()).not.toContain('按键将发送给对方')

    await buttonByText(wrapper, '按键').trigger('click')
    expect(wrapper.text()).toContain('按键将发送给对方')
    await buttonByText(wrapper, '5').trigger('click')
    await buttonByText(wrapper, '*').trigger('click')
    expect(wrapper.emitted('dtmf')).toEqual([['5'], ['*']])
    expect(wrapper.text()).toContain('5*')

    // A new call starts with an empty keypad.
    await wrapper.setProps({ call: { ...call, callId: 'call-2' } })
    expect(wrapper.text()).not.toContain('按键将发送给对方')
    await buttonByText(wrapper, '按键').trigger('click')
    expect(wrapper.text()).toContain('按键将发送给对方')
  })

  it('StatusBar exposes the state-specific action', async () => {
    const registeredDevice: DeviceInfo = {
      number: '1002',
      state: 'idle',
      registration: { registered: true },
    }
    const mountBar = (phase: WorkbenchPhase, overrides: Partial<AgentState> = {}, device: DeviceInfo = registeredDevice) =>
      mount(StatusBar, {
        props: {
          agent: agent(overrides),
          acdState: overrides.acd_state ?? 'available',
          device,
          phase,
          live: true,
          now: NOW,
          busy: false,
          notify: 'granted',
        },
        global: { stubs },
      })

    const ready = mountBar('idle')
    expect(ready.text()).toContain('可用')
    expect(ready.text()).toContain('实时')
    expect(ready.text()).toContain('已注册')
    await buttonByText(ready, '暂停').trigger('click')
    expect(ready.emitted('pause')).toHaveLength(1)

    const paused = mountBar('paused', { acd_state: 'paused', pause_reason: 'meeting' })
    expect(paused.text()).toContain('原因：meeting')
    await buttonByText(paused, '恢复接单').trigger('click')
    expect(paused.emitted('resume')).toHaveLength(1)

    const wrapUp = mountBar('wrap_up', { acd_state: 'wrap_up', wrap_up_until: '2026-12-26T10:00:30Z' })
    expect(wrapUp.text()).toContain('剩余 00:30')
    await buttonByText(wrapUp, '完成话后').trigger('click')
    expect(wrapUp.emitted('finish-wrap-up')).toHaveLength(1)

    const loggedOut = mountBar('logged_out', { acd_state: 'logged_out' })
    await buttonByText(loggedOut, '登录坐席').trigger('click')
    expect(loggedOut.emitted('login')).toHaveLength(1)
  })

  it('StatusBar falls back to the polled device and flags an unregistered phone', () => {
    const wrapper = mount(StatusBar, {
      props: {
        agent: null,
        acdState: 'available',
        device: { number: '1002', state: 'idle', registration: { registered: false } } satisfies DeviceInfo,
        phase: 'idle',
        live: false,
        now: NOW,
        busy: false,
        notify: 'ask',
      },
      global: { stubs },
    })
    expect(wrapper.text()).toContain('轮询')
    expect(wrapper.text()).toContain('未注册')
    expect(buttonByText(wrapper, '开启来电通知')).toBeTruthy()
  })

  it('WrapUpPanel offers the codes of the call queue and enforces its rules', async () => {
    mocks.listOwnDispositionCodes.mockResolvedValue({ items: codes, total: codes.length })
    const inWrapUp = agent({
      acd_state: 'wrap_up',
      wrap_up_call_id: 'call-1',
      wrap_up_queue_name: 'sales',
      wrap_up_until: '2026-12-26T10:00:45Z',
    })
    const wrapper = mount(WrapUpPanel, {
      props: { agent: inWrapUp, now: NOW, busy: false },
      global: { stubs },
    })
    await flushPromises()
    expect(mocks.listOwnDispositionCodes).toHaveBeenCalledWith('sales')
    expect(wrapper.text()).toContain('剩余 00:45')
    expect(wrapper.findAll('option').map((option) => option.text())).toEqual(['成交（sold）', '回访（callback）'])

    // A code that requires a note cannot be submitted without one.
    await wrapper.find('select').setValue('callback')
    await buttonByText(wrapper, '完成话后').trigger('click')
    expect(wrapper.text()).toContain('该结果码需要填写备注')
    expect(mocks.ownAgentWrapUp).not.toHaveBeenCalled()

    const finished = agent({ ...inWrapUp, acd_state: 'available', wrap_up_call_id: undefined })
    mocks.ownAgentWrapUp.mockResolvedValue({ result: 'wrap_up_finished', agent: finished })
    await wrapper.find('textarea').setValue('周二回访')
    await buttonByText(wrapper, '完成话后').trigger('click')
    await flushPromises()
    expect(mocks.ownAgentWrapUp).toHaveBeenCalledWith({ code: 'callback', note: '周二回访', finish: true })
    expect(wrapper.emitted('saved')?.[0]).toEqual([finished])

    // "仅保存" keeps the wrap-up running.
    mocks.ownAgentWrapUp.mockResolvedValue({ result: 'wrap_up_recorded', agent: inWrapUp })
    await buttonByText(wrapper, '仅保存').trigger('click')
    await flushPromises()
    expect(mocks.ownAgentWrapUp).toHaveBeenLastCalledWith({ code: undefined, note: undefined, finish: false })
  })

  it('WrapUpPanel surfaces a queue that requires a code', async () => {
    mocks.listOwnDispositionCodes.mockResolvedValue({ items: codes, total: codes.length })
    mocks.ownAgentWrapUp.mockRejectedValue(new ApiError(400, { code: 'DISPOSITION_REQUIRED' }))
    const wrapper = mount(WrapUpPanel, {
      props: { agent: agent({ acd_state: 'wrap_up', wrap_up_call_id: 'call-1', wrap_up_queue_name: 'sales' }), now: NOW },
      global: { stubs },
    })
    await flushPromises()
    await buttonByText(wrapper, '完成话后').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('该队列要求选择结果码')
    expect(wrapper.emitted('saved')).toBeUndefined()
  })
})
