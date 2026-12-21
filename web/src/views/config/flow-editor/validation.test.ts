import { describe, expect, it } from 'vitest'

import type { FlowKindInfo, FlowKindsLimits } from '@/apis/types'
import { toEditableFlow, type EditableFlow } from './graph'
import { validateDraft } from './validation'

const kinds: Record<string, FlowKindInfo> = {
  playback: {
    name: 'playback',
    ends_run: false,
    takes_input: false,
    outcomes: [
      { value: '@success', failure: false },
      { value: '@timeout', failure: true },
      { value: '@error', failure: true },
    ],
    fields: [
      { name: 'sound', type: 'string', required: true, template: true },
      { name: 'timeout_seconds', type: 'seconds', min: 1, max: 300, default: 60 },
    ],
  },
  hangup: { name: 'hangup', ends_run: true, takes_input: false, outcomes: [], fields: [] },
}

const limits: FlowKindsLimits = {
  max_nodes: 500,
  max_exports: 30,
  node_id_pattern: '^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$',
  call_attributes: [],
}

function baseFlow(): EditableFlow {
  return toEditableFlow({
    id: 'x',
    name: 'x',
    start: 'play',
    nodes: [
      {
        id: 'play',
        runnable: 'playback',
        arguments: { sound: 'a.wav' },
        transitions: [{ result: '@success', next: 'bye' }],
      },
      { id: 'bye', runnable: 'hangup' },
    ],
  })
}

describe('local flow validation', () => {
  it('accepts a structurally valid flow', () => {
    expect(validateDraft(baseFlow(), kinds, limits)).toEqual([])
  })

  it('reports node, required field and edge issues with locations', () => {
    const flow = baseFlow()
    flow.nodes[0].arguments = {}
    flow.nodes[0].transitions.push({ result: '@bogus', next: 'missing' })
    const issues = validateDraft(flow, kinds, limits)
    expect(issues).toContainEqual(
      expect.objectContaining({ node_id: 'play', field: 'sound', code: 'MISSING_SOUND' }),
    )
    expect(issues).toContainEqual(
      expect.objectContaining({
        node_id: 'play',
        transition_result: '@bogus',
        code: 'IMPOSSIBLE_TRANSITION',
      }),
    )
    expect(issues).toContainEqual(
      expect.objectContaining({
        node_id: 'play',
        transition_result: '@bogus',
        code: 'MISSING_TRANSITION_TARGET',
      }),
    )
  })

  it('reports unknown arguments, enum and range errors', () => {
    const flow = baseFlow()
    flow.nodes[0].runnable = 'playback'
    flow.nodes[0].arguments = { sound: 'a.wav', typo: 1, timeout_seconds: 500 }
    const issues = validateDraft(flow, kinds, limits)
    expect(issues.some((issue) => issue.code === 'UNKNOWN_ARGUMENT' && issue.field === 'typo')).toBe(true)
    expect(
      issues.some(
        (issue) => issue.field === 'timeout_seconds' && issue.code === 'INVALID_TIMEOUT_SECONDS',
      ),
    ).toBe(true)
  })

  it('reports missing start and fallback targets', () => {
    const flow = baseFlow()
    flow.start = 'gone'
    flow.fallback = 'missing'
    const codes = validateDraft(flow, kinds, limits).map((issue) => issue.code)
    expect(codes).toContain('MISSING_START_NODE')
    expect(codes).toContain('MISSING_FALLBACK_NODE')
  })

  it('validates variables and exports', () => {
    const flow = baseFlow()
    flow.variables = [
      { name: 'bad-name', type: 'string' },
      { name: 'x', type: 'unknown' },
      { name: 'x', type: 'string' },
    ]
    flow.exports = [
      { variable: '', name: 'bad' },
      { variable: 'x', name: 'cc_var_x' },
      { variable: 'x', name: 'cc_var_x' },
    ]
    const codes = validateDraft(flow, kinds, limits).map((issue) => issue.code)
    expect(codes).toEqual(
      expect.arrayContaining([
        'INVALID_VARIABLE_NAME',
        'INVALID_VARIABLE_TYPE',
        'DUPLICATE_VARIABLE',
        'INVALID_EXPORT_NAME',
        'DUPLICATE_EXPORT_NAME',
      ]),
    )
  })
})
