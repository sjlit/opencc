import { onActivated, onBeforeUnmount, onDeactivated, onMounted, ref } from 'vue'

/** A reactive clock updated every intervalMs; useful for duration displays. */
export function useNow(intervalMs = 1000) {
  const now = ref(Date.now())
  let timer: ReturnType<typeof setInterval> | null = null
  // KeepAlive 停用期间计时器已停，重新激活时才需要重启（避免首次激活重复启动）。
  let stoppedByDeactivate = false

  function start(): void {
    if (timer !== null) return
    timer = setInterval(() => {
      now.value = Date.now()
    }, intervalMs)
  }

  function stop(): void {
    if (timer !== null) {
      clearInterval(timer)
      timer = null
    }
  }

  onMounted(() => {
    start()
  })

  onDeactivated(() => {
    stoppedByDeactivate = timer !== null
    stop()
  })

  onActivated(() => {
    if (!stoppedByDeactivate) return
    stoppedByDeactivate = false
    now.value = Date.now()
    start()
  })

  onBeforeUnmount(() => {
    stop()
  })

  return now
}
