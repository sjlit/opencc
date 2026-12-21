import { http } from './request'
import type { TokenResponse, User } from './types'

export function login(username: string, password: string): Promise<TokenResponse> {
  return http.post<TokenResponse>('/auth/login', { username, password })
}

export function me(): Promise<User> {
  return http.get<User>('/auth/me')
}

export function logout(): Promise<unknown> {
  return http.post('/auth/logout')
}

export function changePassword(oldPassword: string, newPassword: string): Promise<unknown> {
  return http.post('/auth/password', {
    old_password: oldPassword,
    new_password: newPassword,
  })
}
