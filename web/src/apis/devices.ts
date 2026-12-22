import { http } from './request'
import type {
  CreateDeviceRequest,
  DeviceConfig,
  PageQuery,
  PageResult,
  UpdateDeviceRequest,
} from './types'

export interface DeviceListQuery extends PageQuery {
  q?: string
  enabled?: boolean
}

function cleanParams(query: DeviceListQuery): Record<string, string | number | boolean> {
  const params: Record<string, string | number | boolean> = {}
  if (query.q?.trim()) params.q = query.q.trim()
  if (query.enabled !== undefined) params.enabled = query.enabled
  if (query.limit !== undefined) params.limit = query.limit
  if (query.offset !== undefined) params.offset = query.offset
  return params
}

export async function listDevices(query: DeviceListQuery = {}): Promise<PageResult<DeviceConfig>> {
  const data = await http.get<PageResult<DeviceConfig>>('/devices', { params: cleanParams(query) })
  return {
    items: data.items ?? [],
    total: data.total ?? 0,
    limit: data.limit ?? 0,
    offset: data.offset ?? 0,
  }
}

export function getDevice(number: string): Promise<DeviceConfig> {
  return http.get<DeviceConfig>(`/devices/${encodeURIComponent(number)}`)
}

export function createDevice(body: CreateDeviceRequest): Promise<DeviceConfig> {
  return http.post<DeviceConfig>('/devices', body)
}

export function updateDevice(number: string, body: UpdateDeviceRequest): Promise<DeviceConfig> {
  return http.put<DeviceConfig>(`/devices/${encodeURIComponent(number)}`, body)
}

export function deleteDevice(number: string): Promise<void> {
  return http.delete<void>(`/devices/${encodeURIComponent(number)}`)
}
