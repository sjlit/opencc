import { http } from './request'
import type {
  CreateRoleRequest,
  PageQuery,
  PageResult,
  Role,
  UpdateRoleRequest,
} from './types'

export interface RoleListQuery extends PageQuery {
  q?: string
}

function params(query: RoleListQuery): Record<string, string | number> {
  const out: Record<string, string | number> = {}
  if (query.q?.trim()) out.q = query.q.trim()
  if (query.limit !== undefined) out.limit = query.limit
  if (query.offset !== undefined) out.offset = query.offset
  return out
}

export async function listRoles(query: RoleListQuery = {}): Promise<PageResult<Role>> {
  const data = await http.get<PageResult<Role>>('/roles', { params: params(query) })
  return {
    items: data.items ?? [],
    total: data.total ?? 0,
    limit: data.limit ?? 0,
    offset: data.offset ?? 0,
  }
}

export function getRole(id: number): Promise<Role> {
  return http.get<Role>(`/roles/${id}`)
}

export function createRole(body: CreateRoleRequest): Promise<Role> {
  return http.post<Role>('/roles', body)
}

export function updateRole(id: number, body: UpdateRoleRequest): Promise<Role> {
  return http.put<Role>(`/roles/${id}`, body)
}

export function deleteRole(id: number): Promise<void> {
  return http.delete<void>(`/roles/${id}`)
}
