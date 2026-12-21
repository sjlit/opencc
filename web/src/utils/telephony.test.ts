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
