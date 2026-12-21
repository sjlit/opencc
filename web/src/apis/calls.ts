import { http } from './request'
import type {
  CallControlResponse,
  CallInfo,
  CallListQuery,
  CallListResponse,
  OriginateRequest,
  OriginateResponse,
  TransferRequest,
} from './types'

export async function listCalls(query: CallListQuery = {}): Promise<CallListResponse> {
  const data = await http.get<CallListResponse>('/calls', {
    params: {
      node: query.node?.trim() || undefined,
      device_number: query.device_number?.trim() || undefined,
      user_id: query.user_id || undefined,
      limit: query.limit,
      offset: query.offset,
    },
  })
  return {
    items: data.items ?? [],
    total: data.total ?? 0,
    limit: data.limit ?? 0,
    offset: data.offset ?? 0,
  }
}

export function getCall(callId: string, node: string): Promise<CallInfo> {
  return http.get<CallInfo>(`/calls/${encodeURIComponent(callId)}`, {
    params: { node: node || undefined },
  })
}

export function originateCall(body: OriginateRequest): Promise<OriginateResponse> {
  return http.post<OriginateResponse>('/calls', body)
}

export function hangupCall(callId: string, node: string, cause?: string): Promise<CallControlResponse> {
  return http.post<CallControlResponse>(
    `/calls/${encodeURIComponent(callId)}/hangup`,
    undefined,
    { params: { node: node || undefined, cause: cause?.trim() || undefined } },
  )
}

export function transferCall(
  callId: string,
  node: string,
  body: TransferRequest,
): Promise<CallControlResponse> {
  return http.post<CallControlResponse>(
    `/calls/${encodeURIComponent(callId)}/transfer`,
    body,
    { params: { node: node || undefined } },
  )
}

export function holdCall(callId: string, node: string): Promise<CallControlResponse> {
  return callToggle(`/calls/${encodeURIComponent(callId)}/hold`, node)
}

export function unholdCall(callId: string, node: string): Promise<CallControlResponse> {
  return callToggle(`/calls/${encodeURIComponent(callId)}/unhold`, node)
}

export function muteCall(callId: string, node: string): Promise<CallControlResponse> {
  return callToggle(`/calls/${encodeURIComponent(callId)}/mute`, node)
}

export function unmuteCall(callId: string, node: string): Promise<CallControlResponse> {
  return callToggle(`/calls/${encodeURIComponent(callId)}/unmute`, node)
}

function callToggle(url: string, node: string): Promise<CallControlResponse> {
  return http.post<CallControlResponse>(url, undefined, {
    params: { node: node || undefined },
  })
}
