import { http } from './request'
import type { ConsoleTokenResponse, User } from './types'

export function login(username: string, password: string): Promise<ConsoleTokenResponse> {
  return http.post<ConsoleTokenResponse>('/auth/console/login', { username, password })
}

export function me(): Promise<User> {
  return http.get<User>('/auth/me')
}

export function logout(): Promise<unknown> {
  return http.post('/auth/console/logout')
}

export function changePassword(oldPassword: string, newPassword: string): Promise<unknown> {
  return http.post('/auth/password', {
    old_password: oldPassword,
    new_password: newPassword,
  })
}
