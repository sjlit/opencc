import { http } from './request'
import type {
  InboundRoute,
  InboundRouteWriteRequest,
  OutboundRoute,
  OutboundRouteWriteRequest,
  PageQuery,
  PageResult,
} from './types'

export interface InboundRouteListQuery extends PageQuery {
  q?: string
  enabled?: boolean
  flow_id?: string
}

export interface OutboundRouteListQuery extends PageQuery {
  q?: string
  enabled?: boolean
  trunk_name?: string
}

function cleanParams(query: Record<string, string | number | boolean | undefined>): Record<string, string | number | boolean> {
  const params: Record<string, string | number | boolean> = {}
  for (const [key, value] of Object.entries(query)) {
    if (value === undefined) continue
    if (typeof value === 'string') {
      if (value.trim()) params[key] = value.trim()
    } else {
      params[key] = value
    }
  }
  return params
}

export async function listInboundRoutes(
  query: InboundRouteListQuery = {},
): Promise<PageResult<InboundRoute>> {
  const data = await http.get<PageResult<InboundRoute>>('/inbound-routes', {
    params: cleanParams({ ...query }),
  })
  return {
    items: data.items ?? [],
    total: data.total ?? 0,
    limit: data.limit ?? 0,
    offset: data.offset ?? 0,
  }
}

export function getInboundRoute(destination: string): Promise<InboundRoute> {
  return http.get<InboundRoute>(`/inbound-routes/${encodeURIComponent(destination)}`)
}

export function createInboundRoute(body: InboundRouteWriteRequest): Promise<InboundRoute> {
  return http.post<InboundRoute>('/inbound-routes', body)
}

export function updateInboundRoute(
  destination: string,
  body: InboundRouteWriteRequest,
): Promise<InboundRoute> {
  return http.put<InboundRoute>(`/inbound-routes/${encodeURIComponent(destination)}`, body)
}

export function deleteInboundRoute(destination: string): Promise<void> {
  return http.delete<void>(`/inbound-routes/${encodeURIComponent(destination)}`)
}

export async function listOutboundRoutes(
  query: OutboundRouteListQuery = {},
): Promise<PageResult<OutboundRoute>> {
  const data = await http.get<PageResult<OutboundRoute>>('/outbound-routes', {
    params: cleanParams({ ...query }),
  })
  return {
    items: data.items ?? [],
    total: data.total ?? 0,
    limit: data.limit ?? 0,
    offset: data.offset ?? 0,
  }
}

export function getOutboundRoute(name: string): Promise<OutboundRoute> {
  return http.get<OutboundRoute>(`/outbound-routes/${encodeURIComponent(name)}`)
}

export function createOutboundRoute(body: OutboundRouteWriteRequest): Promise<OutboundRoute> {
  return http.post<OutboundRoute>('/outbound-routes', body)
}

export function updateOutboundRoute(
  name: string,
  body: OutboundRouteWriteRequest,
): Promise<OutboundRoute> {
  return http.put<OutboundRoute>(`/outbound-routes/${encodeURIComponent(name)}`, body)
}

export function deleteOutboundRoute(name: string): Promise<void> {
  return http.delete<void>(`/outbound-routes/${encodeURIComponent(name)}`)
}
