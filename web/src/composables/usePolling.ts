import { onBeforeUnmount, onMounted } from 'vue'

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
    if (disposed || !started || !isEnabled() || isHidden()) return
    timer = setTimeout(() => {
      timer = null
      void execute()
    }, interval)
  }

  async function execute(): Promise<void> {
    if (disposed || !started || !isEnabled() || isHidden()) return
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
    if (disposed || !started || !isEnabled()) return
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
