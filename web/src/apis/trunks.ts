import { http } from './request'
import type {
  Trunk,
  TrunksResponse,
  TrunkState,
  TrunkWriteRequest,
} from './types'

export async function listTrunks(): Promise<TrunksResponse> {
  const data = await http.get<TrunksResponse>('/trunks')
  return { trunks: data.trunks ?? [] }
}

export function getTrunk(name: string): Promise<Trunk> {
  return http.get<Trunk>(`/trunks/${encodeURIComponent(name)}`)
}

export function createTrunk(body: TrunkWriteRequest): Promise<Trunk> {
  return http.post<Trunk>('/trunks', body)
}

export function updateTrunk(name: string, body: TrunkWriteRequest): Promise<Trunk> {
  return http.put<Trunk>(`/trunks/${encodeURIComponent(name)}`, body)
}

export function deleteTrunk(name: string): Promise<void> {
  return http.delete<void>(`/trunks/${encodeURIComponent(name)}`)
}

export function getTrunkState(name: string): Promise<TrunkState> {
  return http.get<TrunkState>(`/trunks/${encodeURIComponent(name)}/state`)
}
