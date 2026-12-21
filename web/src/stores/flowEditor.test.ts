import { beforeEach, describe, expect, it } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'

import type { FlowDefinition, FlowKindInfo, FlowKindsLimits } from '@/apis/types'
import { useFlowEditorStore } from './flowEditor'

const kinds: FlowKindInfo[] = [
  {
    name: 'playback',
    ends_run: false,
    takes_input: false,
    outcomes: [
      { value: '@success', failure: false },
      { value: '@error', failure: true },
    ],
    fields: [{ name: 'sound', type: 'string', required: true, template: true }],
  },
  { name: 'hangup', ends_run: true, takes_input: false, outcomes: [], fields: [] },
]
const limits: FlowKindsLimits = {
  max_nodes: 500,
  max_exports: 30,
  node_id_pattern: '^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$',
  call_attributes: ['call.id'],
}

const definition: FlowDefinition = {
  id: 'support',
  name: 'support',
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
  layout: { nodes: { play: { x: 10, y: 20 }, bye: { x: 300, y: 20 } } },
}

describe('flow editor store', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  function setup() {
    const store = useFlowEditorStore()
    store.setKinds(kinds, limits)
    store.loadFromDefinition(definition)
    return store
  }

  it('loads a definition and tracks dirty state and layout', () => {
    const store = setup()
    expect(store.dirty).toBe(false)
    expect(store.layout.nodes?.play).toEqual({ x: 10, y: 20 })
    store.moveNode('play', 100, 200)
    expect(store.dirty).toBe(true)
    expect(store.layout.nodes?.play).toEqual({ x: 100, y: 200 })
    const saved = store.serializeForSave()
    expect(saved?.layout?.nodes?.play).toEqual({ x: 100, y: 200 })
    store.undo()
    expect(store.layout.nodes?.play).toEqual({ x: 10, y: 20 })
    store.redo()
    expect(store.layout.nodes?.play).toEqual({ x: 100, y: 200 })
  })

  it('adds, connects, duplicates and removes nodes with history', () => {
    const store = setup()
    const id = store.addNode('playback', { x: 100, y: 300 })
    expect(id).toBe('playback')
    expect(store.selectedNodeId).toBe('playback')
    expect(store.dirty).toBe(true)
    expect(store.connect('playback', '@success', 'bye')).toBeNull()
    expect(store.connect('playback', '@success', 'play')).toContain('已有结果')
    expect(store.updateArguments('playback', { sound: 'b.wav' })).toBeUndefined()
    expect(store.duplicateNode('playback')).toBe('playback_copy')
    expect(store.flow?.nodes.map((node) => node.id)).toContain('playback_copy')
    store.removeNode('playback_copy')
    expect(store.flow?.nodes.some((node) => node.id === 'playback_copy')).toBe(false)
  })

  it('renames nodes and keeps layout, start and edges in sync', () => {
    const store = setup()
    expect(store.renameNode('bye', 'end')).toBeNull()
    expect(store.selectedNodeId).toBeNull()
    expect(store.flow?.nodes[0].transitions[0].next).toBe('end')
    expect(store.layout.nodes?.end).toEqual({ x: 300, y: 20 })
    expect(store.renameNode('end', 'play')).toContain('已存在')
  })

  it('applies JSON while preserving positions for existing nodes', () => {
    const store = setup()
    const error = store.applyJson(
      JSON.stringify({
        name: 'from json',
        start: 'bye',
        nodes: [
          { id: 'bye', runnable: 'hangup' },
          { id: 'extra', runnable: 'playback', arguments: { sound: 'x.wav' } },
        ],
      }),
    )
    expect(error).toBeNull()
    expect(store.flow?.name).toBe('from json')
    expect(store.layout.nodes?.bye).toEqual({ x: 300, y: 20 })
    expect(store.layout.nodes?.extra).toBeDefined()
  })

  it('applies auto layout and resets on save', () => {
    const store = setup()
    store.applyAutoLayout()
    expect(store.dirty).toBe(true)
    store.applySavedDefinition({
      ...definition,
      layout: { nodes: { play: { x: 0, y: 0 }, bye: { x: 250, y: 0 } } },
    })
    expect(store.dirty).toBe(false)
    expect(store.layout.nodes?.play).toEqual({ x: 0, y: 0 })
  })
})
