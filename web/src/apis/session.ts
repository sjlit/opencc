import axios from 'axios'

import type { TokenResponse } from './types'

const REFRESH_TOKEN_KEY = 'opencc.console.refresh_token'
const REFRESH_LOCK = 'opencc-auth-refresh'

let accessToken = ''
let refreshPromise: Promise<string | null> | null = null

const rawClient = axios.create({
  baseURL: '/api/v1',
  timeout: 15000,
})

export function getAccessToken(): string {
  return accessToken
}

export function getRefreshToken(): string {
  return localStorage.getItem(REFRESH_TOKEN_KEY) ?? ''
}

export function hasRefreshToken(): boolean {
  return getRefreshToken() !== ''
}

export function setSession(tokens: Pick<TokenResponse, 'access_token' | 'refresh_token'>): void {
  accessToken = tokens.access_token
  if (tokens.refresh_token) {
    localStorage.setItem(REFRESH_TOKEN_KEY, tokens.refresh_token)
  }
}

export function clearSession(): void {
  accessToken = ''
  localStorage.removeItem(REFRESH_TOKEN_KEY)
}

async function withRefreshLock<T>(fn: () => Promise<T>): Promise<T> {
  const locks = typeof navigator !== 'undefined' ? navigator.locks : undefined
  if (locks?.request) {
    return locks.request(REFRESH_LOCK, fn) as Promise<T>
  }
  return fn()
}

// refreshAccessToken returns a fresh access token. Concurrent callers share
// one in-flight request; the Web Lock serializes refreshes across tabs because
// refresh tokens rotate and replaying an older one revokes every session.
export function refreshAccessToken(): Promise<string | null> {
  if (!refreshPromise) {
    refreshPromise = withRefreshLock(async () => {
      const token = getRefreshToken()
      if (!token) return null
      try {
        const { data } = await rawClient.post<TokenResponse>('/auth/refresh', {
          refresh_token: token,
        })
        setSession(data)
        return data.access_token
      } catch {
        clearSession()
        return null
      }
    }).finally(() => {
      refreshPromise = null
    })
  }
  return refreshPromise
}
