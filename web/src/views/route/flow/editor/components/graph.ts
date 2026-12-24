import type {
  FlowDefinition,
  FlowExportDef,
  FlowKindInfo,
  FlowLayout,
  FlowNodeDef,
  FlowTransition,
  FlowVariableDef,
  FlowWriteRequest,
} from '@/apis/types'

export interface EditableNode {
  id: string
  title?: string
  runnable: string
  arguments: Record<string, unknown>
  transitions: FlowTransition[]
}

export interface EditableFlow {
  name: string
  start: string
  fallback: string
  variables: FlowVariableDef[]
  exports: FlowExportDef[]
  nodes: EditableNode[]
}

const NODE_ID_RE = /^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$/

export function isPlainObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

export function cloneData<T>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T
}

function cleanValue(value: unknown): unknown {
  if (Array.isArray(value)) {
    return value.map((item) => cleanValue(item))
  }
  if (isPlainObject(value)) {
    const result: Record<string, unknown> = {}
    for (const [key, item] of Object.entries(value)) {
      if (item === undefined) continue
      result[key] = cleanValue(item)
    }
    return result
  }
  return value
}

export function cleanArgumentsPatch(patch: Record<string, unknown>): Record<string, unknown> {
  const result: Record<string, unknown> = {}
  for (const [key, value] of Object.entries(patch)) {
    result[key] = value === undefined ? undefined : cleanValue(value)
  }
  return result
}

function cloneArguments(raw: unknown): Record<string, unknown> {
  if (!isPlainObject(raw)) return {}
  return cleanValue(raw) as Record<string, unknown>
}

function cloneTransitions(raw: unknown): FlowTransition[] {
  if (!Array.isArray(raw)) return []
  return raw.filter(isPlainObject).map((item) => ({
    result: typeof item.result === 'string' ? item.result : '',
    next: typeof item.next === 'string' ? item.next : '',
  }))
}

function cloneVariables(raw: unknown): FlowVariableDef[] {
  if (!Array.isArray(raw)) return []
  return raw.filter(isPlainObject).map((item) => {
    const variable: FlowVariableDef = {
      name: typeof item.name === 'string' ? item.name : '',
    }
    if (typeof item.type === 'string') variable.type = item.type
    if (item.default !== undefined) variable.default = cleanValue(item.default)
    return variable
  })
}

function cloneExports(raw: unknown): FlowExportDef[] {
  if (!Array.isArray(raw)) return []
  return raw.filter(isPlainObject).map((item) => ({
    variable: typeof item.variable === 'string' ? item.variable : '',
    name: typeof item.name === 'string' ? item.name : '',
  }))
}

export function toEditableFlow(def: FlowDefinition | FlowWriteRequest): EditableFlow {
  const nodes = (def.nodes ?? []).map((node: FlowNodeDef) => {
    const editable: EditableNode = {
      id: typeof node.id === 'string' ? node.id : '',
      runnable: typeof node.runnable === 'string' ? node.runnable : '',
      arguments: cloneArguments(node.arguments),
      transitions: cloneTransitions(node.transitions),
    }
    if (typeof node.title === 'string' && node.title !== '') editable.title = node.title
    return editable
  })
  return {
    name: typeof def.name === 'string' ? def.name : '',
    start: typeof def.start === 'string' ? def.start : '',
    fallback: typeof def.fallback === 'string' ? def.fallback : '',
    variables: cloneVariables(def.variables),
    exports: cloneExports(def.exports),
    nodes,
  }
}

function serializeNode(node: EditableNode): FlowNodeDef {
  const result: FlowNodeDef = {
    id: node.id,
    runnable: node.runnable,
  }
  if (node.title && node.title.trim() !== '') result.title = node.title
  const args = cleanValue(node.arguments) as Record<string, unknown>
  if (Object.keys(args).length > 0) result.arguments = args
  const transitions = node.transitions.map((item) => ({ result: item.result, next: item.next }))
  if (transitions.length > 0) result.transitions = transitions
  return result
}

export function serializeFlow(flow: EditableFlow): FlowWriteRequest {
  const result: FlowWriteRequest = {
    name: flow.name,
    start: flow.start,
    nodes: flow.nodes.map(serializeNode),
  }
  if (flow.fallback.trim() !== '') result.fallback = flow.fallback
  if (flow.variables.length > 0) {
    result.variables = flow.variables.map((item) => {
      const variable: FlowVariableDef = { name: item.name }
      if (item.type) variable.type = item.type
      if (item.default !== undefined) variable.default = cleanValue(item.default)
      return variable
    })
  }
  if (flow.exports.length > 0) {
    result.exports = flow.exports.map((item) => ({ variable: item.variable, name: item.name }))
  }
  return result
}

export function serializeFlowWithLayout(flow: EditableFlow, layout: FlowLayout): FlowWriteRequest {
  const result = serializeFlow(flow)
  const nodes = pruneLayout(flow, layout).nodes ?? {}
  if (Object.keys(nodes).length > 0) result.layout = { nodes }
  return result
}

export function pruneLayout(flow: EditableFlow, layout: FlowLayout): FlowLayout {
  const result: FlowLayout = { nodes: {} }
  const known = new Set(flow.nodes.map((node) => node.id))
  for (const [id, position] of Object.entries(layout.nodes ?? {})) {
    if (!known.has(id)) continue
    if (!position || !Number.isFinite(position.x) || !Number.isFinite(position.y)) continue
    result.nodes![id] = { x: Math.round(position.x * 100) / 100, y: Math.round(position.y * 100) / 100 }
  }
  return result
}

export function validNodeID(id: string): boolean {
  return NODE_ID_RE.test(id)
}

export function uniqueNodeID(runnable: string, existing: Iterable<string>): string {
  const taken = new Set(existing)
  let base = runnable.replace(/[^A-Za-z0-9_.-]/g, '') || 'node'
  if (!/^[A-Za-z0-9]/.test(base)) base = `n_${base}`
  base = base.slice(0, 56)
  if (!taken.has(base)) return base
  for (let i = 2; i < 10000; i += 1) {
    const candidate = `${base}_${i}`
    if (!taken.has(candidate)) return candidate
  }
  return `${base}_${Date.now()}`
}

export function defaultArguments(kind?: FlowKindInfo): Record<string, unknown> {
  const args: Record<string, unknown> = {}
  if (!kind) return args
  for (const field of kind.fields) {
    if (field.default !== undefined) args[field.name] = cleanValue(field.default)
  }
  // transfer mode has no tag default because it is a required enum; pick the
  // common device mode so a freshly dropped node is immediately usable.
  if (kind.name === 'transfer' && args.transfer_mode === undefined) {
    args.transfer_mode = 'device'
  }
  return args
}

export function createNodeForKind(
  runnable: string,
  kind: FlowKindInfo | undefined,
  existingIds: Iterable<string>,
  id?: string,
): EditableNode {
  const taken = new Set(existingIds)
  const nodeId = id ?? uniqueNodeID(runnable, taken)
  return {
    id: nodeId,
    runnable,
    arguments: defaultArguments(kind),
    transitions: [],
  }
}

export function findNode(flow: EditableFlow, id: string): EditableNode | undefined {
  return flow.nodes.find((node) => node.id === id)
}

export function renameNodeInFlow(flow: EditableFlow, oldId: string, newId: string): string | null {
  const trimmed = newId.trim()
  if (!validNodeID(trimmed)) {
    return '节点 ID 必须以字母或数字开头，只能包含字母、数字、_、.、-，最长 64 字符'
  }
  if (trimmed === oldId) return null
  if (flow.nodes.some((node) => node.id === trimmed)) {
    return `节点 ID ${trimmed} 已存在`
  }
  const node = flow.nodes.find((item) => item.id === oldId)
  if (!node) return '节点不存在'
  node.id = trimmed
  for (const item of flow.nodes) {
    for (const transition of item.transitions) {
      if (transition.next === oldId) transition.next = trimmed
    }
  }
  if (flow.start === oldId) flow.start = trimmed
  if (flow.fallback === oldId) flow.fallback = trimmed
  return null
}

export function removeNodeFromFlow(flow: EditableFlow, nodeId: string): void {
  flow.nodes = flow.nodes.filter((node) => node.id !== nodeId)
  for (const node of flow.nodes) {
    node.transitions = node.transitions.filter((transition) => transition.next !== nodeId)
  }
  if (flow.start === nodeId) flow.start = ''
  if (flow.fallback === nodeId) flow.fallback = ''
}

export function addTransitionToFlow(
  flow: EditableFlow,
  source: string,
  result: string,
  target: string,
): string | null {
  const value = result.trim()
  if (value === '') return '结果不能为空'
  if (value !== result) return '结果不能包含前后空白'
  const sourceNode = flow.nodes.find((node) => node.id === source)
  if (!sourceNode) return '源节点不存在'
  if (!flow.nodes.some((node) => node.id === target)) return '目标节点不存在'
  if (sourceNode.runnable === 'return') return 'return 节点不能配置出边'
  if (sourceNode.transitions.some((item) => item.result === value)) {
    return `节点 ${source} 已有结果 ${value} 的边`
  }
  sourceNode.transitions.push({ result: value, next: target })
  return null
}

export function updateTransitionInFlow(
  flow: EditableFlow,
  nodeId: string,
  oldResult: string,
  patch: { result?: string; next?: string },
): string | null {
  const node = flow.nodes.find((item) => item.id === nodeId)
  if (!node) return '节点不存在'
  const transition = node.transitions.find((item) => item.result === oldResult)
  if (!transition) return '边不存在'
  const nextResult = patch.result !== undefined ? patch.result.trim() : transition.result
  if (nextResult === '') return '结果不能为空'
  if (patch.result !== undefined && patch.result !== nextResult) {
    return '结果不能包含前后空白'
  }
  if (
    nextResult !== oldResult &&
    node.transitions.some((item) => item.result === nextResult)
  ) {
    return `节点 ${nodeId} 已有结果 ${nextResult} 的边`
  }
  const nextTarget = patch.next !== undefined ? patch.next : transition.next
  if (!flow.nodes.some((item) => item.id === nextTarget)) return '目标节点不存在'
  transition.result = nextResult
  transition.next = nextTarget
  return null
}

export function removeTransitionFromFlow(flow: EditableFlow, nodeId: string, result: string): void {
  const node = flow.nodes.find((item) => item.id === nodeId)
  if (!node) return
  node.transitions = node.transitions.filter((item) => item.result !== result)
}

export function parseFlowJSON(text: string): { flow: EditableFlow } | { error: string } {
  let parsed: unknown
  try {
    parsed = JSON.parse(text)
  } catch (error) {
    return { error: `JSON 语法错误：${error instanceof Error ? error.message : '无法解析'}` }
  }
  if (!isPlainObject(parsed)) return { error: '流程定义必须是 JSON 对象' }
  if (!Array.isArray(parsed.nodes)) return { error: '流程定义必须包含 nodes 数组' }
  if (typeof parsed.start !== 'string') return { error: '流程定义必须包含字符串 start' }
  if (parsed.name !== undefined && typeof parsed.name !== 'string') {
    return { error: 'name 必须是字符串' }
  }
  if (parsed.fallback !== undefined && typeof parsed.fallback !== 'string') {
    return { error: 'fallback 必须是字符串' }
  }
  if (parsed.variables !== undefined && !Array.isArray(parsed.variables)) {
    return { error: 'variables 必须是数组' }
  }
  if (parsed.exports !== undefined && !Array.isArray(parsed.exports)) {
    return { error: 'exports 必须是数组' }
  }

  const seen = new Set<string>()
  const nodes: EditableNode[] = []
  for (let index = 0; index < parsed.nodes.length; index += 1) {
    const raw = parsed.nodes[index]
    if (!isPlainObject(raw)) return { error: `第 ${index + 1} 个节点必须是对象` }
    if (typeof raw.id !== 'string' || raw.id.trim() === '') {
      return { error: `第 ${index + 1} 个节点缺少 id，无法在画布中显示` }
    }
    if (seen.has(raw.id)) return { error: `节点 id ${raw.id} 重复` }
    seen.add(raw.id)
    if (raw.runnable !== undefined && typeof raw.runnable !== 'string') {
      return { error: `节点 ${raw.id} 的 runnable 必须是字符串` }
    }
    if (raw.transitions !== undefined && !Array.isArray(raw.transitions)) {
      return { error: `节点 ${raw.id} 的 transitions 必须是数组` }
    }
    const node: EditableNode = {
      id: raw.id,
      runnable: typeof raw.runnable === 'string' ? raw.runnable : '',
      arguments: cloneArguments(raw.arguments),
      transitions: cloneTransitions(raw.transitions),
    }
    if (typeof raw.title === 'string' && raw.title !== '') node.title = raw.title
    nodes.push(node)
  }

  const variables: FlowVariableDef[] = []
  for (const raw of (parsed.variables as unknown[] | undefined) ?? []) {
    if (!isPlainObject(raw)) return { error: 'variables 的元素必须是对象' }
    const variable: FlowVariableDef = {
      name: typeof raw.name === 'string' ? raw.name : '',
    }
    if (typeof raw.type === 'string') variable.type = raw.type
    if (raw.default !== undefined) variable.default = cleanValue(raw.default)
    variables.push(variable)
  }
  const exportsList: FlowExportDef[] = []
  for (const raw of (parsed.exports as unknown[] | undefined) ?? []) {
    if (!isPlainObject(raw)) return { error: 'exports 的元素必须是对象' }
    exportsList.push({
      variable: typeof raw.variable === 'string' ? raw.variable : '',
      name: typeof raw.name === 'string' ? raw.name : '',
    })
  }

  return {
    flow: {
      name: typeof parsed.name === 'string' ? parsed.name : '',
      start: parsed.start,
      fallback: typeof parsed.fallback === 'string' ? parsed.fallback : '',
      variables,
      exports: exportsList,
      nodes,
    },
  }
}

export function flowAsJSONText(flow: EditableFlow): string {
  return JSON.stringify(serializeFlow(flow), null, 2)
}
