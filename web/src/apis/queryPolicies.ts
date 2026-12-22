import { http } from './request'
import type { QueryPoliciesResponse } from './types'

export async function getQueryPolicies(): Promise<QueryPoliciesResponse> {
  const data = await http.get<QueryPoliciesResponse>('/query-policies')
  return { policies: data.policies ?? {} }
}
