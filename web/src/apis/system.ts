import { http } from './request'
import type {
  ConfigReloadResponse,
  ConfigStatus,
  RetentionStatusResponse,
  SystemNodesResponse,
  SystemStatus,
  VersionResponse,
} from './types'

export function getVersion(): Promise<VersionResponse> {
  return http.get<VersionResponse>('/version')
}

export function getSystemStatus(): Promise<SystemStatus> {
  return http.get<SystemStatus>('/system/status')
}

export async function getSystemNodes(): Promise<SystemNodesResponse> {
  const data = await http.get<SystemNodesResponse>('/system/nodes')
  return { nodes: data.nodes ?? [] }
}

export function getConfigStatus(): Promise<ConfigStatus> {
  return http.get<ConfigStatus>('/system/config/status')
}

export function getRetentionStatus(): Promise<RetentionStatusResponse> {
  return http.get<RetentionStatusResponse>('/system/retention/status')
}

export function requestConfigReload(): Promise<ConfigReloadResponse> {
  return http.post<ConfigReloadResponse>('/system/config/reload', {
    scope: 'all',
    profile: 'default',
  })
}
