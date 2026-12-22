import { http } from './request'
import type {
  FlowRun,
  FlowRunDetail,
  FlowRunListQuery,
  FlowRunStats,
  FlowRunStatsQuery,
  PageResult,
} from './types'

function cleanParams(params: Record<string, string | number | undefined>): Record<string, string | number> {
  const result: Record<string, string | number> = {}
  for (const [key, value] of Object.entries(params)) {
    if (value === undefined || value === '') continue
    if (typeof value === 'string') {
      const trimmed = value.trim()
      if (trimmed) result[key] = trimmed
      continue
    }
    result[key] = value
  }
  return result
}

export async function listFlowRuns(query: FlowRunListQuery = {}): Promise<PageResult<FlowRun>> {
  const data = await http.get<PageResult<FlowRun>>('/flow-runs', {
    params: cleanParams({
      call_id: query.call_id?.trim() || undefined,
      flow_id: query.flow_id?.trim() || undefined,
      status: query.status?.trim() || undefined,
      from: query.from,
      to: query.to,
      limit: query.limit,
      offset: query.offset,
    }),
  })
  return {
    items: data.items ?? [],
    total: data.total ?? 0,
    limit: data.limit ?? 0,
    offset: data.offset ?? 0,
    window: data.window,
  }
}

export function getFlowRun(runId: string): Promise<FlowRunDetail> {
  return http.get<FlowRunDetail>(`/flow-runs/${encodeURIComponent(runId)}`)
}

export async function getFlowRunStats(query: FlowRunStatsQuery = {}): Promise<FlowRunStats[]> {
  const params: Record<string, string> = {}
  if (query.flow_id?.trim()) params.flow_id = query.flow_id.trim()
  if (query.status?.trim()) params.status = query.status.trim()
  if (query.from) params.from = query.from
  if (query.to) params.to = query.to
  const data = await http.get<{ stats?: FlowRunStats[] }>('/flow-runs/stats', { params })
  return data.stats ?? []
}
