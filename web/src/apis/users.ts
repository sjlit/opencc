import { http } from './request'
import type {
  CreateUserRequest,
  PageQuery,
  PageResult,
  UpdateUserRequest,
  User,
} from './types'

export interface UserListQuery extends PageQuery {
  q?: string
  role_id?: number
  department_id?: number
  include_children?: boolean
  enabled?: boolean
}

function cleanParams(query: UserListQuery): Record<string, string | number | boolean> {
  const params: Record<string, string | number | boolean> = {}
  if (query.q?.trim()) params.q = query.q.trim()
  if (query.role_id) params.role_id = query.role_id
  if (query.department_id) params.department_id = query.department_id
  if (query.include_children) params.include_children = true
  if (query.enabled !== undefined) params.enabled = query.enabled
  if (query.limit !== undefined) params.limit = query.limit
  if (query.offset !== undefined) params.offset = query.offset
  return params
}

export async function listUsers(query: UserListQuery = {}): Promise<PageResult<User>> {
  const data = await http.get<PageResult<User>>('/users', { params: cleanParams(query) })
  return {
    items: data.items ?? [],
    total: data.total ?? 0,
    limit: data.limit ?? 0,
    offset: data.offset ?? 0,
  }
}

export function getUser(id: number): Promise<User> {
  return http.get<User>(`/users/${id}`)
}

export function createUser(body: CreateUserRequest): Promise<User> {
  return http.post<User>('/users', body)
}

export function updateUser(id: number, body: UpdateUserRequest): Promise<User> {
  return http.put<User>(`/users/${id}`, body)
}

export function deleteUser(id: number): Promise<void> {
  return http.delete<void>(`/users/${id}`)
}
