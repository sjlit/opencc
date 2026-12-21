import { http } from './request'
import type { DeviceConfig, DevicesResponse } from './types'

export async function listDevices(): Promise<DevicesResponse> {
  const data = await http.get<DevicesResponse>('/devices')
  return { devices: data.devices ?? [] }
}

export async function getDevice(number: string): Promise<DeviceConfig> {
  return http.get<DeviceConfig>(`/devices/${encodeURIComponent(number)}`)
}
