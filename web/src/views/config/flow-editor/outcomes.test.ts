import { describe, expect, it } from 'vitest'

import type { FlowKindInfo } from '@/apis/types'
import { nodeOutcomes } from './outcomes'
import type { EditableNode } from './graph'

function kind(name: string, outcomes: string[], endsRun = false): FlowKindInfo {
  return {
    name,
    ends_run: endsRun,
    takes_input: name === 'input' || name === 'switch',
    outcomes: outcomes.map((value) => ({ value, failure: value.startsWith('@') && !['@success', '@true', '@false'].includes(value) })),
    fields: [],
  }
}

function node(runnable: string, args: Record<string, unknown> = {}, transitions: { result: string; next: string }[] = []): EditableNode {
  return { id: runnable, runnable, arguments: args, transitions }
}

describe('node outcomes', () => {
  it('returns fixed outcomes for playback', () => {
    const values = nodeOutcomes(
      node('playback'),
      kind('playback', ['@success', '@timeout', '@error']),
    ).map((item) => item.value)
    expect(values).toEqual(['@success', '@timeout', '@error'])
  })

  it('hides queue @digit unless dtmf is enabled', () => {
    const queueKind = kind('queue', ['@success', '@digit', '@timeout', '@error'], true)
    expect(nodeOutcomes(node('queue'), queueKind).map((item) => item.value)).not.toContain('@digit')
    expect(
      nodeOutcomes(node('queue', { dtmf: true }), queueKind).map((item) => item.value),
    ).toContain('@digit')
  })

  it('includes switch cases and existing input results', () => {
    const switchValues = nodeOutcomes(
      node('switch', { variable: 'x', cases: ['1', '2'] }, [{ result: '1', next: 'next' }]),
      kind('switch', ['@success']),
    ).map((item) => item.value)
    expect(switchValues).toEqual(['@success', '1', '2'])

    const inputValues = nodeOutcomes(
      node('input', {}, [
        { result: '@success', next: 'a' },
        { result: '9', next: 'b' },
      ]),
      kind('input', ['@success', '@timeout', '@invalid', '@error']),
    ).map((item) => item.value)
    expect(inputValues).toEqual(['@success', '@timeout', '@invalid', '@error', '9'])
  })

  it('returns no outgoing handles for terminal kinds', () => {
    expect(nodeOutcomes(node('hangup'), kind('hangup', [], true))).toEqual([])
    expect(nodeOutcomes(node('return'), kind('return', ['@success'], true))).toEqual([])
  })
})
