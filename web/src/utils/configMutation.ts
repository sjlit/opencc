import { ElMessage, ElMessageBox } from 'element-plus'

import { useConfigStatusStore } from '@/stores/configStatus'
import { classifyConfigError } from '@/utils/configErrors'
import { describeError } from '@/utils/errors'

export type ConfigWriteOutcome = 'saved' | 'pending' | 'conflict' | 'error'

export interface ConfigWriteResult<T> {
  outcome: ConfigWriteOutcome
  data?: T
}

export interface ConfigWriteOptions {
  successMessage?: string
  pendingMessage?: string
  conflictTitle?: string
  conflictMessage?: string
  fallbackError?: string
  /** Called after the user confirms loading the latest data on a 409 conflict. */
  onConflict?: () => void | Promise<void>
  /** Called after a write that returned applied-but-reload-pending. */
  onPending?: () => void | Promise<void>
}

/**
 * Runs a configuration write with the project-wide semantics:
 * - 409 revision conflicts never auto-retry; the user decides whether to reload;
 * - 503 CONFIG_APPLIED_RELOAD_PENDING means the write is committed, so callers
 *   must refresh instead of resubmitting and the global banner polls recovery.
 */
export async function runConfigWrite<T>(
  action: () => Promise<T>,
  options: ConfigWriteOptions = {},
): Promise<ConfigWriteResult<T>> {
  try {
    const data = await action()
    if (options.successMessage) ElMessage.success(options.successMessage)
    return { outcome: 'saved', data }
  } catch (error) {
    const kind = classifyConfigError(error)
    if (kind === 'reload_pending') {
      const store = useConfigStatusStore()
      store.markPending()
      ElMessage.warning(
        options.pendingMessage ?? '配置已保存，正在生效；请勿重复提交。',
      )
      await options.onPending?.()
      return { outcome: 'pending' }
    }
    if (kind === 'revision_conflict') {
      let reload = false
      try {
        await ElMessageBox.confirm(
          options.conflictMessage ??
            '该配置已被其他人修改。加载最新数据会覆盖当前未保存的内容，请确认后重新编辑并提交。',
          options.conflictTitle ?? '配置版本冲突',
          {
            type: 'warning',
            confirmButtonText: '加载最新数据',
            cancelButtonText: '取消',
          },
        )
        reload = true
      } catch {
        reload = false
      }
      if (reload) {
        await options.onConflict?.()
      }
      return { outcome: 'conflict' }
    }
    ElMessage.error(describeError(error, options.fallbackError ?? '操作失败，请稍后重试'))
    return { outcome: 'error' }
  }
}
