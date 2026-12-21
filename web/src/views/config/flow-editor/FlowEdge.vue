<script setup lang="ts">
import { computed } from 'vue'
import { BaseEdge, getBezierPath, type Position } from '@vue-flow/core'

export interface FlowEdgeData {
  nodeId: string
  result: string
  hasError?: boolean
  hasWarning?: boolean
  selected?: boolean
}

const props = defineProps<{
  id: string
  sourceX: number
  sourceY: number
  targetX: number
  targetY: number
  sourcePosition: Position
  targetPosition: Position
  selected?: boolean
  data?: FlowEdgeData
  markerEnd?: string
}>()

const path = computed(() => {
  const [edgePath, labelX, labelY] = getBezierPath({
    sourceX: props.sourceX,
    sourceY: props.sourceY,
    targetX: props.targetX,
    targetY: props.targetY,
    sourcePosition: props.sourcePosition,
    targetPosition: props.targetPosition,
  })
  return { edgePath, labelX, labelY }
})
</script>

<template>
  <g
    class="flow-edge"
    :class="{
      'is-selected': props.selected || props.data?.selected,
      'has-error': props.data?.hasError,
      'has-warning': !props.data?.hasError && props.data?.hasWarning,
    }"
  >
    <BaseEdge
      :id="props.id"
      :path="path.edgePath"
      :marker-end="props.markerEnd"
      :interaction-width="18"
      class="flow-edge-path"
    />
    <text
      class="flow-edge-label"
      :class="{
        'is-selected': props.selected || props.data?.selected,
        'has-error': props.data?.hasError,
        'has-warning': !props.data?.hasError && props.data?.hasWarning,
      }"
      :x="path.labelX"
      :y="path.labelY"
      text-anchor="middle"
      dominant-baseline="middle"
    >
      {{ props.data?.result ?? '' }}
    </text>
  </g>
</template>

<style scoped>
.flow-edge :deep(.vue-flow__edge-path) {
  stroke: #94a3b8;
  stroke-width: 1.5;
}

.flow-edge.is-selected :deep(.vue-flow__edge-path) {
  stroke: #409eff;
  stroke-width: 2.5;
}

.flow-edge.has-error :deep(.vue-flow__edge-path) {
  stroke: #f56c6c;
  stroke-width: 2;
}

.flow-edge.has-warning :deep(.vue-flow__edge-path) {
  stroke: #e6a23c;
  stroke-width: 2;
}

.flow-edge-label {
  font-size: 11px;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  fill: #475569;
  stroke: #fff;
  stroke-width: 4px;
  paint-order: stroke;
  cursor: pointer;
  pointer-events: all;
  user-select: none;
}

.flow-edge-label.is-selected {
  fill: #409eff;
}

.flow-edge-label.has-error {
  fill: #f56c6c;
}

.flow-edge-label.has-warning {
  fill: #e6a23c;
}
</style>
