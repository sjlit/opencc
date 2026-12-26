import { describe, expect, it } from 'vitest'

import type { AgentState, DeviceCall, DeviceInfo } from '@/apis/types'
import { customerWaitSeconds, deriveWorkbenchView, talkSeconds, type WorkbenchInput } from './workbenchState'

const NOW = Date.parse('2026-12-26T10:00:00Z')
const OFFERED_AT = '2026-12-26T09:59:30Z'
const ANSWERED_AT = '2026-12-26T09:59:40Z'

function agent(overrides: Partial<AgentState> = {}): AgentState {
  return {
    user_id: 7,
    domain: 'test.local',
    acd_state: 'available',
    current_device_number: '1002',
    ...overrides,
  }
}

function device(overrides: Partial<DeviceInfo> = {}): DeviceInfo {
  return {
    number: '1002',
    state: 'idle',
    registration: { registered: true },
    current_user: { user_id: 7, acd_state: 'available' },
    ...overrides,
  }
}

function input(overrides: Partial<WorkbenchInput> = {}): WorkbenchInput {
  return { live: true, agent: null, restAgent: null, device: null, userId: 7, endedCallId: '', ...overrides }
}

const ringingAgent = () =>
  agent({
    assignment: {
      queue_name: 'sales',
      call_id: 'call-1',
      node: 'fs1',
      offered_at: OFFERED_AT,
      enqueued_at: '2026-12-26T09:59:00Z',
      wait_seconds: 30,
      caller: '13800138000',
      direction: 'inbound',
    },
  })

const activeDevice = (
  callId = 'call-1',
  flags: Partial<DeviceCall> = {},
  state = 'talking',
) =>
  device({
    state,
    call: {
      call_id: callId,
      node: 'fs1',
      state: 'bridged',
      leg_id: 'leg-a',
      started_at: OFFERED_AT,
      peer: '13800138000',
      ...flags,
    },
  })

describe('deriveWorkbenchView', () => {
  it('pops an ACD call with the caller and the wait while it rings', () => {
    const view = deriveWorkbenchView(input({ agent: ringingAgent() }))
    expect(view.phase).toBe('ringing')
    expect(view.acdState).toBe('available')
    expect(view.call).toMatchObject({
      source: 'acd',
      callId: 'call-1',
      queueName: 'sales',
      caller: '13800138000',
      waitSeconds: 30,
      held: false,
      muted: false,
    })
  })

  it('moves to active once answered and takes hold/mute from the polled device', () => {
    const assignment = { ...ringingAgent().assignment!, answered_at: ANSWERED_AT, connected_at: ANSWERED_AT }
    const view = deriveWorkbenchView(
      input({ agent: agent({ assignment }), device: activeDevice('call-1', { held: true, muted: true }) }),
    )
    expect(view.phase).toBe('active')
    expect(view.call).toMatchObject({ answeredAt: ANSWERED_AT, held: true, muted: true })
  })

  it('ignores device flags that belong to another call', () => {
    const assignment = { ...ringingAgent().assignment!, answered_at: ANSWERED_AT }
    const view = deriveWorkbenchView(input({ agent: agent({ assignment }), device: activeDevice('call-9', { held: true }) }))
    expect(view.call).toMatchObject({ callId: 'call-1', held: false, muted: false })
  })

  it('shows a requested hold/mute at once, until the poll says otherwise', () => {
    const assignment = { ...ringingAgent().assignment!, answered_at: ANSWERED_AT }
    // Not applied on the device yet: the agent's request is what is shown.
    const requested = deriveWorkbenchView(
      input({ agent: agent({ assignment }), device: activeDevice(), flags: { callId: 'call-1', held: true } }),
    )
    expect(requested.call).toMatchObject({ held: true, muted: false })
    // A request for another call does not leak in.
    const other = deriveWorkbenchView(
      input({ agent: agent({ assignment }), device: activeDevice(), flags: { callId: 'call-9', held: true } }),
    )
    expect(other.call).toMatchObject({ held: false })
  })

  it('falls back to idle after an ACD call while the device still reports it', () => {
    const view = deriveWorkbenchView(
      input({ agent: agent(), device: activeDevice('call-1'), endedCallId: 'call-1' }),
    )
    expect(view.phase).toBe('idle')
    expect(view.call).toBeNull()
  })

  it('shows a call that only the device knows about, such as a direct call', () => {
    const view = deriveWorkbenchView(
      input({ agent: agent(), device: activeDevice('call-direct', { direction: 'inbound' }) }),
    )
    expect(view.phase).toBe('active')
    expect(view.call).toMatchObject({
      source: 'device',
      callId: 'call-direct',
      queueName: '',
      caller: '13800138000',
      callee: '1002',
    })
  })

  it('treats a reserved or idle device as having no call', () => {
    const reserved = device({
      state: 'reserved',
      call: { call_id: 'call-1', node: 'fs1', state: 'reserved', leg_id: '', started_at: OFFERED_AT },
    })
    expect(deriveWorkbenchView(input({ device: reserved })).call).toBeNull()
    expect(deriveWorkbenchView(input({ device: device() })).call).toBeNull()
  })

  it('rings for a device that is ringing without an ACD assignment', () => {
    const view = deriveWorkbenchView(input({ agent: agent(), device: activeDevice('call-x', {}, 'ringing') }))
    expect(view.phase).toBe('ringing')
    expect(view.call?.source).toBe('device')
  })

  it('derives wrap-up and paused phases from the live agent', () => {
    expect(deriveWorkbenchView(input({ agent: agent({ acd_state: 'wrap_up' }) })).phase).toBe('wrap_up')
    expect(deriveWorkbenchView(input({ agent: agent({ acd_state: 'paused' }) })).phase).toBe('paused')
    expect(deriveWorkbenchView(input({ agent: agent({ acd_state: 'logged_out' }) })).phase).toBe('logged_out')
  })

  it('trusts the polled device over stale REST state while the channel is down', () => {
    const stale = agent({ acd_state: 'available' })
    expect(deriveWorkbenchView(input({ live: false, restAgent: stale, device: null })).phase).toBe('idle')
    expect(
      deriveWorkbenchView(
        input({
          live: false,
          restAgent: stale,
          device: device({ current_user: { user_id: 8, acd_state: 'available' } }),
        }),
      ).phase,
    ).toBe('logged_out')
    expect(
      deriveWorkbenchView(
        input({
          live: false,
          restAgent: stale,
          device: device({ current_user: { user_id: 7, acd_state: 'wrap_up' } }),
        }),
      ),
    ).toMatchObject({ phase: 'wrap_up', acdState: 'wrap_up' })
  })
})

describe('workbench timers', () => {
  const acdCall = {
    source: 'acd' as const,
    callId: 'call-1',
    node: 'fs1',
    queueName: 'sales',
    caller: '13800138000',
    callee: '9999',
    direction: 'inbound',
    offeredAt: OFFERED_AT,
    waitSeconds: 30,
    held: false,
    muted: false,
  }

  it('adds the ring to the wait the customer already had', () => {
    expect(customerWaitSeconds(acdCall, NOW)).toBe(60)
    expect(customerWaitSeconds({ ...acdCall, answeredAt: ANSWERED_AT }, NOW)).toBe(40)
  })

  it('counts a direct call from the moment the device started ringing', () => {
    const direct = { ...acdCall, source: 'device' as const, waitSeconds: 0 }
    expect(customerWaitSeconds(direct, NOW)).toBe(30)
  })

  it('measures talk time from the answer', () => {
    expect(talkSeconds({ ...acdCall, answeredAt: ANSWERED_AT }, NOW)).toBe(20)
    expect(talkSeconds(acdCall, NOW)).toBe(30)
  })
})
