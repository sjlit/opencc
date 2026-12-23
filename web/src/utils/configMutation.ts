import { ElMessage, ElMessageBox } from 'element-plus'

import { useConfigStatusStore } from '@/stores/configStatus'
import { classifyConfigError } from '@/utils/configErrors'
import { describeError } from '@/utils/errors'

export type ConfigWriteOutcome = 'saved' | 'conflict' | 'error'

export interface ConfigWriteResult<T> {
  outcome: ConfigWriteOutcome
  data?: T
}

export interface ConfigWriteOptions {
  successMessage?: string
  conflictTitle?: string
  conflictMessage?: string
  fallbackError?: string
  /** Called after the user confirms loading the latest data on a 409 conflict. */
  onConflict?: () => void | Promise<void>
}

/**
 * Runs a configuration write with the project-wide semantics:
 * - 409 revision conflicts never auto-retry; the user decides whether to reload;
 * - committed writes always return saved and refresh the config convergence
 *   status; /system/config/status drives the background apply banner.
 */
export async function runConfigWrite<T>(
  action: () => Promise<T>,
  options: ConfigWriteOptions = {},
): Promise<ConfigWriteResult<T>> {
  try {
    const data = await action()
    if (options.successMessage) ElMessage.success(options.successMessage)
    void useConfigStatusStore().refresh()
    return { outcome: 'saved', data }
  } catch (error) {
    const kind = classifyConfigError(error)
    if (kind === 'revision_conflict') {
      let reload = false
      try {
        reload = await ElMessageBox.confirm(
          options.conflictMessage ??
            '该配置已被其他人修改。加载最新数据会覆盖当前未保存的内容，请确认后重新编辑并提交。',
          options.conflictTitle ?? '配置版本冲突',
          {
            type: 'warning',
            confirmButtonText: '加载最新数据',
            cancelButtonText: '取消',
          },
        ).then(() => true)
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
