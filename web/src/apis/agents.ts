import { http } from './request'
import type { AgentActionResponse, AgentsResponse, AgentState } from './types'

export async function listAgents(): Promise<AgentsResponse> {
  const data = await http.get<AgentsResponse>('/agents')
  return { agents: data.agents ?? [] }
}

export function loginAgent(userId: number, deviceNumber?: string): Promise<AgentActionResponse> {
  const number = (deviceNumber ?? '').trim()
  return http.post<AgentActionResponse>(
    `/users/${userId}/agent/login`,
    number ? { device_number: number } : undefined,
  )
}

export function logoutAgent(userId: number): Promise<AgentActionResponse> {
  return http.post<AgentActionResponse>(`/users/${userId}/agent/logout`)
}

export function pauseAgent(userId: number, reason?: string): Promise<AgentActionResponse> {
  const trimmed = (reason ?? '').trim()
  return http.post<AgentActionResponse>(`/users/${userId}/agent/pause`, undefined, {
    params: trimmed ? { reason: trimmed } : undefined,
  })
}

export function resumeAgent(userId: number): Promise<AgentActionResponse> {
  return http.post<AgentActionResponse>(`/users/${userId}/agent/resume`)
}

export type { AgentState }
