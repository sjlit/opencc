import { http } from './request'
import type { QueryPoliciesResponse } from './types'

export async function getQueryPolicies(): Promise<QueryPoliciesResponse> {
  const data = await http.get<QueryPoliciesResponse>('/query-policies')
  return {
    policies: data.policies ?? {},
    timezone: data.timezone,
    utc_offset_seconds: data.utc_offset_seconds,
    server_now: data.server_now,
  }
}
