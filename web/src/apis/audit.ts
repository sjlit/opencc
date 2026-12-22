import { http } from './request'
import type { AuditLog, AuditLogQuery, AuditLogsResponse, PageResult } from './types'

export async function listAuditLogs(query: AuditLogQuery = {}): Promise<AuditLogsResponse> {
  const params: Record<string, string | number> = {}
  if (query.from) params.from = query.from
  if (query.to) params.to = query.to
  if (query.username?.trim()) params.username = query.username.trim()
  if (query.method?.trim()) params.method = query.method.trim()
  if (query.path?.trim()) params.path = query.path.trim()
  if (query.limit) params.limit = query.limit
  if (query.offset) params.offset = query.offset
  const data = await http.get<PageResult<AuditLog>>('/audit-logs', { params })
  return {
    items: data.items ?? [],
    total: data.total ?? 0,
    limit: data.limit ?? 0,
    offset: data.offset ?? 0,
    window: data.window,
  }
}
