import type { EventFilter, SubscribeSpec } from './protocol'

export const SELF_AGENT_CHANNEL_ID = 'self-agent'

/**
 * The agent's own realtime channel for the workspace: its agent state (with
 * the assignment used for a screen-pop) plus the discrete call events
 * addressed to it. The filter keeps the subscription scoped to the agent, which
 * is what lets an account without monitoring permissions subscribe.
 */
export function buildSelfAgentChannel(userId: number): { id: string; spec: SubscribeSpec } {
  const filter: EventFilter = { user_ids: [userId] }
  return {
    id: SELF_AGENT_CHANNEL_ID,
    spec: {
      types: ['device.state.changed', 'call.assigned', 'call.answered', 'call.hungup'],
      filter,
      intervalMs: 250,
    },
  }
}

export const REALTIME_CHANNELS: Record<
  'agents' | 'waiting' | 'callEvents' | 'calls' | 'monitors',
  { id: string; spec: SubscribeSpec }
> = {
  agents: {
    id: 'agents-live',
    spec: { types: ['device.state.changed'], intervalMs: 1000 },
  },
  waiting: {
    id: 'waiting-live',
    spec: { types: ['queue.waiting.changed'], intervalMs: 1000 },
  },
  callEvents: {
    id: 'call-events',
    spec: { types: ['call.*'] },
  },
  calls: {
    id: 'calls-live',
    spec: { types: ['call.state.changed'], intervalMs: 500 },
  },
  monitors: {
    id: 'monitors-live',
    spec: { types: ['monitor.state.changed'], intervalMs: 1000 },
  },
}
