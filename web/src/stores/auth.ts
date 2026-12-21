import { computed, ref } from 'vue'
import { defineStore } from 'pinia'

import * as authApi from '@/apis/auth'
import { clearSession, hasRefreshToken, refreshAccessToken, setSession } from '@/apis/session'
import type { User } from '@/apis/types'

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

  async function login(username: string, password: string): Promise<void> {
    const tokens = await authApi.login(username, password)
    setSession(tokens)
    user.value = tokens.user
    initialized.value = true
  }

  async function restore(): Promise<void> {
    if (initialized.value) return
    try {
      if (hasRefreshToken()) {
        const token = await refreshAccessToken()
        if (token) {
          user.value = await authApi.me()
        }
      }
    } catch {
      clearSession()
      user.value = null
    } finally {
      initialized.value = true
    }
  }

  function clearLocalSession(): void {
    clearSession()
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
    changePassword,
  }
})
