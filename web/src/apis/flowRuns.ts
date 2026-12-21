import { http } from './request'
import type { FlowRun, FlowRunDetail, FlowRunListQuery, FlowRunStats, FlowRunStatsQuery } from './types'

export async function listFlowRuns(query: FlowRunListQuery = {}): Promise<{ runs: FlowRun[] }> {
  const data = await http.get<{ runs?: FlowRun[] }>('/flow-runs', {
    params: {
      call_id: query.call_id?.trim() || undefined,
      flow_id: query.flow_id?.trim() || undefined,
      status: query.status?.trim() || undefined,
      limit: query.limit,
    },
  })
  return { runs: data.runs ?? [] }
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
