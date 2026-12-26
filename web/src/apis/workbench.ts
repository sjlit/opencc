import { http } from './request'
import type {
  AgentActionResponse,
  AgentState,
  ConsultResponse,
  ConsultView,
  DeviceInfo,
  DispositionCodesResponse,
  WrapUpRequest,
} from './types'

// Self-service endpoints of the agent workspace. They act on the account's
// current or primary device and need no permission code.

export function getOwnDevice(): Promise<DeviceInfo> {
  return http.get<DeviceInfo>('/me/device')
}

export function ownAgentLogin(deviceNumber?: string): Promise<AgentActionResponse> {
  const number = (deviceNumber ?? '').trim()
  return http.post<AgentActionResponse>('/me/agent/login', number ? { device_number: number } : undefined)
}

export function ownAgentLogout(): Promise<AgentActionResponse> {
  return http.post<AgentActionResponse>('/me/agent/logout')
}

export function ownAgentPause(reason?: string): Promise<AgentActionResponse> {
  const trimmed = (reason ?? '').trim()
  return http.post<AgentActionResponse>('/me/agent/pause', undefined, {
    params: trimmed ? { reason: trimmed } : undefined,
  })
}

export function ownAgentResume(): Promise<AgentActionResponse> {
  return http.post<AgentActionResponse>('/me/agent/resume')
}

/** Files a disposition for the latest call and ends the wrap-up unless finish is false. */
export function ownAgentWrapUp(body: WrapUpRequest): Promise<AgentActionResponse> {
  return http.post<AgentActionResponse>('/me/agent/wrap-up', body)
}

/** Ends the wrap-up without recording anything new. */
export function ownAgentWrapUpDone(): Promise<AgentActionResponse> {
  return http.post<AgentActionResponse>('/me/agent/wrap-up/done')
}

/** Enabled disposition codes offered to a queue (its own plus domain-wide ones). */
export async function listOwnDispositionCodes(queueName?: string): Promise<DispositionCodesResponse> {
  const queue = (queueName ?? '').trim()
  const data = await http.get<DispositionCodesResponse>('/me/disposition-codes', {
    params: queue ? { queue_name: queue } : undefined,
  })
  return { items: data.items ?? [], total: data.total ?? 0 }
}

export async function answerOwnDevice(): Promise<void> {
  await http.post('/me/device/answer')
}

export async function hangupOwnDevice(cause?: string): Promise<void> {
  await http.post('/me/device/hangup', undefined, { params: cause ? { cause } : undefined })
}

/**
 * Drops only the agent's own leg and leaves the call up. Rejecting an ACD
 * offer this way sends the caller back to the queue.
 */
export async function rejectOwnDevice(): Promise<void> {
  await http.post('/me/device/hangup', undefined, {
    params: { scope: 'leg', cause: 'CALL_REJECTED' },
  })
}

export async function holdOwnDevice(): Promise<void> {
  await http.post('/me/device/hold')
}

export async function unholdOwnDevice(): Promise<void> {
  await http.post('/me/device/unhold')
}

export async function muteOwnDevice(): Promise<void> {
  await http.post('/me/device/mute')
}

export async function unmuteOwnDevice(): Promise<void> {
  await http.post('/me/device/unmute')
}

export interface OwnTransferRequest {
  target: string
  target_domain?: string
  context?: string
  transfer_mode: 'device' | 'dialplan'
}

export async function transferOwnDevice(body: OwnTransferRequest): Promise<{ connect_id?: string }> {
  return http.post<{ connect_id?: string }>('/me/device/transfer', body)
}

export interface DTMFRequest {
  /** 1-32 of 0-9, A-D, * and #. */
  digits: string
  /** Tone length in milliseconds; FreeSWITCH decides when omitted. */
  duration_ms?: number
  /** Who hears the digits: the other party (peer, default) or this agent (self). */
  target?: 'peer' | 'self'
}

/**
 * Sends DTMF from the agent's own leg, i.e. towards the other party of the
 * call, as if the agent pressed a keypad.
 */
export async function sendOwnDTMF(body: DTMFRequest): Promise<void> {
  await http.post('/me/device/dtmf', body)
}

export interface OwnConsultRequest {
  target: string
  target_domain?: string
  timeout_seconds?: number
}

/** Starts a consultation call while the customer is put on hold. */
export function startOwnConsult(body: OwnConsultRequest): Promise<ConsultResponse> {
  return http.post<ConsultResponse>('/me/device/consult', body)
}

/** Bridges the customer to the consulted target and releases the agent leg. */
export function completeOwnConsult(): Promise<ConsultResponse> {
  return http.post<ConsultResponse>('/me/device/consult/complete')
}

/** Cancels the consult and restores the customer/agent conversation. */
export function cancelOwnConsult(): Promise<ConsultResponse> {
  return http.post<ConsultResponse>('/me/device/consult/cancel')
}

/** Active consult of the current call, or null. */
export async function getOwnConsult(): Promise<ConsultView | null> {
  const data = await http.get<ConsultResponse>('/me/device/consult')
  return data.consult ?? null
}

export type { AgentState, ConsultView }
