import type { AgentState, DeviceInfo } from '@/apis/types'
import { secondsSince } from '@/utils/format'

/** What the workspace shows right now. */
export type WorkbenchPhase =
  | 'ringing'
  | 'active'
  | 'wrap_up'
  | 'logged_out'
  | 'paused'
  | 'idle'

export interface WorkbenchCall {
  /** acd: delivered by a queue with a screen-pop context; device: only seen on the device (a direct call). */
  source: 'acd' | 'device'
  callId: string
  node: string
  queueName: string
  caller: string
  callee: string
  direction: string
  /** When the customer joined the queue. */
  enqueuedAt?: string
  /** When this agent's phone started ringing. */
  offeredAt: string
  answeredAt?: string
  connectedAt?: string
  /** How long the customer had waited when the call was offered to this agent. */
  waitSeconds: number
  held: boolean
  muted: boolean
}

export interface WorkbenchView {
  phase: WorkbenchPhase
  call: WorkbenchCall | null
  /** ACD state the phase was derived from, as far as it is known. */
  acdState: string
}

export interface WorkbenchInput {
  /** True while the self-scoped realtime channel is connected and initialised. */
  live: boolean
  agent: AgentState | null
  /** Last agent state returned by a REST call; only read while the channel is down. */
  restAgent: AgentState | null
  device: DeviceInfo | null
  userId: number
  /** A call whose ACD assignment just ended; the device may still report it for a moment. */
  endedCallId: string
  /**
   * Hold/mute the agent just asked for, keyed by call. FreeSWITCH applies it
   * asynchronously, so it is shown at once instead of after the next poll.
   */
  flags?: WorkbenchCallFlags
}

export interface WorkbenchCallFlags {
  callId: string
  held?: boolean
  muted?: boolean
}

function flagsFor(input: WorkbenchInput, callId: string): WorkbenchCallFlags | undefined {
  return input.flags?.callId === callId ? input.flags : undefined
}

/**
 * Derives what the workspace shows from the two sources it has. The realtime
 * channel is authoritative for ACD calls as soon as it is live; the polled
 * device state adds hold/mute flags and is the only source for direct calls
 * and while the channel is down.
 */
export function deriveWorkbenchView(input: WorkbenchInput): WorkbenchView {
  const agent = input.live ? input.agent : input.restAgent
  const device = input.device
  const deviceCall = device?.call
  const deviceOwned = device?.current_user?.user_id === input.userId
  // While live the realtime state is the freshest. Otherwise the polled device
  // is: an ACD login is a user bound to a device, so a device that is free or
  // logged in by someone else means this account is logged out, whatever a
  // stale REST response says.
  const acdState = input.live && agent
    ? agent.acd_state
    : device
      ? deviceOwned && device.current_user
        ? device.current_user.acd_state
        : 'logged_out'
      : (agent?.acd_state ?? 'logged_out')

  const assignment = input.live ? agent?.assignment : undefined
  if (assignment) {
    const flags = deviceCall?.call_id === assignment.call_id ? deviceCall : undefined
    return {
      phase: assignment.answered_at || assignment.connected_at ? 'active' : 'ringing',
      call: {
        source: 'acd',
        callId: assignment.call_id,
        node: assignment.node ?? '',
        queueName: assignment.queue_name,
        caller: assignment.caller ?? '',
        callee: assignment.callee ?? '',
        direction: assignment.direction ?? '',
        enqueuedAt: assignment.enqueued_at,
        offeredAt: assignment.offered_at,
        answeredAt: assignment.answered_at,
        connectedAt: assignment.connected_at,
        waitSeconds: assignment.wait_seconds ?? 0,
        held: flagsFor(input, assignment.call_id)?.held ?? Boolean(flags?.held),
        muted: flagsFor(input, assignment.call_id)?.muted ?? Boolean(flags?.muted),
      },
      acdState,
    }
  }

  if (
    deviceCall &&
    device &&
    device.state !== 'idle' &&
    device.state !== 'reserved' &&
    deviceCall.call_id !== input.endedCallId
  ) {
    const ringing = device.state === 'ringing'
    const pending = flagsFor(input, deviceCall.call_id)
    return {
      phase: ringing ? 'ringing' : 'active',
      call: {
        source: 'device',
        callId: deviceCall.call_id,
        node: deviceCall.node,
        queueName: '',
        caller: deviceCall.peer ?? '',
        callee: device.number,
        direction: deviceCall.direction ?? '',
        offeredAt: deviceCall.started_at,
        waitSeconds: 0,
        held: pending?.held ?? (device.state === 'held' || Boolean(deviceCall.held)),
        muted: pending?.muted ?? Boolean(deviceCall.muted),
      },
      acdState,
    }
  }

  const phase =
    acdState === 'wrap_up' || acdState === 'logged_out' || acdState === 'paused' ? acdState : 'idle'
  return { phase, call: null, acdState }
}

/** Seconds the customer has waited so far, including the ring at this agent. */
export function customerWaitSeconds(call: WorkbenchCall, now = Date.now()): number {
  if (call.source === 'device') return secondsSince(call.offeredAt, now)
  const ringEnd = call.answeredAt ? Date.parse(call.answeredAt) : now
  return call.waitSeconds + secondsSince(call.offeredAt, ringEnd)
}

/** Seconds since the call was answered; falls back to the connect time while the answer is unconfirmed. */
export function talkSeconds(call: WorkbenchCall, now = Date.now()): number {
  return secondsSince(call.answeredAt ?? call.connectedAt ?? call.offeredAt, now)
}
