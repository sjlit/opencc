import { http } from './request'
import type {
  FlowKindsResponse,
  FlowsResponse,
  FlowSummary,
  FlowValidateResponse,
  FlowVersion,
  FlowVersionsResponse,
  FlowWriteRequest,
} from './types'

export function getFlowKinds(): Promise<FlowKindsResponse> {
  return http.get<FlowKindsResponse>('/flow-kinds')
}

export async function listFlows(): Promise<FlowsResponse> {
  const data = await http.get<FlowsResponse>('/flows')
  return { flows: data.flows ?? [] }
}

export function getFlow(flowId: string, version?: number): Promise<FlowVersion> {
  return http.get<FlowVersion>(`/flows/${encodeURIComponent(flowId)}`, {
    params: version ? { version } : undefined,
  })
}

export async function listFlowVersions(flowId: string): Promise<FlowVersionsResponse> {
  const data = await http.get<FlowVersionsResponse>(
    `/flows/${encodeURIComponent(flowId)}/versions`,
  )
  return { flow_id: data.flow_id ?? flowId, versions: data.versions ?? [] }
}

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
