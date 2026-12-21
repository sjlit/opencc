import { describe, expect, it } from 'vitest'

import type { QueueState } from '@/apis/types'
import { mergeQueueStates } from './queueStates'

function state(name: string, waiting: number): QueueState {
  return {
    domain: 'example.com',
    name,
    enabled: true,
    strategy: 'longest_idle_agent',
    max_waiting_calls: 100,
    waiting_calls: waiting,
    longest_wait_seconds: 0,
    assigned_agents: 0,
    agents: {
      total: 0,
      available: 0,
      not_ready: 0,
      paused: 0,
      wrap_up: 0,
      busy: 0,
      logged_out: 0,
    },
    stats: {
      enqueued: 0,
      answered: 0,
      abandoned: 0,
      canceled: 0,
      timeout: 0,
      overflow: 0,
      unavailable: 0,
      node_restart: 0,
    },
  }
}

describe('mergeQueueStates', () => {
  it('replaces successful entries and drops removed queues', () => {
    const previous = { old: state('old', 1), support: state('support', 2) }
    const { states, failed } = mergeQueueStates(previous, ['support', 'sales'], [
      { status: 'fulfilled', value: state('support', 5) },
      { status: 'fulfilled', value: state('sales', 3) },
    ])
    expect(failed).toEqual([])
    expect(Object.keys(states)).toEqual(['support', 'sales'])
    expect(states.support.waiting_calls).toBe(5)
    expect(states.sales.waiting_calls).toBe(3)
  })

  it('keeps previous state for failed queues and reports them', () => {
    const previous = { support: state('support', 4) }
    const { states, failed } = mergeQueueStates(previous, ['support', 'sales'], [
      { status: 'fulfilled', value: state('support', 6) },
      { status: 'rejected', reason: new Error('timeout') },
    ])
    expect(failed).toEqual(['sales'])
    expect(states.support.waiting_calls).toBe(6)
    expect(states.sales).toBeUndefined()
  })

  it('keeps stale data when every request fails', () => {
    const previous = { support: state('support', 4) }
    const { states, failed } = mergeQueueStates(previous, ['support'], [
      { status: 'rejected', reason: new Error('down') },
    ])
    expect(failed).toEqual(['support'])
    expect(states.support).toEqual(previous.support)
  })

  it('treats missing result entries as failures', () => {
    const { states, failed } = mergeQueueStates({}, ['support'], [])
    expect(failed).toEqual(['support'])
    expect(states).toEqual({})
  })
})
