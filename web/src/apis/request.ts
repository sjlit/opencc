import axios, { type AxiosError, type AxiosRequestConfig, type InternalAxiosRequestConfig } from 'axios'

import { getAccessToken, refreshAccessToken } from './session'
import type { ApiEnvelope, ApiErrorBody } from './types'

export class ApiError extends Error {
  status: number
  code: string
  requestId: string

  constructor(status: number, body: Partial<ApiErrorBody>) {
    super(body.message || `请求失败 (${status || 'network'})`)
    this.name = 'ApiError'
    this.status = status
    this.code = body.code || 'UNKNOWN'
    this.requestId = body.request_id || ''
  }
}

type RetryableConfig = InternalAxiosRequestConfig & { _retried?: boolean; _permissionChecked?: boolean }

let authExpiredHandler: (() => void) | null = null
let permissionDeniedHandler: (() => void | Promise<void>) | null = null

export function setAuthExpiredHandler(handler: (() => void) | null): void {
  authExpiredHandler = handler
}

export function setPermissionDeniedHandler(handler: (() => void | Promise<void>) | null): void {
  permissionDeniedHandler = handler
}

const client = axios.create({
  baseURL: '/api/v1',
  timeout: 20000,
})

client.interceptors.request.use((config) => {
  const token = getAccessToken()
  if (token) {
    config.headers.Authorization = `Bearer ${token}`
  }
  return config
})

const AUTH_PATHS = [
  '/auth/login',
  '/auth/refresh',
  '/auth/console/login',
  '/auth/console/refresh',
]

function toApiError(error: AxiosError<Partial<ApiErrorBody>>): ApiError {
  if (error.response) {
    const status = error.response.status
    const body = error.response.data ?? {}
    return new ApiError(status, body)
  }
  return new ApiError(0, {
    code: 'NETWORK_ERROR',
    message: '网络异常或服务不可达，请检查连接后重试',
  })
}

function unwrapEnvelope<T>(payload: unknown): T {
  if (payload === null || typeof payload !== 'object') {
    throw new ApiError(500, { code: 'INVALID_RESPONSE', message: '服务返回格式异常' })
  }
  const envelope = payload as Partial<ApiEnvelope<T>>
  if (typeof envelope.code !== 'string' || !('data' in envelope)) {
    throw new ApiError(500, { code: 'INVALID_RESPONSE', message: '服务返回格式异常' })
  }
  if (envelope.code !== 'OK') {
    throw new ApiError(200, {
      code: envelope.code,
      message: envelope.message ?? '',
      request_id: envelope.request_id,
    })
  }
  return envelope.data as T
}

client.interceptors.response.use(
  (response) => {
    response.data = unwrapEnvelope(response.data)
    return response
  },
  async (error: AxiosError<Partial<ApiErrorBody>>) => {
    const config = error.config as RetryableConfig | undefined
    const status = error.response?.status
    const url = config?.url ?? ''
    if (status === 401 && config && !config._retried && !AUTH_PATHS.includes(url)) {
      config._retried = true
      const token = await refreshAccessToken()
      if (token) {
        config.headers.Authorization = `Bearer ${token}`
        return client.request(config)
      }
      authExpiredHandler?.()
    }
    if (status === 403 && config && !config._permissionChecked && url !== '/auth/me') {
      config._permissionChecked = true
      try {
        await permissionDeniedHandler?.()
      } catch {
        // 权限刷新失败时仍把原始 403 交给调用方处理
      }
    }
    throw toApiError(error)
  },
)

export const http = {
  get<T>(url: string, config?: AxiosRequestConfig): Promise<T> {
    return client.get<T>(url, config).then((response) => response.data)
  },
  post<T>(url: string, data?: unknown, config?: AxiosRequestConfig): Promise<T> {
    return client.post<T>(url, data, config).then((response) => response.data)
  },
  put<T>(url: string, data?: unknown, config?: AxiosRequestConfig): Promise<T> {
    return client.put<T>(url, data, config).then((response) => response.data)
  },
  delete<T>(url: string, config?: AxiosRequestConfig): Promise<T> {
    return client.delete<T>(url, config).then((response) => response.data)
  },
}
