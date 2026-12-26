import { http } from './request'
import type {
  CDRCallDetail,
  CDRCallListQuery,
  CDRCallListResponse,
  CDRQueueAttemptListResponse,
  CDRQueueAttemptQuery,
} from './types'

function cleanParams(params: Record<string, string | number | undefined>): Record<string, string | number> {
  const result: Record<string, string | number> = {}
  for (const [key, value] of Object.entries(params)) {
    if (value === undefined || value === '' || value === 0) continue
    if (typeof value === 'string') {
      const trimmed = value.trim()
      if (trimmed) result[key] = trimmed
      continue
    }
    result[key] = value
  }
  return result
}

export async function listCDRCalls(query: CDRCallListQuery = {}): Promise<CDRCallListResponse> {
  const data = await http.get<CDRCallListResponse>('/cdr/calls', {
    params: cleanParams({
      node: query.node,
      caller: query.caller,
      callee: query.callee,
      caller_device_number: query.caller_device_number,
      last_agent_device_number: query.last_agent_device_number,
      last_agent_user_id: query.last_agent_user_id,
      state: query.state,
      end_reason: query.end_reason,
      direction: query.direction,
      disposition_code: query.disposition_code,
      from: query.from,
      to: query.to,
      limit: query.limit,
      offset: query.offset,
    }),
  })
  return {
    items: data.items ?? [],
    total: data.total ?? 0,
    limit: data.limit ?? 0,
    offset: data.offset ?? 0,
    window: data.window,
  }
}

export function getCDRCall(callId: string, node?: string): Promise<CDRCallDetail> {
  return http.get<CDRCallDetail>(`/cdr/calls/${encodeURIComponent(callId)}`, {
    params: cleanParams({ node }),
  })
}

export async function listCDRQueueAttempts(
  query: CDRQueueAttemptQuery = {},
): Promise<CDRQueueAttemptListResponse> {
  const data = await http.get<CDRQueueAttemptListResponse>('/cdr/queue-attempts', {
    params: cleanParams({
      node: query.node,
      queue_name: query.queue_name,
      result: query.result,
      device_number: query.device_number,
      user_id: query.user_id,
      from: query.from,
      to: query.to,
      limit: query.limit,
      offset: query.offset,
    }),
  })
  return {
    items: data.items ?? [],
    total: data.total ?? 0,
    limit: data.limit ?? 0,
    offset: data.offset ?? 0,
    window: data.window,
  }
}
