import { describe, expect, it } from 'vitest'

import { toEditableFlow } from './graph'
import {
  autoLayout,
  copyLayoutNode,
  ensureLayout,
  renameLayoutNode,
  withNodeMoved,
} from './layout'

const flow = toEditableFlow({
  id: 'x',
  name: 'x',
  start: 'a',
  nodes: [
    { id: 'a', runnable: 'playback', transitions: [{ result: '@success', next: 'b' }] },
    { id: 'b', runnable: 'hangup' },
  ],
})

describe('flow layout', () => {
  it('auto-layouts every node with finite coordinates', () => {
    const layout = autoLayout(flow)
    for (const node of flow.nodes) {
      const position = layout.nodes?.[node.id]
      expect(position).toBeDefined()
      expect(Number.isFinite(position?.x)).toBe(true)
      expect(Number.isFinite(position?.y)).toBe(true)
    }
    expect(layout.nodes?.a.x).toBeLessThan(layout.nodes?.b.x ?? 0)
  })

  it('keeps existing positions and fills missing ones', () => {
    const layout = ensureLayout(flow, { nodes: { a: { x: 500, y: 600 } } })
    expect(layout.nodes?.a).toEqual({ x: 500, y: 600 })
    expect(layout.nodes?.b).toBeDefined()
  })

  it('updates, renames and copies node positions', () => {
    const layout = { nodes: { a: { x: 10, y: 20 } } }
    expect(withNodeMoved(layout, 'b', 30.4, 40.6).nodes?.b).toEqual({ x: 30, y: 41 })
    const renamed = renameLayoutNode(layout, 'a', 'start')
    expect(renamed.nodes?.start).toEqual({ x: 10, y: 20 })
    expect(renamed.nodes?.a).toBeUndefined()
    expect(copyLayoutNode(layout, 'a', 'copy').nodes?.copy).toEqual({ x: 58, y: 68 })
  })
})
