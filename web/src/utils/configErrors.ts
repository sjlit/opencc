import { ApiError } from '@/apis/request'

export type ConfigErrorKind = 'revision_conflict' | 'error'

const REVISION_CONFLICT_CODES = new Set([
  'CONFIG_REVISION_CONFLICT',
  'CONFIG_VERSION_CONFLICT',
  'USER_REVISION_CONFLICT',
  'ROLE_REVISION_CONFLICT',
  'DEPARTMENT_REVISION_CONFLICT',
])

export function classifyConfigError(error: unknown): ConfigErrorKind {
  if (!(error instanceof ApiError)) return 'error'
  if (REVISION_CONFLICT_CODES.has(error.code)) return 'revision_conflict'
  return 'error'
}
