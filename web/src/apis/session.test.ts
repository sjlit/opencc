import { beforeEach, describe, expect, it, vi } from 'vitest'

const { post } = vi.hoisted(() => ({ post: vi.fn() }))

vi.mock('axios', () => ({
  default: {
    create: vi.fn(() => ({ post })),
  },
}))

import { clearSession, getAccessToken, refreshAccessToken, setSession } from './session'

describe('session token handling', () => {
  beforeEach(() => {
    localStorage.clear()
    clearSession()
    post.mockReset()
  })

  it('stores only the in-memory access token', () => {
    setSession({ access_token: 'access-1' })
    expect(getAccessToken()).toBe('access-1')
    expect(localStorage.getItem('opencc.console.refresh_token')).toBeNull()

    clearSession()
    expect(getAccessToken()).toBe('')
  })

  it('shares one cookie refresh request among concurrent callers', async () => {
    let resolveRequest: (value: unknown) => void = () => undefined
    post.mockReturnValue(
      new Promise((resolve) => {
        resolveRequest = resolve
      }),
    )

    const first = refreshAccessToken()
    const second = refreshAccessToken()
    expect(post).toHaveBeenCalledTimes(1)
    expect(post).toHaveBeenCalledWith('/auth/console/refresh')

    resolveRequest({
      data: { code: 'OK', message: 'ok', data: { access_token: 'new-access', user: {} }, request_id: 'r1' },
    })
    await expect(Promise.all([first, second])).resolves.toEqual(['new-access', 'new-access'])
    expect(getAccessToken()).toBe('new-access')

    post.mockResolvedValueOnce({
      data: { code: 'OK', message: 'ok', data: { access_token: 'next-access', user: {} }, request_id: 'r2' },
    })
    await expect(refreshAccessToken()).resolves.toBe('next-access')
  })

  it('clears the session when refresh fails', async () => {
    setSession({ access_token: 'old-access' })
    post.mockRejectedValue(new Error('invalid refresh cookie'))

    await expect(refreshAccessToken()).resolves.toBeNull()
    expect(getAccessToken()).toBe('')
  })
})
