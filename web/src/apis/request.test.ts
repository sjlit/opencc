import { describe, expect, it } from 'vitest'

import { ApiError } from './request'

describe('ApiError', () => {
  it('uses server error fields', () => {
    const error = new ApiError(409, {
      code: 'CONFIG_VERSION_CONFLICT',
      message: 'config changed',
      request_id: 'req-1',
    })
    expect(error.message).toBe('config changed')
    expect(error.status).toBe(409)
    expect(error.code).toBe('CONFIG_VERSION_CONFLICT')
    expect(error.requestId).toBe('req-1')
  })

  it('falls back to defaults', () => {
    const error = new ApiError(0, {})
    expect(error.message).toBe('请求失败 (network)')
    expect(error.code).toBe('UNKNOWN')
    expect(error.requestId).toBe('')
  })
})
