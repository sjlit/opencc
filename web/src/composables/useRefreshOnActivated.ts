import { onActivated } from 'vue'

/**
 * KeepAlive 页面重新激活时刷新一次数据。
 *
 * 页面通常在 onMounted 里已拉过首次数据，而首次激活紧随挂载之后，
 * 因此跳过第一次激活，避免重复请求；之后每次从其他页签切回时刷新，
 * 防止缓存页显示过期数据（筛选/滚动等 UI 状态仍保留）。
 */
export function useRefreshOnActivated(task: () => void | Promise<void>): void {
  let activatedOnce = false

  onActivated(() => {
    if (!activatedOnce) {
      activatedOnce = true
      return
    }
    void task()
  })
}
