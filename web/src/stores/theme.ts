import { computed, ref, watch } from 'vue'
import { defineStore } from 'pinia'

import {
  THEME_STORAGE_KEY,
  applyResolvedTheme,
  readStoredThemeMode,
  resolveTheme,
  type ResolvedTheme,
  type ThemeMode,
} from '@/utils/theme'

let transitionTimer: number | undefined

function animateThemeClass(): void {
  const root = document.documentElement
  root.classList.add('theme-transitioning')
  window.clearTimeout(transitionTimer)
  transitionTimer = window.setTimeout(() => root.classList.remove('theme-transitioning'), 250)
}

export const useThemeStore = defineStore('theme', () => {
  const mode = ref<ThemeMode>(readStoredThemeMode())
  const systemDark = ref(window.matchMedia('(prefers-color-scheme: dark)').matches)
  const mediaQuery = window.matchMedia('(prefers-color-scheme: dark)')
  const onMediaChange = (event: MediaQueryListEvent) => {
    systemDark.value = event.matches
  }
  mediaQuery.addEventListener('change', onMediaChange)

  const resolved = computed<ResolvedTheme>(() => resolveTheme(mode.value, systemDark.value))

  watch(
    resolved,
    (value, oldValue) => {
      if (oldValue && oldValue !== value) animateThemeClass()
      applyResolvedTheme(value)
    },
    { immediate: true },
  )

  watch(mode, (value) => {
    try {
      localStorage.setItem(THEME_STORAGE_KEY, value)
    } catch {
      // 隐私模式下 setItem 失败不影响当前会话的主题应用
    }
  })

  function setMode(next: ThemeMode): void {
    mode.value = next
  }

  return { mode, resolved, setMode }
})
