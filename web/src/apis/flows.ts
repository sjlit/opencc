import { http } from './request'
import type {
  FlowKindsResponse,
  FlowSummary,
  FlowValidateResponse,
  FlowVersion,
  FlowVersionsResponse,
  FlowWriteRequest,
  PageQuery,
  PageResult,
} from './types'

export interface FlowListQuery extends PageQuery {
  q?: string
}

export function getFlowKinds(): Promise<FlowKindsResponse> {
  return http.get<FlowKindsResponse>('/flow-kinds')
}

export async function listFlows(query: FlowListQuery = {}): Promise<PageResult<FlowSummary>> {
  const params: Record<string, string | number> = {}
  if (query.q?.trim()) params.q = query.q.trim()
  if (query.limit !== undefined) params.limit = query.limit
  if (query.offset !== undefined) params.offset = query.offset
  const data = await http.get<PageResult<FlowSummary>>('/flows', { params })
  return {
    items: data.items ?? [],
    total: data.total ?? 0,
    limit: data.limit ?? 0,
    offset: data.offset ?? 0,
  }
}

export function getFlow(flowId: string, version?: number): Promise<FlowVersion> {
  return http.get<FlowVersion>(`/flows/${encodeURIComponent(flowId)}`, {
    params: version ? { version } : undefined,
  })
}

export async function listFlowVersions(
  flowId: string,
  query: PageQuery = {},
): Promise<FlowVersionsResponse> {
  const params: Record<string, number> = {}
  if (query.limit !== undefined) params.limit = query.limit
  if (query.offset !== undefined) params.offset = query.offset
  const data = Object.keys(params).length > 0
    ? await http.get<PageResult<FlowVersionInfoItem>>(
        `/flows/${encodeURIComponent(flowId)}/versions`,
        { params },
      )
    : await http.get<PageResult<FlowVersionInfoItem>>(
        `/flows/${encodeURIComponent(flowId)}/versions`,
      )
  return {
    flow_id: flowId,
    versions: data.items ?? [],
    total: data.total ?? 0,
    limit: data.limit ?? 0,
    offset: data.offset ?? 0,
  }
}

type FlowVersionInfoItem = FlowVersionsResponse['versions'][number]

export function getFlowVersion(flowId: string, version: number): Promise<FlowVersion> {
  return http.get<FlowVersion>(
    `/flows/${encodeURIComponent(flowId)}/versions/${encodeURIComponent(String(version))}`,
  )
}

export function createFlow(body: FlowWriteRequest): Promise<FlowVersion> {
  return http.post<FlowVersion>('/flows', body)
}

export function createFlowVersion(
  flowId: string,
  body: FlowWriteRequest,
): Promise<FlowVersion> {
  return http.post<FlowVersion>(`/flows/${encodeURIComponent(flowId)}/versions`, {
    ...body,
    flow_id: flowId,
  })
}

export function publishFlowVersion(flowId: string, version: number): Promise<FlowVersion> {
  return http.post<FlowVersion>(`/flows/${encodeURIComponent(flowId)}/publish`, { version })
}

export function rollbackFlowVersion(flowId: string, version: number): Promise<FlowVersion> {
  return http.post<FlowVersion>(`/flows/${encodeURIComponent(flowId)}/rollback`, { version })
}

export function validateFlow(
  flowId: string,
  body?: FlowWriteRequest,
  version?: number,
): Promise<FlowValidateResponse> {
  return http.post<FlowValidateResponse>(
    `/flows/${encodeURIComponent(flowId)}/validate`,
    body,
    { params: body ? undefined : version ? { version } : undefined },
  )
}

export type { FlowSummary }
