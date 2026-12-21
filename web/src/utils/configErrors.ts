import { ApiError } from '@/apis/request'

export type ConfigErrorKind = 'reload_pending' | 'revision_conflict' | 'error'

const REVISION_CONFLICT_CODES = new Set([
  'CONFIG_REVISION_CONFLICT',
  'CONFIG_VERSION_CONFLICT',
  'USER_REVISION_CONFLICT',
])

const RELOAD_PENDING_CODES = new Set(['CONFIG_APPLIED_RELOAD_PENDING'])

export function classifyConfigError(error: unknown): ConfigErrorKind {
  if (!(error instanceof ApiError)) return 'error'
  if (RELOAD_PENDING_CODES.has(error.code)) return 'reload_pending'
  if (REVISION_CONFLICT_CODES.has(error.code)) return 'revision_conflict'
  return 'error'
}
