import { computed, ref } from 'vue'
import { defineStore } from 'pinia'

import * as authApi from '@/apis/auth'
import { clearSession, refreshAccessToken, setSession } from '@/apis/session'
import type { User } from '@/apis/types'
import { resolveAuthzPage, viewCodeForPage } from '@/generated/authzCatalog'
import { firstAccessiblePath } from '@/utils/authz'

const SESSION_HINT_KEY = 'opencc_session_hint'

function readSessionHint(): boolean {
  try {
    return typeof sessionStorage !== 'undefined' && sessionStorage.getItem(SESSION_HINT_KEY) === '1'
  } catch {
    return false
  }
}

function writeSessionHint(): void {
  try {
    if (typeof sessionStorage !== 'undefined') sessionStorage.setItem(SESSION_HINT_KEY, '1')
  } catch {
    // ignore restricted storage
  }
}

function clearSessionHint(): void {
  try {
    if (typeof sessionStorage !== 'undefined') sessionStorage.removeItem(SESSION_HINT_KEY)
  } catch {
    // ignore restricted storage
  }
}

export const useAuthStore = defineStore('auth', () => {
  const user = ref<User | null>(null)
  const initialized = ref(false)
  const refreshCounter = ref(0)

  const isAuthenticated = computed(() => user.value !== null)
  const permissions = computed(() => new Set(user.value?.permissions ?? []))

  function can(code: string): boolean {
    if (!code) return true
    return permissions.value.has(code)
  }

  function canView(pagePath: string): boolean {
    const code = viewCodeForPage(pagePath)
    return code !== '' && can(code)
  }

  function canAction(code: string): boolean {
    return can(code)
  }

  function canRoute(path: string): boolean {
    const page = resolveAuthzPage(path)
    return page !== undefined && can(page.view)
  }

  const canOperate = computed(
    () =>
      can('workspace.view') ||
      can('monitor.realtime.view') ||
      can('monitor.agent.view') ||
      can('monitor.queue.view') ||
      can('monitor.call.view') ||
      can('monitor.wallboard.view'),
  )

  function landingPath(): string {
    // Supervisors keep landing on the operations overview, exactly like the
    // layout's home tab. Everyone else lands on the first page they may view,
    // which for an agent is the workspace.
    if (canView('/monitor/realtime')) return '/monitor/realtime'
    return firstAccessiblePath(can)
  }

  function hasSessionHint(): boolean {
    return readSessionHint()
  }

  async function login(username: string, password: string): Promise<void> {
    const tokens = await authApi.login(username, password)
    setSession(tokens)
    user.value = tokens.user
    initialized.value = true
    writeSessionHint()
  }

  async function restore(): Promise<void> {
    if (initialized.value) return
    try {
      const token = await refreshAccessToken()
      if (token) {
        user.value = await authApi.me()
        writeSessionHint()
      } else {
        clearSessionHint()
      }
    } catch {
      clearSession()
      clearSessionHint()
      user.value = null
    } finally {
      initialized.value = true
    }
  }

  async function refreshMe(): Promise<void> {
    if (!isAuthenticated.value && !readSessionHint()) return
    user.value = await authApi.me()
    refreshCounter.value += 1
  }

  function clearLocalSession(): void {
    clearSession()
    clearSessionHint()
    user.value = null
    initialized.value = true
  }

  async function logout(): Promise<void> {
    try {
      await authApi.logout()
    } catch {
      // local session always cleared
    } finally {
      clearLocalSession()
    }
  }

  async function changePassword(oldPassword: string, newPassword: string): Promise<void> {
    await authApi.changePassword(oldPassword, newPassword)
  }

  return {
    user,
    initialized,
    refreshCounter,
    isAuthenticated,
    permissions,
    can,
    canView,
    canAction,
    canRoute,
    canOperate,
    landingPath,
    login,
    restore,
    refreshMe,
    logout,
    clearLocalSession,
    hasSessionHint,
    changePassword,
  }
})
