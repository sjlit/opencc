import { computed, ref } from 'vue'
import { defineStore } from 'pinia'

import type {
  FlowDefinition,
  FlowIssue,
  FlowKindInfo,
  FlowKindsLimits,
  FlowValidateResponse,
  FlowWriteRequest,
  FlowVariableDef,
} from '@/apis/types'
import {
  addTransitionToFlow,
  cleanArgumentsPatch,
  cloneData,
  createNodeForKind,
  defaultArguments,
  parseFlowJSON,
  pruneLayout,
  removeNodeFromFlow,
  removeTransitionFromFlow,
  renameNodeInFlow,
  serializeFlow,
  serializeFlowWithLayout,
  toEditableFlow,
  updateTransitionInFlow,
  validNodeID,
  type EditableFlow,
  type EditableNode,
} from '@/views/route/flow/editor/components/graph'
import {
  autoLayout,
  copyLayoutNode,
  ensureLayout,
  removeLayoutNode,
  renameLayoutNode,
  withNodeMoved,
} from '@/views/route/flow/editor/components/layout'
import { mergeIssues, validateDraft } from '@/views/route/flow/editor/components/validation'

export interface FlowEdgeSelection {
  nodeId: string
  result: string
}

interface EditorSnapshot {
  flow: EditableFlow
  layout: { nodes?: Record<string, { x: number; y: number }> }
}

interface MutationOptions {
  coalesceKey?: string
  markValidationStale?: boolean
}

function canonicalState(flow: EditableFlow, layout: { nodes?: Record<string, { x: number; y: number }> }): string {
  const cleanLayout = pruneLayout(flow, layout)
  const sortedNodes: Record<string, { x: number; y: number }> = {}
  for (const key of Object.keys(cleanLayout.nodes ?? {}).sort()) {
    sortedNodes[key] = cleanLayout.nodes![key]
  }
  return JSON.stringify({ flow: serializeFlow(flow), layout: sortedNodes })
}

export const useFlowEditorStore = defineStore('flowEditor', () => {
  const kinds = ref<FlowKindInfo[]>([])
  const limits = ref<FlowKindsLimits | null>(null)
  const flow = ref<EditableFlow | null>(null)
  const layout = ref<{ nodes?: Record<string, { x: number; y: number }> }>({ nodes: {} })
  const baseline = ref('')
  const selectedNodeId = ref<string | null>(null)
  const selectedEdge = ref<FlowEdgeSelection | null>(null)
  const serverValidation = ref<FlowValidateResponse | null>(null)
  const serverValidationStale = ref(false)
  const undoStack = ref<EditorSnapshot[]>([])
  const redoStack = ref<EditorSnapshot[]>([])
  let lastCoalesce: { key: string; at: number } | null = null

  const kindMap = computed<Record<string, FlowKindInfo>>(() => {
    const map: Record<string, FlowKindInfo> = {}
    for (const kind of kinds.value) map[kind.name] = kind
    return map
  })

  const clientIssues = computed<FlowIssue[]>(() => {
    if (!flow.value) return []
    return validateDraft(flow.value, kindMap.value, limits.value)
  })

  const errorIssues = computed<FlowIssue[]>(() => {
    return mergeIssues(clientIssues.value, serverValidation.value?.errors ?? [])
  })

  const warningIssues = computed<FlowIssue[]>(() => {
    return serverValidation.value?.warnings ?? []
  })

  const allIssues = computed<FlowIssue[]>(() => {
    return mergeIssues(errorIssues.value, warningIssues.value)
  })

  const selectedNode = computed<EditableNode | null>(() => {
    if (!flow.value || !selectedNodeId.value) return null
    return flow.value.nodes.find((node) => node.id === selectedNodeId.value) ?? null
  })

  const selectedKind = computed<FlowKindInfo | undefined>(() => {
    if (!selectedNode.value) return undefined
    return kindMap.value[selectedNode.value.runnable]
  })

  const dirty = computed(() => {
    if (!flow.value) return false
    return canonicalState(flow.value, layout.value) !== baseline.value
  })

  const canUndo = computed(() => undoStack.value.length > 0)
  const canRedo = computed(() => redoStack.value.length > 0)

  function snapshot(): EditorSnapshot {
    return {
      flow: cloneData(flow.value as EditableFlow),
      layout: cloneData(layout.value),
    }
  }

  function restore(state: EditorSnapshot): void {
    flow.value = cloneData(state.flow)
    layout.value = cloneData(state.layout)
  }

  function recordBefore(coalesceKey?: string): void {
    if (!flow.value) return
    const now = Date.now()
    if (coalesceKey && lastCoalesce?.key === coalesceKey && now - lastCoalesce.at < 800) {
      lastCoalesce.at = now
      return
    }
    undoStack.value.push(snapshot())
    if (undoStack.value.length > 50) undoStack.value.shift()
    redoStack.value = []
    lastCoalesce = coalesceKey ? { key: coalesceKey, at: now } : null
  }

  function mutate(fn: (draft: EditableFlow) => void, options: MutationOptions = {}): void {
    if (!flow.value) return
    recordBefore(options.coalesceKey)
    fn(flow.value)
    if (options.markValidationStale !== false && serverValidation.value) {
      serverValidationStale.value = true
    }
  }

  function setKinds(kindList: FlowKindInfo[], limitsValue: FlowKindsLimits | null): void {
    kinds.value = kindList
    limits.value = limitsValue
  }

  function loadFromDefinition(def: FlowDefinition): void {
    const editable = toEditableFlow(def)
    const nextLayout = ensureLayout(editable, def.layout ?? null)
    flow.value = editable
    layout.value = nextLayout
    baseline.value = canonicalState(editable, nextLayout)
    selectedNodeId.value = null
    selectedEdge.value = null
    serverValidation.value = null
    serverValidationStale.value = false
    undoStack.value = []
    redoStack.value = []
    lastCoalesce = null
  }

  function clearEditor(): void {
    flow.value = null
    layout.value = { nodes: {} }
    baseline.value = ''
    selectedNodeId.value = null
    selectedEdge.value = null
    serverValidation.value = null
    serverValidationStale.value = false
    undoStack.value = []
    redoStack.value = []
    lastCoalesce = null
  }

  function applyServerValidation(response: FlowValidateResponse): void {
    serverValidation.value = response
    serverValidationStale.value = false
  }

  function clearServerValidation(): void {
    serverValidation.value = null
    serverValidationStale.value = false
  }

  function undo(): void {
    if (!flow.value || undoStack.value.length === 0) return
    const previous = undoStack.value.pop() as EditorSnapshot
    redoStack.value.push(snapshot())
    restore(previous)
    lastCoalesce = null
    if (serverValidation.value) serverValidationStale.value = true
    syncSelectionAfterRestore()
  }

  function redo(): void {
    if (!flow.value || redoStack.value.length === 0) return
    const next = redoStack.value.pop() as EditorSnapshot
    undoStack.value.push(snapshot())
    restore(next)
    lastCoalesce = null
    if (serverValidation.value) serverValidationStale.value = true
    syncSelectionAfterRestore()
  }

  function syncSelectionAfterRestore(): void {
    if (!flow.value) return
    if (selectedNodeId.value && !flow.value.nodes.some((node) => node.id === selectedNodeId.value)) {
      selectedNodeId.value = null
    }
    if (selectedEdge.value) {
      const node = flow.value.nodes.find((item) => item.id === selectedEdge.value?.nodeId)
      if (!node || !node.transitions.some((item) => item.result === selectedEdge.value?.result)) {
        selectedEdge.value = null
      }
    }
  }

  function selectNode(id: string | null): void {
    selectedNodeId.value = id
    selectedEdge.value = null
  }

  function selectEdge(edge: FlowEdgeSelection | null): void {
    selectedEdge.value = edge
    if (edge) selectedNodeId.value = edge.nodeId
  }

  function clearSelection(): void {
    selectedNodeId.value = null
    selectedEdge.value = null
  }

  function addNode(runnable: string, position: { x: number; y: number }): string | null {
    if (!flow.value) return null
    const maxNodes = limits.value?.max_nodes ?? 500
    if (flow.value.nodes.length >= maxNodes) return null
    const node = createNodeForKind(
      runnable,
      kindMap.value[runnable],
      flow.value.nodes.map((item) => item.id),
    )
    mutate((draft) => {
      draft.nodes.push(node)
      if (draft.start.trim() === '') draft.start = node.id
      layout.value = withNodeMoved(layout.value, node.id, position.x, position.y)
    })
    selectedNodeId.value = node.id
    selectedEdge.value = null
    return node.id
  }

  function duplicateNode(nodeId: string): string | null {
    if (!flow.value) return null
    const source = flow.value.nodes.find((node) => node.id === nodeId)
    if (!source) return null
    const maxNodes = limits.value?.max_nodes ?? 500
    if (flow.value.nodes.length >= maxNodes) return null
    const existing = new Set(flow.value.nodes.map((node) => node.id))
    let candidate = `${nodeId}_copy`.slice(0, 60)
    let suffix = 2
    while (existing.has(candidate)) {
      candidate = `${nodeId}_copy${suffix}`.slice(0, 60)
      suffix += 1
    }
    const copy: EditableNode = {
      id: candidate,
      runnable: source.runnable,
      arguments: cloneData(source.arguments),
      transitions: cloneData(source.transitions),
    }
    if (source.title) copy.title = `${source.title} 副本`
    mutate((draft) => {
      draft.nodes.push(copy)
      layout.value = copyLayoutNode(layout.value, nodeId, candidate)
    })
    selectedNodeId.value = candidate
    selectedEdge.value = null
    return candidate
  }

  function removeNode(nodeId: string): void {
    if (!flow.value) return
    mutate((draft) => {
      removeNodeFromFlow(draft, nodeId)
      layout.value = removeLayoutNode(layout.value, nodeId)
    })
    if (selectedNodeId.value === nodeId) selectedNodeId.value = null
    if (selectedEdge.value?.nodeId === nodeId) selectedEdge.value = null
  }

  function renameNode(nodeId: string, nextId: string): string | null {
    if (!flow.value) return '流程尚未加载'
    const trimmed = nextId.trim()
    if (trimmed === nodeId) return null
    if (!validNodeID(trimmed)) {
      return '节点 ID 必须以字母或数字开头，只能包含字母、数字、_、.、-，最长 64 字符'
    }
    if (flow.value.nodes.some((node) => node.id === trimmed)) {
      return `节点 ID ${trimmed} 已存在`
    }
    mutate((draft) => {
      const error = renameNodeInFlow(draft, nodeId, trimmed)
      if (error) return
      layout.value = renameLayoutNode(layout.value, nodeId, trimmed)
    })
    if (selectedNodeId.value === nodeId) selectedNodeId.value = trimmed
    if (selectedEdge.value?.nodeId === nodeId) {
      selectedEdge.value = { ...selectedEdge.value, nodeId: trimmed }
    }
    return null
  }

  function changeNodeRunnable(nodeId: string, runnable: string): void {
    mutate((draft) => {
      const node = draft.nodes.find((item) => item.id === nodeId)
      if (!node) return
      node.runnable = runnable
      node.arguments = defaultArguments(kindMap.value[runnable])
    })
  }

  function updateNodeTitle(nodeId: string, title: string): void {
    mutate(
      (draft) => {
        const node = draft.nodes.find((item) => item.id === nodeId)
        if (!node) return
        if (title === '') delete node.title
        else node.title = title
      },
      { coalesceKey: `title:${nodeId}` },
    )
  }

  function updateArguments(nodeId: string, patch: Record<string, unknown>): void {
    const cleaned = cleanArgumentsPatch(patch)
    const keys = Object.keys(cleaned).sort().join(',')
    mutate(
      (draft) => {
        const node = draft.nodes.find((item) => item.id === nodeId)
        if (!node) return
        for (const [key, value] of Object.entries(cleaned)) {
          if (value === undefined) delete node.arguments[key]
          else node.arguments[key] = value
        }
      },
      { coalesceKey: `arg:${nodeId}:${keys}` },
    )
  }

  function connect(source: string, result: string, target: string): string | null {
    if (!flow.value) return '流程尚未加载'
    const probe = cloneData(flow.value)
    const error = addTransitionToFlow(probe, source, result, target)
    if (error) return error
    mutate((draft) => {
      addTransitionToFlow(draft, source, result, target)
    })
    selectedEdge.value = { nodeId: source, result }
    selectedNodeId.value = source
    return null
  }

  function updateTransition(
    nodeId: string,
    oldResult: string,
    patch: { result?: string; next?: string },
  ): string | null {
    if (!flow.value) return '流程尚未加载'
    const probe = cloneData(flow.value)
    const error = updateTransitionInFlow(probe, nodeId, oldResult, patch)
    if (error) return error
    mutate((draft) => {
      updateTransitionInFlow(draft, nodeId, oldResult, patch)
    })
    const nextResult = patch.result !== undefined ? patch.result.trim() : oldResult
    if (selectedEdge.value?.nodeId === nodeId && selectedEdge.value.result === oldResult) {
      selectedEdge.value = { nodeId, result: nextResult }
    }
    return null
  }

  function removeTransition(nodeId: string, result: string): void {
    mutate((draft) => {
      removeTransitionFromFlow(draft, nodeId, result)
    })
    if (selectedEdge.value?.nodeId === nodeId && selectedEdge.value.result === result) {
      selectedEdge.value = null
    }
  }

  function setStart(nodeId: string): void {
    mutate((draft) => {
      draft.start = nodeId
    })
  }

  function setFallback(nodeId: string): void {
    mutate((draft) => {
      draft.fallback = nodeId
    })
  }

  function clearFallback(): void {
    mutate((draft) => {
      draft.fallback = ''
    })
  }

  function setFlowName(name: string): void {
    mutate(
      (draft) => {
        draft.name = name
      },
      { coalesceKey: 'flow:name' },
    )
  }

  function addVariable(): void {
    mutate(
      (draft) => {
        draft.variables.push({ name: '', type: 'string' })
      },
      { coalesceKey: undefined },
    )
  }

  function updateVariable(index: number, patch: Partial<FlowVariableDef>): void {
    mutate(
      (draft) => {
        const variable = draft.variables[index]
        if (!variable) return
        if (patch.name !== undefined) variable.name = patch.name
        if (patch.type !== undefined) variable.type = patch.type
        if ('default' in patch) {
          if (patch.default === undefined) delete variable.default
          else variable.default = patch.default
        }
      },
      { coalesceKey: `variable:${index}` },
    )
  }

  function removeVariable(index: number): void {
    mutate((draft) => {
      draft.variables.splice(index, 1)
    })
  }

  function addExport(): void {
    mutate((draft) => {
      draft.exports.push({ variable: '', name: '' })
    })
  }

  function updateExport(index: number, patch: { variable?: string; name?: string }): void {
    mutate(
      (draft) => {
        const item = draft.exports[index]
        if (!item) return
        if (patch.variable !== undefined) item.variable = patch.variable
        if (patch.name !== undefined) item.name = patch.name
      },
      { coalesceKey: `export:${index}` },
    )
  }

  function removeExport(index: number): void {
    mutate((draft) => {
      draft.exports.splice(index, 1)
    })
  }

  function moveNode(nodeId: string, x: number, y: number): void {
    mutate(
      () => {
        layout.value = withNodeMoved(layout.value, nodeId, x, y)
      },
      { coalesceKey: `move:${nodeId}`, markValidationStale: false },
    )
  }

  function applyAutoLayout(): void {
    if (!flow.value) return
    const next = autoLayout(flow.value)
    mutate(
      () => {
        layout.value = next
      },
      { markValidationStale: false },
    )
  }

  function applyJson(text: string): string | null {
    if (!flow.value) return '流程尚未加载'
    const parsed = parseFlowJSON(text)
    if ('error' in parsed) return parsed.error
    const nextFlow = parsed.flow
    const before = snapshot()
    undoStack.value.push(before)
    if (undoStack.value.length > 50) undoStack.value.shift()
    redoStack.value = []
    lastCoalesce = null
    flow.value = nextFlow
    layout.value = ensureLayout(nextFlow, layout.value)
    if (serverValidation.value) serverValidationStale.value = true
    syncSelectionAfterRestore()
    return null
  }

  function serializeForSave(): FlowWriteRequest | null {
    if (!flow.value) return null
    return serializeFlowWithLayout(flow.value, ensureLayout(flow.value, layout.value))
  }

  function applySavedDefinition(def: FlowDefinition): void {
    loadFromDefinition(def)
  }

  function resetForTests(): void {
    clearEditor()
    kinds.value = []
    limits.value = null
  }

  return {
    kinds,
    limits,
    flow,
    layout,
    selectedNodeId,
    selectedEdge,
    serverValidation,
    serverValidationStale,
    kindMap,
    clientIssues,
    errorIssues,
    warningIssues,
    allIssues,
    selectedNode,
    selectedKind,
    dirty,
    canUndo,
    canRedo,
    setKinds,
    loadFromDefinition,
    clearEditor,
    applyServerValidation,
    clearServerValidation,
    undo,
    redo,
    selectNode,
    selectEdge,
    clearSelection,
    addNode,
    duplicateNode,
    removeNode,
    renameNode,
    changeNodeRunnable,
    updateNodeTitle,
    updateArguments,
    connect,
    updateTransition,
    removeTransition,
    setStart,
    setFallback,
    clearFallback,
    setFlowName,
    addVariable,
    updateVariable,
    removeVariable,
    addExport,
    updateExport,
    removeExport,
    moveNode,
    applyAutoLayout,
    applyJson,
    serializeForSave,
    applySavedDefinition,
    resetForTests,
  }
})
