import type { QueueState } from '@/apis/types'

export interface QueueStateMergeResult {
  states: Record<string, QueueState>
  failed: string[]
}

/**
 * Merges settled queue-state requests into the previous snapshot. Successful
 * entries replace their old value, failed queues keep the previous snapshot
 * (when one exists) and are reported in `failed`; queues absent from `names`
 * are dropped so removed queues do not accumulate.
 */
export function mergeQueueStates(
  previous: Readonly<Record<string, QueueState>>,
  names: readonly string[],
  results: readonly PromiseSettledResult<QueueState>[],
): QueueStateMergeResult {
  const states: Record<string, QueueState> = {}
  const failed: string[] = []
  names.forEach((name, index) => {
    const result = results[index]
    if (result?.status === 'fulfilled') {
      states[name] = result.value
      return
    }
    failed.push(name)
    if (Object.prototype.hasOwnProperty.call(previous, name)) {
      states[name] = previous[name]
    }
  })
  return { states, failed }
}
