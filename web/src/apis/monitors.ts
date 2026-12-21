import { http } from './request'
import type {
  CreateMonitorRequest,
  MonitorCreateResponse,
  MonitorModeRequest,
  MonitorModeResponse,
  MonitorsResponse,
  MonitorStopResponse,
} from './types'

export async function listMonitors(includeFinished = false): Promise<MonitorsResponse> {
  const data = await http.get<MonitorsResponse>('/monitors', {
    params: includeFinished ? { state: 'all' } : undefined,
  })
  return { monitors: data.monitors ?? [] }
}

export function createMonitor(body: CreateMonitorRequest): Promise<MonitorCreateResponse> {
  return http.post<MonitorCreateResponse>('/monitors', body)
}

export function stopMonitor(id: string): Promise<MonitorStopResponse> {
  return http.post<MonitorStopResponse>(`/monitors/${encodeURIComponent(id)}/stop`)
}

export function changeMonitorMode(
  id: string,
  body: MonitorModeRequest,
): Promise<MonitorModeResponse> {
  return http.put<MonitorModeResponse>(`/monitors/${encodeURIComponent(id)}/mode`, body)
}
