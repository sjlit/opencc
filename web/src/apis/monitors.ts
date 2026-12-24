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
  const mode = body.mode === 'whisper' || body.mode === 'barge' ? body.mode : 'listen'
  const payload = { ...body }
  delete payload.mode
  if (mode !== 'whisper') delete payload.whisper_side
  return http.post<MonitorCreateResponse>(`/monitors/${mode}`, payload)
}

export function stopMonitor(id: string): Promise<MonitorStopResponse> {
  return http.post<MonitorStopResponse>(`/monitors/${encodeURIComponent(id)}/stop`)
}

export function changeMonitorMode(
  id: string,
  body: MonitorModeRequest,
): Promise<MonitorModeResponse> {
  const mode = body.mode === 'whisper' || body.mode === 'barge' ? body.mode : 'listen'
  const payload: MonitorModeRequest = { mode }
  if (mode === 'whisper') payload.whisper_side = body.whisper_side ?? 'target'
  return http.put<MonitorModeResponse>(
    `/monitors/${encodeURIComponent(id)}/mode/${mode}`,
    payload,
  )
}
