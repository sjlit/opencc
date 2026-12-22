import { http } from './request'
import type {
  FlowRun,
  FlowRunDetail,
  FlowRunListQuery,
  FlowRunStats,
  FlowRunStatsQuery,
  PageResult,
} from './types'

export async function listFlowRuns(query: FlowRunListQuery = {}): Promise<PageResult<FlowRun>> {
  const data = await http.get<PageResult<FlowRun>>('/flow-runs', {
    params: {
      call_id: query.call_id?.trim() || undefined,
      flow_id: query.flow_id?.trim() || undefined,
      status: query.status?.trim() || undefined,
      limit: query.limit,
      offset: query.offset,
    },
  })
  return {
    items: data.items ?? [],
    total: data.total ?? 0,
    limit: data.limit ?? 0,
    offset: data.offset ?? 0,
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
