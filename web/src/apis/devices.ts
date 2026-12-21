import { http } from './request'
import type {
  CreateDeviceRequest,
  DeviceConfig,
  DevicesResponse,
  UpdateDeviceRequest,
} from './types'

export async function listDevices(): Promise<DevicesResponse> {
  const data = await http.get<DevicesResponse>('/devices')
  return { devices: data.devices ?? [] }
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
