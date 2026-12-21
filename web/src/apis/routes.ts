import { http } from './request'
import type {
  InboundRoute,
  InboundRoutesResponse,
  InboundRouteWriteRequest,
  OutboundRoute,
  OutboundRoutesResponse,
  OutboundRouteWriteRequest,
} from './types'

export async function listInboundRoutes(): Promise<InboundRoutesResponse> {
  const data = await http.get<InboundRoutesResponse>('/inbound-routes')
  return { routes: data.routes ?? [] }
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

export async function listOutboundRoutes(): Promise<OutboundRoutesResponse> {
  const data = await http.get<OutboundRoutesResponse>('/outbound-routes')
  return { routes: data.routes ?? [] }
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
