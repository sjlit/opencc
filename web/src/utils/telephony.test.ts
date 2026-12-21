import { describe, expect, it } from 'vitest'

import {
  acdStateLabel,
  acdStateTagType,
  agentIsBusy,
  agentIsReady,
  callEndReasonLabel,
  callStateLabel,
  callStateTagType,
  deviceStateLabel,
  directionLabel,
  legRoleLabel,
  legStateLabel,
  monitorModeLabel,
  monitorStateLabel,
  monitorStateTagType,
  queueStrategyLabel,
  whisperSideLabel,
  cdrStateLabel,
  cdrStateTagType,
  queueResultLabel,
  queueResultTagType,
  flowRunStatusLabel,
  flowRunStatusTagType,
  trunkModeLabel,
  flowResultLabel,
} from './telephony'

describe('telephony labels', () => {
  it('labels agent states with tag types', () => {
    expect(acdStateLabel('available')).toBe('可用')
    expect(acdStateLabel('paused')).toBe('暂停')
    expect(acdStateLabel('wrap_up')).toBe('话后处理')
    expect(acdStateLabel('logged_out')).toBe('未登录')
    expect(acdStateLabel('custom')).toBe('custom')
    expect(acdStateLabel()).toBe('-')
    expect(acdStateTagType('available')).toBe('success')
    expect(acdStateTagType('paused')).toBe('warning')
    expect(acdStateTagType()).toBe('info')
  })

  it('distinguishes ready agents from busy and cooling-down agents', () => {
    const now = Date.parse('2026-12-21T10:00:00Z')
    const base = { acd_state: 'available', assignment: undefined }
    expect(agentIsReady(base, now)).toBe(true)
    expect(agentIsBusy(base)).toBe(false)

    const busy = {
      ...base,
      assignment: {
        queue_name: 'sales',
        call_id: 'c1',
        offered_at: '2026-12-21T09:59:50Z',
      },
    }
    expect(agentIsBusy(busy)).toBe(true)
    expect(agentIsReady(busy, now)).toBe(false)

    expect(
      agentIsReady(
        { ...base, wrap_up_until: '2026-12-21T10:00:10Z' },
        now,
      ),
    ).toBe(false)
    expect(
      agentIsReady(
        { ...base, wrap_up_until: '2026-12-21T09:59:50Z' },
        now,
      ),
    ).toBe(true)
    expect(
      agentIsReady(
        { ...base, next_eligible_at: '2026-12-21T10:01:00Z' },
        now,
      ),
    ).toBe(false)
    expect(agentIsReady({ ...base, acd_state: 'paused' }, now)).toBe(false)
    expect(agentIsReady({ ...base, acd_state: 'wrap_up' }, now)).toBe(false)
  })

  it('labels call and leg states', () => {
    expect(callStateLabel('bridged')).toBe('已桥接')
    expect(callStateTagType('ended')).toBe('info')
    expect(callStateTagType('ringing')).toBe('warning')
    expect(legStateLabel('answered')).toBe('已应答')
    expect(legRoleLabel('agent')).toBe('坐席')
    expect(directionLabel('inbound')).toBe('呼入')
    expect(directionLabel('outbound')).toBe('呼出')
    expect(callEndReasonLabel('no_answer')).toBe('无应答')
    expect(deviceStateLabel('talking')).toBe('通话中')
  })

  it('labels monitor states and modes', () => {
    expect(monitorStateLabel('active')).toBe('监听中')
    expect(monitorStateLabel('failed')).toBe('失败')
    expect(monitorStateTagType('failed')).toBe('danger')
    expect(monitorModeLabel('whisper')).toBe('耳语')
    expect(whisperSideLabel('peer')).toBe('仅对端')
    expect(queueStrategyLabel('round_robin')).toBe('轮询')
  })

  it('labels CDR, queue attempts, flow runs and trunks', () => {
    expect(cdrStateLabel('ended')).toBe('已结束')
    expect(cdrStateLabel('interrupted')).toBe('已中断')
    expect(cdrStateTagType('interrupted')).toBe('danger')
    expect(queueResultLabel('answered')).toBe('已接听')
    expect(queueResultLabel('overflow')).toBe('队列溢出')
    expect(queueResultTagType('timeout')).toBe('warning')
    expect(flowRunStatusLabel('handed_off')).toBe('已转交')
    expect(flowRunStatusTagType('completed')).toBe('success')
    expect(trunkModeLabel('remote_register')).toBe('外部网关注册到 FS')
    expect(flowResultLabel('@success')).toBe('成功')
    expect(flowResultLabel('1')).toBe('1')
  })
})
