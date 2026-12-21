import { computed, ref } from 'vue'
import { defineStore } from 'pinia'

import * as authApi from '@/apis/auth'
import { clearSession, refreshAccessToken, setSession } from '@/apis/session'
import type { User } from '@/apis/types'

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
    // Session storage can be unavailable in restricted browser contexts; the
    // cookie-based restore still works for protected routes.
  }
}

function clearSessionHint(): void {
  try {
    if (typeof sessionStorage !== 'undefined') sessionStorage.removeItem(SESSION_HINT_KEY)
  } catch {
    // Ignore restricted storage.
  }
}

export const useAuthStore = defineStore('auth', () => {
  const user = ref<User | null>(null)
  const initialized = ref(false)

  const isAuthenticated = computed(() => user.value !== null)
  const isAdmin = computed(() => user.value?.role === 'admin')
  const canOperate = computed(
    () => user.value?.role === 'admin' || user.value?.role === 'supervisor',
  )

  function hasRole(roles?: readonly string[]): boolean {
    if (!roles || roles.length === 0) return true
    return user.value !== null && roles.includes(user.value.role)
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
      // Local session is always cleared even if revoke fails.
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
    isAuthenticated,
    isAdmin,
    canOperate,
    hasRole,
    login,
    restore,
    logout,
    clearLocalSession,
    hasSessionHint,
    changePassword,
  }
})
