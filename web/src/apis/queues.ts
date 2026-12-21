import { http } from './request'
import type {
  QueueDefinition,
  QueueState,
  QueueWaitingCall,
  QueueWaitingResponse,
  QueuesResponse,
  QueueWriteRequest,
} from './types'

export async function listQueues(): Promise<QueuesResponse> {
  const data = await http.get<QueuesResponse>('/queues')
  return { queues: data.queues ?? [] }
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
