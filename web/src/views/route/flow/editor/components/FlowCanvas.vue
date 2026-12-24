<script setup lang="ts">
import { computed, markRaw, ref, watch } from 'vue'
import {
  MarkerType,
  VueFlow,
  useVueFlow,
  type Connection,
  type Edge,
  type EdgeMouseEvent,
  type Node,
  type NodeDragEvent,
  type NodeMouseEvent,
  type NodeTypesObject,
  type EdgeTypesObject,
  type NodeComponent,
  type EdgeComponent,
} from '@vue-flow/core'
import { Background } from '@vue-flow/background'
import { Controls } from '@vue-flow/controls'
import { MiniMap } from '@vue-flow/minimap'
import '@vue-flow/core/dist/style.css'
import '@vue-flow/core/dist/theme-default.css'
import '@vue-flow/controls/dist/style.css'
import '@vue-flow/minimap/dist/style.css'

import type { FlowIssue, FlowKindInfo, FlowLayout } from '@/apis/types'
import type { EditableFlow, EditableNode } from './graph'
import type { FlowEdgeSelection } from '@/stores/flowEditor'
import { nodeOutcomes } from './outcomes'
import { kindMeta } from './labels'
import FlowNodeCard, { type FlowNodeData } from './FlowNodeCard.vue'
import FlowEdge, { type FlowEdgeData } from './FlowEdge.vue'
import { useThemeStore } from '@/stores/theme'

const theme = useThemeStore()
const backgroundPatternColor = computed(() => (theme.resolved === 'dark' ? '#3a4756' : '#cbd5e1'))

const FLOW_CATEGORY_COLORS: Record<string, { light: string; dark: string }> = {
  media: { light: '#2563eb', dark: '#3b82f6' },
  logic: { light: '#7c3aed', dark: '#a78bfa' },
  route: { light: '#16a34a', dark: '#22c55e' },
  subflow: { light: '#d97706', dark: '#f59e0b' },
  control: { light: '#64748b', dark: '#94a3b8' },
}

function miniMapNodeColor(node: Node): string {
  const category = (node.data as FlowNodeData | undefined)?.category ?? 'control'
  const colors = FLOW_CATEGORY_COLORS[category] ?? FLOW_CATEGORY_COLORS.control
  return theme.resolved === 'dark' ? colors.dark : colors.light
}

const props = withDefaults(
  defineProps<{
    flow: EditableFlow
    layout: FlowLayout
    kinds: Record<string, FlowKindInfo>
    errorIssues: FlowIssue[]
    warningIssues: FlowIssue[]
    selectedNodeId?: string | null
    selectedEdge?: FlowEdgeSelection | null
    readonly?: boolean
  }>(),
  {
    selectedNodeId: null,
    selectedEdge: null,
    readonly: false,
  },
)

const emit = defineEmits<{
  (event: 'select-node', nodeId: string): void
  (event: 'select-edge', edge: FlowEdgeSelection): void
  (event: 'select-pane'): void
  (event: 'connect', payload: { source: string; result: string; target: string }): void
  (event: 'move-node', payload: { id: string; x: number; y: number }): void
  (event: 'drop-node', payload: { runnable: string; x: number; y: number }): void
}>()

const nodeTypes: NodeTypesObject = {
  flowNode: markRaw(FlowNodeCard) as unknown as NodeComponent,
}

const edgeTypes: EdgeTypesObject = {
  flowEdge: markRaw(FlowEdge) as unknown as EdgeComponent,
}

const vfNodes = ref<Node[]>([])
const vfEdges = ref<Edge[]>([])

const { screenToFlowCoordinate, fitView } = useVueFlow()

function issueCounts(nodeId: string): { errors: number; warnings: number } {
  let errors = 0
  let warnings = 0
  for (const issue of props.errorIssues) if (issue.node_id === nodeId) errors += 1
  for (const issue of props.warningIssues) if (issue.node_id === nodeId) warnings += 1
  return { errors, warnings }
}

function fallbackPosition(node: EditableNode, index: number): { x: number; y: number } {
  const position = props.layout.nodes?.[node.id]
  if (position && Number.isFinite(position.x) && Number.isFinite(position.y)) return position
  return { x: 80 + index * 260, y: 80 }
}

function rebuild(): void {
  const nodes: Node[] = props.flow.nodes.map((node, index) => {
    const kind = props.kinds[node.runnable]
    const meta = kindMeta(node.runnable)
    const counts = issueCounts(node.id)
    const data: FlowNodeData = {
      nodeId: node.id,
      title: node.title ?? '',
      runnable: node.runnable,
      kindLabel: meta.label,
      category: meta.category,
      isStart: props.flow.start === node.id,
      isFallback: props.flow.fallback === node.id,
      endsRun: kind?.ends_run ?? false,
      outcomes: nodeOutcomes(node, kind),
      errors: counts.errors,
      warnings: counts.warnings,
    }
    return {
      id: node.id,
      type: 'flowNode',
      position: fallbackPosition(node, index),
      data,
      selected: props.selectedNodeId === node.id,
      draggable: !props.readonly,
      connectable: !props.readonly,
    }
  })
  const edges: Edge[] = []
  for (const node of props.flow.nodes) {
    node.transitions.forEach((transition, index) => {
      const hasError = props.errorIssues.some(
        (issue) => issue.node_id === node.id && issue.transition_result === transition.result,
      )
      const hasWarning = props.warningIssues.some(
        (issue) => issue.node_id === node.id && issue.transition_result === transition.result,
      )
      const data: FlowEdgeData = {
        nodeId: node.id,
        result: transition.result,
        hasError,
        hasWarning,
        selected:
          props.selectedEdge?.nodeId === node.id &&
          props.selectedEdge?.result === transition.result,
      }
      edges.push({
        id: `${node.id}::${index}::${transition.result}`,
        source: node.id,
        target: transition.next,
        sourceHandle: transition.result,
        targetHandle: 'in',
        type: 'flowEdge',
        data,
        markerEnd: MarkerType.ArrowClosed,
      })
    })
  }
  vfNodes.value = nodes
  vfEdges.value = edges
}

watch(
  [
    () => props.flow,
    () => props.layout,
    () => props.errorIssues,
    () => props.warningIssues,
    () => props.selectedNodeId,
    () => props.selectedEdge,
  ],
  rebuild,
  { deep: true, immediate: true },
)

function onNodeClick(event: NodeMouseEvent): void {
  emit('select-node', event.node.id)
}

function onEdgeClick(event: EdgeMouseEvent): void {
  const data = event.edge.data as FlowEdgeData | undefined
  if (data?.nodeId && data.result) {
    emit('select-edge', { nodeId: data.nodeId, result: data.result })
    return
  }
  if (event.edge.source && event.edge.sourceHandle) {
    emit('select-edge', { nodeId: event.edge.source, result: String(event.edge.sourceHandle) })
  }
}

function onPaneClick(): void {
  emit('select-pane')
}

function onConnect(connection: Connection): void {
  if (props.readonly) return
  if (!connection.source || !connection.target || !connection.sourceHandle) return
  emit('connect', {
    source: connection.source,
    result: String(connection.sourceHandle),
    target: connection.target,
  })
}

function onNodeDragStop(event: NodeDragEvent): void {
  emit('move-node', {
    id: event.node.id,
    x: event.node.position.x,
    y: event.node.position.y,
  })
}

function onDragOver(event: DragEvent): void {
  if (props.readonly) return
  event.preventDefault()
  if (event.dataTransfer) event.dataTransfer.dropEffect = 'copy'
}

function onDrop(event: DragEvent): void {
  if (props.readonly) return
  event.preventDefault()
  const runnable = event.dataTransfer?.getData('application/x-opencc-node') || ''
  if (!runnable) return
  const point = screenToFlowCoordinate({ x: event.clientX, y: event.clientY })
  emit('drop-node', { runnable, x: point.x - 112, y: point.y - 28 })
}

function focusNode(nodeId: string): void {
  void fitView({ nodes: [nodeId], padding: 0.5, duration: 200 })
}

function fitAll(): void {
  void fitView({ padding: 0.2, duration: 200 })
}

defineExpose({ focusNode, fitAll })
</script>

<template>
  <div class="flow-canvas" @dragover="onDragOver" @drop="onDrop">
    <VueFlow
      v-model:nodes="vfNodes"
      v-model:edges="vfEdges"
      :node-types="nodeTypes"
      :edge-types="edgeTypes"
      :default-viewport="{ x: 40, y: 40, zoom: 0.9 }"
      :min-zoom="0.15"
      :max-zoom="2"
      :delete-key-code="null"
      :nodes-draggable="!props.readonly"
      :nodes-connectable="!props.readonly"
      :edges-updatable="false"
      :connection-radius="28"
      fit-view-on-init
      @node-click="onNodeClick"
      @edge-click="onEdgeClick"
      @pane-click="onPaneClick"
      @connect="onConnect"
      @node-drag-stop="onNodeDragStop"
    >
      <Background :pattern-color="backgroundPatternColor" :gap="18" />
      <Controls :show-interactive="false" />
      <MiniMap pannable zoomable :node-color="miniMapNodeColor" />
    </VueFlow>
  </div>
</template>

<style scoped>
.flow-canvas {
  width: 100%;
  height: 100%;
  min-height: 480px;
  background: var(--oc-surface-2);
}

.flow-canvas :deep(.vue-flow__edge.selected .vue-flow__edge-path) {
  stroke: var(--oc-primary);
}

.flow-canvas :deep(.vue-flow__node) {
  padding: 0;
  border: none;
  background: transparent;
}

.flow-canvas :deep(.vue-flow__handle) {
  width: 10px;
  height: 10px;
}

.flow-canvas :deep(.vue-flow__controls) {
  box-shadow: 0 1px 4px rgba(15, 23, 42, 0.15);
}
</style>
