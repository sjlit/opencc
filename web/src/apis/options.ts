import { http } from './request'
import type {
  DeviceOptionItem,
  FlowOptionItem,
  FlowVersionOptionItem,
  OptionQueryBase,
  OptionResult,
  DepartmentOptionItem,
  QueueOptionItem,
  RoleOptionItem,
  TrunkOptionItem,
  UserOptionItem,
} from './types'

export interface OptionQuery extends OptionQueryBase {
  q?: string
  enabled?: boolean
}

export interface UserOptionQuery extends OptionQuery {
  role_id?: number
}

const OPTION_PAGE_SIZE = 200

function cleanOptionParams(query: OptionQuery): Record<string, string | number | boolean> {
  const params: Record<string, string | number | boolean> = {}
  if (query.q?.trim()) params.q = query.q.trim()
  if (query.enabled !== undefined) params.enabled = query.enabled
  return params
}

async function fetchAllOptions<T>(
  url: string,
  query: OptionQuery = {},
  extraParams: Record<string, string | number | boolean> = {},
): Promise<T[]> {
  const pageSize = Math.min(query.limit ?? OPTION_PAGE_SIZE, OPTION_PAGE_SIZE)
  const items: T[] = []
  let offset = 0
  for (;;) {
    const data = await http.get<OptionResult<T>>(url, {
      params: {
        ...cleanOptionParams(query),
        ...extraParams,
        limit: pageSize,
        offset,
      },
    })
    const page = data.items ?? []
    items.push(...page)
    const total = data.total ?? items.length
    if (page.length === 0 || items.length >= total) break
    offset += page.length
  }
  return items
}

export function listDeviceOptions(query: OptionQuery = {}): Promise<DeviceOptionItem[]> {
  return fetchAllOptions<DeviceOptionItem>('/devices/options', query)
}

export function listTrunkOptions(query: OptionQuery = {}): Promise<TrunkOptionItem[]> {
  return fetchAllOptions<TrunkOptionItem>('/trunks/options', query)
}

export function listQueueOptions(query: OptionQuery = {}): Promise<QueueOptionItem[]> {
  return fetchAllOptions<QueueOptionItem>('/queues/options', query)
}

export function listFlowOptions(query: OptionQuery = {}): Promise<FlowOptionItem[]> {
  return fetchAllOptions<FlowOptionItem>('/flows/options', query)
}

export function listFlowVersionOptions(
  flowId: string,
  query: OptionQuery = {},
): Promise<FlowVersionOptionItem[]> {
  return fetchAllOptions<FlowVersionOptionItem>(
    `/flows/${encodeURIComponent(flowId)}/versions/options`,
    query,
  )
}

export function listUserOptions(query: UserOptionQuery = {}): Promise<UserOptionItem[]> {
  const extra: Record<string, string | number | boolean> = {}
  if (query.role_id) extra.role_id = query.role_id
  return fetchAllOptions<UserOptionItem>('/users/options', query, extra)
}

export function listRoleOptions(query: OptionQuery = {}): Promise<RoleOptionItem[]> {
  return fetchAllOptions<RoleOptionItem>('/roles/options', query)
}

export function listDepartmentOptions(query: OptionQuery = {}): Promise<DepartmentOptionItem[]> {
  return fetchAllOptions<DepartmentOptionItem>('/departments/options', query)
}
