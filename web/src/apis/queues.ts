import { http } from './request'
import type {
  PageQuery,
  PageResult,
  QueueDefinition,
  QueueState,
  QueueWaitingCall,
  QueueWaitingResponse,
  QueueWriteRequest,
} from './types'

export interface QueueListQuery extends PageQuery {
  q?: string
  enabled?: boolean
}

function cleanParams(query: QueueListQuery): Record<string, string | number | boolean> {
  const params: Record<string, string | number | boolean> = {}
  if (query.q?.trim()) params.q = query.q.trim()
  if (query.enabled !== undefined) params.enabled = query.enabled
  if (query.limit !== undefined) params.limit = query.limit
  if (query.offset !== undefined) params.offset = query.offset
  return params
}

export async function listQueues(query: QueueListQuery = {}): Promise<PageResult<QueueDefinition>> {
  const data = await http.get<PageResult<QueueDefinition>>('/queues', { params: cleanParams(query) })
  return {
    items: data.items ?? [],
    total: data.total ?? 0,
    limit: data.limit ?? 0,
    offset: data.offset ?? 0,
  }
}

export function getQueue(name: string): Promise<QueueDefinition> {
  return http.get<QueueDefinition>(`/queues/${encodeURIComponent(name)}`)
}

export function createQueue(body: QueueWriteRequest): Promise<QueueDefinition> {
  return http.post<QueueDefinition>('/queues', body)
}

export function updateQueue(name: string, body: QueueWriteRequest): Promise<QueueDefinition> {
  return http.put<QueueDefinition>(`/queues/${encodeURIComponent(name)}`, body)
}

export function deleteQueue(name: string): Promise<void> {
  return http.delete<void>(`/queues/${encodeURIComponent(name)}`)
}

export function replaceQueueMembers(name: string, body: QueueWriteRequest): Promise<void> {
  return http.put<void>(`/queues/${encodeURIComponent(name)}/members`, {
    members: body.members ?? [],
    revision: body.revision,
  })
}

export function getQueueState(name: string): Promise<QueueState> {
  return http.get<QueueState>(`/queues/${encodeURIComponent(name)}/state`)
}

export async function listWaitingCalls(queueName?: string): Promise<QueueWaitingCall[]> {
  const data = await http.get<QueueWaitingResponse>('/queues/waiting', {
    params: queueName ? { queue_name: queueName } : undefined,
  })
  return data.waiting ?? []
}
