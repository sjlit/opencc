import { http } from './request'
import type {
  PageQuery,
  PageResult,
  Trunk,
  TrunkState,
  TrunkWriteRequest,
} from './types'

export interface TrunkListQuery extends PageQuery {
  q?: string
  enabled?: boolean
  trunk_mode?: string
}

function cleanParams(query: TrunkListQuery): Record<string, string | number | boolean> {
  const params: Record<string, string | number | boolean> = {}
  if (query.q?.trim()) params.q = query.q.trim()
  if (query.enabled !== undefined) params.enabled = query.enabled
  if (query.trunk_mode?.trim()) params.trunk_mode = query.trunk_mode.trim()
  if (query.limit !== undefined) params.limit = query.limit
  if (query.offset !== undefined) params.offset = query.offset
  return params
}

export async function listTrunks(query: TrunkListQuery = {}): Promise<PageResult<Trunk>> {
  const data = await http.get<PageResult<Trunk>>('/trunks', { params: cleanParams(query) })
  return {
    items: data.items ?? [],
    total: data.total ?? 0,
    limit: data.limit ?? 0,
    offset: data.offset ?? 0,
  }
}

export function getTrunk(name: string): Promise<Trunk> {
  return http.get<Trunk>(`/trunks/${encodeURIComponent(name)}`)
}

export function createTrunk(body: TrunkWriteRequest): Promise<Trunk> {
  return http.post<Trunk>('/trunks', body)
}

export function updateTrunk(name: string, body: TrunkWriteRequest): Promise<Trunk> {
  return http.put<Trunk>(`/trunks/${encodeURIComponent(name)}`, body)
}

export function deleteTrunk(name: string): Promise<void> {
  return http.delete<void>(`/trunks/${encodeURIComponent(name)}`)
}

export function getTrunkState(name: string): Promise<TrunkState> {
  return http.get<TrunkState>(`/trunks/${encodeURIComponent(name)}/state`)
}
