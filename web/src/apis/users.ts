import { http } from './request'
import type { CreateUserRequest, UpdateUserRequest, User, UsersResponse } from './types'

export async function listUsers(): Promise<UsersResponse> {
  const data = await http.get<UsersResponse>('/users')
  return { users: data.users ?? [] }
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
