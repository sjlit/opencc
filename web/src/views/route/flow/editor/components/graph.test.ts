import { describe, expect, it } from 'vitest'

import type { FlowDefinition } from '@/apis/types'
import {
  addTransitionToFlow,
  createNodeForKind,
  parseFlowJSON,
  removeNodeFromFlow,
  renameNodeInFlow,
  serializeFlow,
  serializeFlowWithLayout,
  toEditableFlow,
  updateTransitionInFlow,
} from './graph'

const definition: FlowDefinition = {
  id: 'support',
  name: 'support',
  start: 'welcome',
  fallback: 'bye',
  nodes: [
    {
      id: 'welcome',
      title: '欢迎',
      runnable: 'playback',
      arguments: { sound: 'spec/welcome.wav', custom_future: { a: 1 } },
      transitions: [{ result: '@success', next: 'bye' }],
    },
    { id: 'bye', runnable: 'hangup' },
  ],
  variables: [{ name: 'account', type: 'string', default: 'guest' }],
  exports: [{ variable: 'account', name: 'cc_var_account' }],
}

describe('flow graph conversions', () => {
  it('round-trips definitions and preserves unknown arguments', () => {
    const editable = toEditableFlow(definition)
    expect(editable.variables).toEqual([{ name: 'account', type: 'string', default: 'guest' }])
    const serialized = serializeFlow(editable)
    expect(serialized.nodes[0].arguments).toEqual({
      sound: 'spec/welcome.wav',
      custom_future: { a: 1 },
    })
    expect(serialized.nodes[1].arguments).toBeUndefined()
    expect(serialized.nodes[1].transitions).toBeUndefined()
    expect(serialized.fallback).toBe('bye')
  })

  it('round-trips JSON text without changing scalar types', () => {
    const text = JSON.stringify({
      name: 'large',
      start: 'a',
      nodes: [
        {
          id: 'a',
          runnable: 'assignment',
          arguments: { variable: 'x', value: 13800138000 },
        },
      ],
    })
    const parsed = parseFlowJSON(text)
    expect('flow' in parsed).toBe(true)
    if ('flow' in parsed) {
      const node = parsed.flow.nodes[0]
      expect(node.arguments.value).toBe(13800138000)
      expect(typeof node.arguments.value).toBe('number')
    }
  })

  it('rejects JSON with missing or duplicate node ids', () => {
    expect(parseFlowJSON('{"start":"a","nodes":[{"runnable":"hangup"}]}')).toEqual({
      error: expect.stringContaining('缺少 id'),
    })
    expect(
      parseFlowJSON('{"start":"a","nodes":[{"id":"a"},{"id":"a"}]}'),
    ).toEqual({ error: expect.stringContaining('重复') })
  })

  it('renames nodes and updates all references', () => {
    const flow = toEditableFlow(definition)
    expect(renameNodeInFlow(flow, 'bye', 'end')).toBeNull()
    expect(flow.nodes[1].id).toBe('end')
    expect(flow.fallback).toBe('end')
    expect(flow.nodes[0].transitions[0].next).toBe('end')
    expect(renameNodeInFlow(flow, 'end', 'welcome')).toContain('已存在')
    expect(renameNodeInFlow(flow, 'end', 'bad id')).toContain('节点 ID')
  })

  it('removes nodes and transitions pointing at them', () => {
    const flow = toEditableFlow(definition)
    removeNodeFromFlow(flow, 'bye')
    expect(flow.nodes.map((node) => node.id)).toEqual(['welcome'])
    expect(flow.nodes[0].transitions).toEqual([])
    expect(flow.fallback).toBe('')
    expect(flow.start).toBe('welcome')
  })

  it('adds, updates and rejects duplicate transitions', () => {
    const flow = toEditableFlow(definition)
    flow.nodes.push({ id: 'ret', runnable: 'return', arguments: {}, transitions: [] })
    expect(addTransitionToFlow(flow, 'ret', '@success', 'welcome')).toContain('return')
    expect(addTransitionToFlow(flow, 'welcome', '@success', 'bye')).toContain('已有结果')
    expect(addTransitionToFlow(flow, 'welcome', '@error', 'missing')).toContain('目标节点不存在')
    expect(addTransitionToFlow(flow, 'welcome', '@error', 'bye')).toBeNull()
    expect(updateTransitionInFlow(flow, 'welcome', '@error', { next: 'welcome' })).toBeNull()
    expect(updateTransitionInFlow(flow, 'welcome', '@success', { result: '@error' })).toContain(
      '已有结果',
    )
  })

  it('prunes layout to existing nodes', () => {
    const flow = toEditableFlow(definition)
    const payload = serializeFlowWithLayout(flow, {
      nodes: { welcome: { x: 10.123, y: 20 }, gone: { x: 1, y: 2 } },
    })
    expect(payload.layout).toEqual({ nodes: { welcome: { x: 10.12, y: 20 } } })
  })

  it('creates nodes with catalog defaults', () => {
    const node = createNodeForKind(
      'transfer',
      {
        name: 'transfer',
        ends_run: true,
        takes_input: false,
        outcomes: [],
        fields: [
          { name: 'target', type: 'string', required: true },
          { name: 'transfer_mode', type: 'string', required: true, enum: ['device', 'dialplan'] },
          { name: 'timeout_seconds', type: 'seconds', min: 1, default: 30 },
        ],
      },
      ['transfer'],
    )
    expect(node.id).toBe('transfer_2')
    expect(node.arguments).toEqual({ transfer_mode: 'device', timeout_seconds: 30 })
  })
})
