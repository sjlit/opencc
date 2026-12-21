import { defineStore } from 'pinia'
import { computed, ref } from 'vue'

import { getConfigStatus } from '@/apis/system'
import type { ConfigStatus } from '@/apis/types'
import { describeError } from '@/utils/errors'

const POLL_INTERVAL_MS = 2000

export const useConfigStatusStore = defineStore('configStatus', () => {
  const status = ref<ConfigStatus | null>(null)
  const error = ref('')
  const pending = ref(false)
  const polling = ref(false)

  let timer: ReturnType<typeof setTimeout> | null = null
  let started = false

  const needsAttention = computed(() => {
    if (pending.value || error.value) return true
    const current = status.value
    if (!current) return false
    return current.stale || current.recovery_pending || current.consecutive_failures > 0
  })

  function clearTimer(): void {
    if (timer) {
      clearTimeout(timer)
      timer = null
    }
  }

  function shouldKeepPolling(): boolean {
    if (pending.value) return true
    const current = status.value
    if (!current) return false
    return current.stale || current.recovery_pending || current.consecutive_failures > 0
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
      if (!next.stale && !next.recovery_pending && next.consecutive_failures === 0) {
        pending.value = false
      }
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

  function markPending(): void {
    pending.value = true
    if (!started) started = true
    void refresh()
  }

  return {
    status,
    error,
    pending,
    polling,
    needsAttention,
    start,
    stop,
    refresh,
    markPending,
  }
})
