import type { AgentState, CallInfo } from '@/apis/types'
import type { AgentTileData } from '@/components/AgentTile.vue'
import { secondsSince, secondsUntil } from '@/utils/format'
import { agentIsReady } from '@/utils/telephony'

/**
 * AgentState (+ 可选关联通话) -> AgentTile 展示模型。
 * 振铃由 assignment 未应答推导；冷却/未就绪为 available 但不可接单的兜底分类。
 */
export function toAgentTileData(
  agent: AgentState,
  nowMs: number,
  calls: Pick<CallInfo, 'call_id' | 'node' | 'caller'>[] = [],
): AgentTileData {
  const base = {
    name: agent.display_name || agent.username || `#${agent.user_id}`,
    device: agent.current_device_number,
    registered: agent.registered,
    elapsedSeconds: secondsSince(agent.state_since, nowMs),
  }
  if (agent.acd_state === 'logged_out') {
    return { ...base, state: 'logged_out', stateLabel: '未登录' }
  }
  const assignment = agent.assignment
  if (assignment) {
    const ringing = !assignment.answered_at
    const call = calls.find(
      (item) =>
        item.call_id === assignment.call_id && (!assignment.node || item.node === assignment.node),
    )
    return {
      ...base,
      state: ringing ? 'ringing' : 'busy',
      stateLabel: ringing ? '振铃中' : '通话中',
      callElapsedSeconds: secondsSince(assignment.answered_at ?? assignment.offered_at, nowMs),
      queueName: assignment.queue_name,
      caller: call?.caller,
    }
  }
  if (agent.acd_state === 'paused') {
    return { ...base, state: 'paused', stateLabel: '暂停', pauseReason: agent.pause_reason }
  }
  if (agent.acd_state === 'wrap_up') {
    return {
      ...base,
      state: 'wrap_up',
      stateLabel: '话后处理',
      wrapRemainingSeconds: secondsUntil(agent.wrap_up_until, nowMs),
    }
  }
  if (agentIsReady(agent, nowMs)) {
    return { ...base, state: 'available', stateLabel: '可用' }
  }
  const cooling = secondsUntil(agent.next_eligible_at, nowMs) > 0
  return { ...base, state: 'other', stateLabel: cooling ? '冷却中' : '未就绪' }
}
