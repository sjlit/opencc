import { beforeEach, describe, expect, it, vi } from 'vitest'

const mocks = vi.hoisted(() => ({
  requestUse: vi.fn(),
  responseUse: vi.fn(),
  request: vi.fn(),
  refreshAccessToken: vi.fn(),
  getAccessToken: vi.fn(),
  clearSession: vi.fn(),
}))

vi.mock('axios', () => {
  const instance = {
    interceptors: {
      request: { use: mocks.requestUse },
      response: { use: mocks.responseUse },
    },
    request: mocks.request,
  }
  return { default: { create: vi.fn(() => instance) } }
})

vi.mock('./session', () => ({
  getAccessToken: mocks.getAccessToken,
  refreshAccessToken: mocks.refreshAccessToken,
  clearSession: mocks.clearSession,
}))

import { ApiError, setAuthExpiredHandler } from './request'

type ErrorHandler = (error: unknown) => Promise<unknown>
type RequestHandler = (config: Record<string, any>) => Record<string, any>

const requestHandler = mocks.requestUse.mock.calls[0][0] as RequestHandler
const responseSuccessHandler = mocks.responseUse.mock.calls[0][0] as (response: { data: unknown }) => { data: unknown }
const responseErrorHandler = mocks.responseUse.mock.calls[0][1] as ErrorHandler

function unauthorizedError(url: string, retried = false) {
  return {
    config: { url, headers: {} as Record<string, string>, _retried: retried },
    response: {
      status: 401,
      data: { code: 'UNAUTHORIZED', message: 'expired token' },
    },
  }
}

describe('request interceptors', () => {
  beforeEach(() => {
    mocks.request.mockReset()
    mocks.refreshAccessToken.mockReset()
    mocks.getAccessToken.mockReset()
    mocks.clearSession.mockReset()
    setAuthExpiredHandler(null)
  })

  it('injects the bearer access token', () => {
    mocks.getAccessToken.mockReturnValue('access-1')
    const config = requestHandler({ headers: {} })
    expect(config.headers.Authorization).toBe('Bearer access-1')
  })

  it('refreshes once on 401 and retries the original request', async () => {
    mocks.refreshAccessToken.mockResolvedValue('access-2')
    const retriedResponse = { data: { items: [] } }
    mocks.request.mockResolvedValue(retriedResponse)

    const error = unauthorizedError('/calls')
    await expect(responseErrorHandler(error)).resolves.toBe(retriedResponse)
    expect(mocks.refreshAccessToken).toHaveBeenCalledTimes(1)
    expect(mocks.request).toHaveBeenCalledWith(error.config)
    expect(error.config.headers.Authorization).toBe('Bearer access-2')
  })

  it('notifies the app and avoids refreshing when refresh fails', async () => {
    mocks.refreshAccessToken.mockResolvedValue(null)
    const onExpired = vi.fn()
    setAuthExpiredHandler(onExpired)

    await expect(responseErrorHandler(unauthorizedError('/calls'))).rejects.toMatchObject({
      status: 401,
      code: 'UNAUTHORIZED',
    })
    expect(onExpired).toHaveBeenCalledTimes(1)
    expect(mocks.request).not.toHaveBeenCalled()
  })

  it('does not retry more than once', async () => {
    await expect(responseErrorHandler(unauthorizedError('/calls', true))).rejects.toBeInstanceOf(
      ApiError,
    )
    expect(mocks.refreshAccessToken).not.toHaveBeenCalled()
    expect(mocks.request).not.toHaveBeenCalled()
  })

  it('does not refresh for login or console login failures', async () => {
    for (const path of ['/auth/login', '/auth/console/login', '/auth/console/refresh']) {
      await expect(responseErrorHandler(unauthorizedError(path))).rejects.toMatchObject({
        status: 401,
        code: 'UNAUTHORIZED',
      })
    }
    expect(mocks.refreshAccessToken).not.toHaveBeenCalled()
  })


  it('unwraps the uniform API envelope', () => {
    const response = responseSuccessHandler({
      data: { code: 'OK', message: 'ok', data: { items: [1], total: 1 }, request_id: 'r1' },
    })
    expect(response.data).toEqual({ items: [1], total: 1 })
  })

  it('rejects malformed or non-OK envelopes', () => {
    expect(() => responseSuccessHandler({ data: { items: [] } })).toThrow(ApiError)
    expect(() =>
      responseSuccessHandler({ data: { code: 'FAILED', message: 'bad', data: null } }),
    ).toThrow(/bad/)
  })

  it('maps network errors', async () => {
    await expect(responseErrorHandler({ message: 'Network Error' })).rejects.toMatchObject({
      status: 0,
      code: 'NETWORK_ERROR',
    })
  })
})
