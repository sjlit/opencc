import { http } from './request'
import type {
  DispositionCode,
  DispositionCodeWriteRequest,
  DispositionCodesResponse,
} from './types'

export async function listDispositionCodes(query: { queueName?: string; enabled?: boolean } = {}): Promise<DispositionCode[]> {
  const queueName = (query.queueName ?? '').trim()
  const data = await http.get<DispositionCodesResponse>('/disposition-codes', {
    params: {
      ...(queueName ? { queue_name: queueName } : {}),
      ...(query.enabled !== undefined ? { enabled: query.enabled } : {}),
    },
  })
  return data.items ?? []
}

export function createDispositionCode(body: DispositionCodeWriteRequest): Promise<DispositionCode> {
  return http.post<DispositionCode>('/disposition-codes', body)
}

export function updateDispositionCode(id: number, body: DispositionCodeWriteRequest): Promise<DispositionCode> {
  return http.put<DispositionCode>(`/disposition-codes/${id}`, body)
}

export function deleteDispositionCode(id: number): Promise<void> {
  return http.delete<void>(`/disposition-codes/${id}`)
}
