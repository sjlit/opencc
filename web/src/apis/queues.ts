import { http } from './request'
import type { QueueState, QueuesResponse } from './types'

export async function listQueues(): Promise<QueuesResponse> {
  const data = await http.get<QueuesResponse>('/queues')
  return { queues: data.queues ?? [] }
}

export function getQueueState(name: string): Promise<QueueState> {
  return http.get<QueueState>(`/queues/${encodeURIComponent(name)}/state`)
}
