import type { SubscribeSpec } from './protocol'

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
