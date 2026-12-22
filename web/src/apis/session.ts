import axios from 'axios'

import type { ApiEnvelope, ConsoleTokenResponse } from './types'

const REFRESH_LOCK = 'opencc-auth-refresh'

let accessToken = ''
let refreshPromise: Promise<string | null> | null = null

const rawClient = axios.create({
  baseURL: '/api/v1',
  timeout: 15000,
  withCredentials: true,
})

export function getAccessToken(): string {
  return accessToken
}

export function setSession(tokens: Pick<ConsoleTokenResponse, 'access_token'>): void {
  accessToken = tokens.access_token
}

export function clearSession(): void {
  accessToken = ''
}

async function withRefreshLock<T>(fn: () => Promise<T>): Promise<T> {
  const locks = typeof navigator !== 'undefined' ? navigator.locks : undefined
  if (locks?.request) {
    return locks.request(REFRESH_LOCK, fn) as Promise<T>
  }
  return fn()
}

// refreshAccessToken returns a fresh access token. The refresh token lives in
// an HttpOnly cookie; concurrent callers share one in-flight request and the
// Web Lock serializes rotation across tabs.
export function refreshAccessToken(): Promise<string | null> {
  if (!refreshPromise) {
    refreshPromise = withRefreshLock(async () => {
      try {
        const { data } = await rawClient.post<ApiEnvelope<ConsoleTokenResponse>>('/auth/console/refresh')
        setSession(data.data)
        return data.data.access_token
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
