import { defineStore } from 'pinia'
import { computed, ref } from 'vue'

import { getConfigStatus } from '@/apis/system'
import type { ConfigStatus } from '@/apis/types'
import { describeError } from '@/utils/errors'

const POLL_INTERVAL_MS = 2000

export const useConfigStatusStore = defineStore('configStatus', () => {
  const status = ref<ConfigStatus | null>(null)
  const error = ref('')
  const polling = ref(false)

  let timer: ReturnType<typeof setTimeout> | null = null
  let started = false

  const needsAttention = computed(() => {
    if (error.value) return true
    const current = status.value
    if (!current) return false
    return current.pending || current.consecutive_failures > 0
  })

  function clearTimer(): void {
    if (timer) {
      clearTimeout(timer)
      timer = null
    }
  }

  function shouldKeepPolling(): boolean {
    if (error.value) return true
    const current = status.value
    if (!current) return false
    return current.pending || current.consecutive_failures > 0
  }

  function schedule(): void {
    clearTimer()
    if (!started || !shouldKeepPolling()) {
      polling.value = false
      return
    }
    polling.value = true
    timer = setTimeout(() => {
      timer = null
      void refresh()
    }, POLL_INTERVAL_MS)
  }

  async function refresh(): Promise<void> {
    try {
      const next = await getConfigStatus()
      status.value = next
      error.value = ''
    } catch (caught) {
      error.value = describeError(caught, '读取配置生效状态失败')
    }
    schedule()
  }

  function start(): void {
    started = true
    void refresh()
  }

  function stop(): void {
    started = false
    clearTimer()
    polling.value = false
  }

  return {
    status,
    error,
    polling,
    needsAttention,
    start,
    stop,
    refresh,
  }
})
