import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'

const mocks = vi.hoisted(() => ({
  login: vi.fn(),
  me: vi.fn(),
  logout: vi.fn(),
  changePassword: vi.fn(),
  setSession: vi.fn(),
  clearSession: vi.fn(),
  hasRefreshToken: vi.fn(),
  refreshAccessToken: vi.fn(),
}))

vi.mock('@/apis/auth', () => ({
  login: mocks.login,
  me: mocks.me,
  logout: mocks.logout,
  changePassword: mocks.changePassword,
}))

vi.mock('@/apis/session', () => ({
  setSession: mocks.setSession,
  clearSession: mocks.clearSession,
  hasRefreshToken: mocks.hasRefreshToken,
  refreshAccessToken: mocks.refreshAccessToken,
}))

import { useAuthStore } from './auth'

const adminUser = {
  id: 1,
  domain: 'default',
  username: 'admin',
  display_name: 'Administrator',
  role: 'admin',
  enabled: true,
}

describe('auth store', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
  })

  it('logs in and stores tokens and user', async () => {
    mocks.login.mockResolvedValue({
      access_token: 'access',
      refresh_token: 'refresh',
      user: adminUser,
    })
    const auth = useAuthStore()
    await auth.login('admin', 'secret')

    expect(mocks.login).toHaveBeenCalledWith('admin', 'secret')
    expect(mocks.setSession).toHaveBeenCalledWith(
      expect.objectContaining({ access_token: 'access', refresh_token: 'refresh' }),
    )
    expect(auth.user).toEqual(adminUser)
    expect(auth.isAuthenticated).toBe(true)
    expect(auth.isAdmin).toBe(true)
    expect(auth.initialized).toBe(true)
    expect(auth.hasRole(['admin'])).toBe(true)
    expect(auth.hasRole(['supervisor'])).toBe(false)
    expect(auth.hasRole()).toBe(true)
  })

  it('restores a session by refreshing and loading /auth/me', async () => {
    mocks.hasRefreshToken.mockReturnValue(true)
    mocks.refreshAccessToken.mockResolvedValue('access')
    mocks.me.mockResolvedValue(adminUser)

    const auth = useAuthStore()
    await auth.restore()

    expect(auth.user).toEqual(adminUser)
    expect(auth.initialized).toBe(true)
    expect(auth.isAuthenticated).toBe(true)
  })

  it('clears session when restore fails', async () => {
    mocks.hasRefreshToken.mockReturnValue(true)
    mocks.refreshAccessToken.mockResolvedValue(null)

    const auth = useAuthStore()
    await auth.restore()

    expect(auth.user).toBeNull()
    expect(auth.initialized).toBe(true)
    expect(auth.isAuthenticated).toBe(false)
  })

  it('logs out even when revoke request fails', async () => {
    mocks.login.mockResolvedValue({
      access_token: 'access',
      refresh_token: 'refresh',
      user: adminUser,
    })
    mocks.logout.mockRejectedValue(new Error('network down'))
    const auth = useAuthStore()
    await auth.login('admin', 'secret')
    await auth.logout()

    expect(mocks.clearSession).toHaveBeenCalled()
    expect(auth.user).toBeNull()
    expect(auth.isAuthenticated).toBe(false)
  })
})
