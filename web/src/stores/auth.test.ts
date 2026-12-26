import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'

const mocks = vi.hoisted(() => ({
  login: vi.fn(),
  me: vi.fn(),
  logout: vi.fn(),
  changePassword: vi.fn(),
  setSession: vi.fn(),
  clearSession: vi.fn(),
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
  refreshAccessToken: mocks.refreshAccessToken,
}))

import { useAuthStore } from './auth'

const adminUser = {
  id: 1,
  domain: 'default',
  username: 'admin',
  display_name: 'Administrator',
  role_id: 1,
  role: { id: 1, code: 'admin', name: '管理员' },
  permissions: ['monitor.realtime.view', 'monitor.call.view', 'monitor.call.hangup', 'system.status.view'],
  enabled: true,
  revision: 1,
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
}

describe('auth store', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
  })

  it('logs in and exposes permission helpers', async () => {
    mocks.login.mockResolvedValue({
      access_token: 'access',
      user: adminUser,
    })
    const auth = useAuthStore()
    await auth.login('admin', 'secret')

    expect(mocks.login).toHaveBeenCalledWith('admin', 'secret')
    expect(mocks.setSession).toHaveBeenCalledWith(
      expect.objectContaining({ access_token: 'access' }),
    )
    expect(auth.user).toEqual(adminUser)
    expect(auth.isAuthenticated).toBe(true)
    expect(auth.initialized).toBe(true)
    expect(auth.canView('/monitor/realtime')).toBe(true)
    expect(auth.canView('/organize/user')).toBe(false)
    expect(auth.canRoute('/monitor/call/fs1/call-1')).toBe(true)
    expect(auth.canAction('monitor.call.hangup')).toBe(true)
    expect(auth.canAction('monitor.listen')).toBe(false)
    expect(auth.landingPath()).toBe('/monitor/realtime')
  })

  it('falls back to /403 when no page permission is granted', async () => {
    mocks.login.mockResolvedValue({
      access_token: 'access',
      user: { ...adminUser, permissions: [] },
    })
    const auth = useAuthStore()
    await auth.login('admin', 'secret')
    expect(auth.landingPath()).toBe('/403')
  })

  it('lands an agent on the workspace and still opens the realtime channel', async () => {
    mocks.login.mockResolvedValue({
      access_token: 'access',
      user: { ...adminUser, permissions: ['workspace.view'] },
    })
    const auth = useAuthStore()
    await auth.login('agent', 'secret')
    expect(auth.landingPath()).toBe('/workspace')
    expect(auth.canView('/monitor/realtime')).toBe(false)
    expect(auth.canOperate).toBe(true)
  })

  it('restores a session by refreshing and loading /auth/me', async () => {
    mocks.refreshAccessToken.mockResolvedValue('access')
    mocks.me.mockResolvedValue(adminUser)

    const auth = useAuthStore()
    await auth.restore()

    expect(auth.user).toEqual(adminUser)
    expect(auth.initialized).toBe(true)
    expect(auth.isAuthenticated).toBe(true)
  })

  it('clears session when restore fails', async () => {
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
