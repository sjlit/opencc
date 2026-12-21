import { describe, expect, it } from 'vitest'

import { ApiError } from '@/apis/request'
import { classifyConfigError } from './configErrors'

describe('config error classification', () => {
  it('recognizes revision conflicts', () => {
    expect(
      classifyConfigError(new ApiError(409, { code: 'CONFIG_REVISION_CONFLICT', message: '' })),
    ).toBe('revision_conflict')
    expect(
      classifyConfigError(new ApiError(409, { code: 'USER_REVISION_CONFLICT', message: '' })),
    ).toBe('revision_conflict')
    expect(
      classifyConfigError(new ApiError(409, { code: 'CONFIG_VERSION_CONFLICT', message: '' })),
    ).toBe('revision_conflict')
  })

  it('recognizes applied-but-reload-pending writes', () => {
    expect(
      classifyConfigError(
        new ApiError(503, { code: 'CONFIG_APPLIED_RELOAD_PENDING', message: '' }),
      ),
    ).toBe('reload_pending')
  })

  it('treats other failures as generic errors', () => {
    expect(classifyConfigError(new ApiError(400, { code: 'INVALID_ARGUMENT', message: '' }))).toBe(
      'error',
    )
    expect(classifyConfigError(new ApiError(503, { code: 'TRUNK_STORE_UNAVAILABLE', message: '' }))).toBe(
      'error',
    )
    expect(classifyConfigError(new Error('boom'))).toBe('error')
    expect(classifyConfigError('boom')).toBe('error')
  })
})
