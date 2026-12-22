import { onActivated, onBeforeUnmount, onDeactivated, onMounted } from 'vue'

export interface PollingOptions {
  intervalMs: number
  immediate?: boolean
  enabled?: () => boolean
  pauseWhenHidden?: boolean
}

/**
 * Runs an async task immediately (by default) and then serially every
 * intervalMs. Slow requests never overlap: the next timer starts only after
 * the previous run settles. Polling pauses while the tab is hidden and
 * resumes with an immediate refresh when it becomes visible again.
 * Inside KeepAlive it also pauses on deactivation and refreshes immediately
 * on reactivation, so cached pages do not poll in the background.
 */
export function usePolling(
  task: () => Promise<void> | void,
  options: PollingOptions,
): { refresh: () => void } {
  const interval = Math.max(100, options.intervalMs)
  let timer: ReturnType<typeof setTimeout> | null = null
  let started = false
  let disposed = false
  let inFlight = false
  let pending = false
  // KeepAlive 停用期间为 true：期间所有调度/刷新均为无操作，重新激活时立即刷新。
  let deactivated = false

  function clearTimer(): void {
    if (timer !== null) {
      clearTimeout(timer)
      timer = null
    }
  }

  function isEnabled(): boolean {
    return options.enabled ? options.enabled() : true
  }

  function isHidden(): boolean {
    return (
      options.pauseWhenHidden !== false &&
      typeof document !== 'undefined' &&
      document.hidden
    )
  }

  function schedule(): void {
    clearTimer()
    if (disposed || !started || deactivated || !isEnabled() || isHidden()) return
    timer = setTimeout(() => {
      timer = null
      void execute()
    }, interval)
  }

  async function execute(): Promise<void> {
    if (disposed || !started || deactivated || !isEnabled() || isHidden()) return
    if (inFlight) {
      pending = true
      return
    }
    inFlight = true
    try {
      await task()
    } catch {
      // Pages surface their own error state; polling must keep running.
    }
    inFlight = false
    if (disposed) return
    if (pending) {
      pending = false
      void execute()
      return
    }
    schedule()
  }

  function refresh(): void {
    if (disposed || !started || deactivated || !isEnabled()) return
    clearTimer()
    if (inFlight) {
      pending = true
      return
    }
    void execute()
  }

  function onVisibilityChange(): void {
    if (isHidden()) {
      clearTimer()
      return
    }
    if (started && !disposed && !inFlight) refresh()
  }

  onMounted(() => {
    started = true
    if (typeof document !== 'undefined') {
      document.addEventListener('visibilitychange', onVisibilityChange)
    }
    if (!isEnabled() || isHidden()) return
    if (options.immediate === false) schedule()
    else void execute()
  })

  onDeactivated(() => {
    deactivated = true
    clearTimer()
  })

  onActivated(() => {
    // 首次激活紧跟在 onMounted 之后，轮询已在运行，不重复刷新。
    if (!deactivated) return
    deactivated = false
    if (!isEnabled() || isHidden()) return
    refresh()
  })

  onBeforeUnmount(() => {
    disposed = true
    started = false
    clearTimer()
    if (typeof document !== 'undefined') {
      document.removeEventListener('visibilitychange', onVisibilityChange)
    }
  })

  return { refresh }
}
