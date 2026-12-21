import { describe, expect, it } from 'vitest'

import {
  acdStateLabel,
  acdStateTagType,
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
})
