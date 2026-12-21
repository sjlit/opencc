import { beforeEach, describe, expect, it, vi } from 'vitest'

const { post } = vi.hoisted(() => ({ post: vi.fn() }))

vi.mock('axios', () => ({
  default: {
    create: vi.fn(() => ({ post })),
  },
}))

import { clearSession, getAccessToken, getRefreshToken, hasRefreshToken, refreshAccessToken, setSession } from './session'

describe('session token handling', () => {
  beforeEach(() => {
    localStorage.clear()
    clearSession()
    post.mockReset()
  })

  it('stores access and refresh tokens', () => {
    setSession({ access_token: 'access-1', refresh_token: 'refresh-1' })
    expect(getAccessToken()).toBe('access-1')
    expect(getRefreshToken()).toBe('refresh-1')
    expect(hasRefreshToken()).toBe(true)

    clearSession()
    expect(getAccessToken()).toBe('')
    expect(hasRefreshToken()).toBe(false)
  })

  it('shares one refresh request among concurrent callers and persists rotation', async () => {
    setSession({ access_token: 'old-access', refresh_token: 'old-refresh' })
    let resolveRequest: (value: unknown) => void = () => undefined
    post.mockReturnValue(
      new Promise((resolve) => {
        resolveRequest = resolve
      }),
    )

    const first = refreshAccessToken()
    const second = refreshAccessToken()
    expect(post).toHaveBeenCalledTimes(1)
    expect(post).toHaveBeenCalledWith('/auth/refresh', { refresh_token: 'old-refresh' })

    resolveRequest({
      data: { access_token: 'new-access', refresh_token: 'new-refresh', user: {} },
    })
    await expect(Promise.all([first, second])).resolves.toEqual(['new-access', 'new-access'])
    expect(getAccessToken()).toBe('new-access')
    expect(getRefreshToken()).toBe('new-refresh')

    // A later refresh uses the rotated token.
    post.mockResolvedValueOnce({
      data: { access_token: 'next-access', refresh_token: 'next-refresh', user: {} },
    })
    await expect(refreshAccessToken()).resolves.toBe('next-access')
    expect(post).toHaveBeenLastCalledWith('/auth/refresh', { refresh_token: 'new-refresh' })
  })

  it('clears the session when refresh fails', async () => {
    setSession({ access_token: 'old-access', refresh_token: 'old-refresh' })
    post.mockRejectedValue(new Error('invalid refresh token'))

    await expect(refreshAccessToken()).resolves.toBeNull()
    expect(getAccessToken()).toBe('')
    expect(hasRefreshToken()).toBe(false)
  })

  it('returns null without a refresh token', async () => {
    await expect(refreshAccessToken()).resolves.toBeNull()
    expect(post).not.toHaveBeenCalled()
  })
})
