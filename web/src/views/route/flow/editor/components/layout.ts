import dagre from '@dagrejs/dagre'

import type { FlowLayout } from '@/apis/types'

import { pruneLayout, type EditableFlow } from './graph'

const NODE_WIDTH = 240
const NODE_HEIGHT = 96

function validPosition(value: unknown): value is { x: number; y: number } {
  if (!value || typeof value !== 'object') return false
  const position = value as { x?: unknown; y?: unknown }
  return (
    typeof position.x === 'number' &&
    Number.isFinite(position.x) &&
    typeof position.y === 'number' &&
    Number.isFinite(position.y)
  )
}

// autoLayout lays nodes left-to-right with dagre. Cycles are handled by
// dagre's acyclic pass, so looping flows still get a sane picture.
export function autoLayout(flow: EditableFlow): FlowLayout {
  if (flow.nodes.length === 0) return { nodes: {} }
  const graph = new dagre.graphlib.Graph()
  graph.setDefaultEdgeLabel(() => ({}))
  graph.setGraph({ rankdir: 'LR', nodesep: 48, ranksep: 96, marginx: 40, marginy: 40 })
  const known = new Set(flow.nodes.map((node) => node.id))
  for (const node of flow.nodes) {
    graph.setNode(node.id, { width: NODE_WIDTH, height: NODE_HEIGHT })
  }
  for (const node of flow.nodes) {
    for (const transition of node.transitions) {
      if (!known.has(transition.next)) continue
      graph.setEdge(node.id, transition.next)
    }
  }
  dagre.layout(graph)
  const nodes: Record<string, { x: number; y: number }> = {}
  for (const node of flow.nodes) {
    const layoutNode = graph.node(node.id) as { x?: number; y?: number } | undefined
    if (layoutNode && typeof layoutNode.x === 'number' && typeof layoutNode.y === 'number') {
      nodes[node.id] = {
        x: Math.round(layoutNode.x - NODE_WIDTH / 2),
        y: Math.round(layoutNode.y - NODE_HEIGHT / 2),
      }
    } else {
      nodes[node.id] = { x: 40, y: 40 }
    }
  }
  return { nodes }
}

// ensureLayout keeps positions that already exist and computes positions for
// nodes without one (for example flows saved before layout was persisted).
export function ensureLayout(flow: EditableFlow, existing?: FlowLayout | null): FlowLayout {
  if (flow.nodes.length === 0) return { nodes: {} }
  const kept: Record<string, { x: number; y: number }> = {}
  let missing = false
  const existingNodes = existing?.nodes ?? {}
  for (const node of flow.nodes) {
    const position = existingNodes[node.id]
    if (validPosition(position)) {
      kept[node.id] = { x: position.x, y: position.y }
    } else {
      missing = true
    }
  }
  if (!missing) return pruneLayout(flow, { nodes: kept })
  const automatic = autoLayout(flow)
  const merged: Record<string, { x: number; y: number }> = {}
  for (const node of flow.nodes) {
    merged[node.id] =
      kept[node.id] ?? automatic.nodes?.[node.id] ?? { x: 40 + flow.nodes.indexOf(node) * 40, y: 40 }
  }
  return pruneLayout(flow, { nodes: merged })
}

export function positionInLayout(
  flow: EditableFlow,
  layout: FlowLayout,
  nodeId: string,
): { x: number; y: number } {
  const position = layout.nodes?.[nodeId]
  if (validPosition(position)) return { x: position.x, y: position.y }
  const index = flow.nodes.findIndex((node) => node.id === nodeId)
  return { x: 80 + Math.max(0, index) * 260, y: 80 }
}

export function withNodeMoved(layout: FlowLayout, nodeId: string, x: number, y: number): FlowLayout {
  return {
    nodes: {
      ...(layout.nodes ?? {}),
      [nodeId]: { x: Math.round(x), y: Math.round(y) },
    },
  }
}

export function renameLayoutNode(layout: FlowLayout, oldId: string, newId: string): FlowLayout {
  const nodes = { ...(layout.nodes ?? {}) }
  if (nodes[oldId]) {
    nodes[newId] = nodes[oldId]
    delete nodes[oldId]
  }
  return { nodes }
}

export function copyLayoutNode(
  layout: FlowLayout,
  sourceId: string,
  targetId: string,
): FlowLayout {
  const nodes = { ...(layout.nodes ?? {}) }
  const source = nodes[sourceId]
  if (source) {
    nodes[targetId] = { x: source.x + 48, y: source.y + 48 }
  }
  return { nodes }
}

export function removeLayoutNode(layout: FlowLayout, nodeId: string): FlowLayout {
  const nodes = { ...(layout.nodes ?? {}) }
  delete nodes[nodeId]
  return { nodes }
}
