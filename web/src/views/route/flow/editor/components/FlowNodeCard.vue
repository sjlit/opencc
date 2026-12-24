<script setup lang="ts">
import { Handle, Position } from '@vue-flow/core'

import type { OutcomeDescriptor } from './outcomes'

export interface FlowNodeData {
  nodeId: string
  title: string
  runnable: string
  kindLabel: string
  category: string
  isStart: boolean
  isFallback: boolean
  endsRun: boolean
  outcomes: OutcomeDescriptor[]
  errors: number
  warnings: number
}

const props = defineProps<{
  id: string
  data: FlowNodeData
  selected?: boolean
}>()
</script>

<template>
  <div
    class="flow-node"
    :class="[
      `category-${props.data.category}`,
      {
        'is-selected': props.selected,
        'has-error': props.data.errors > 0,
        'has-warning': props.data.errors === 0 && props.data.warnings > 0,
      },
    ]"
  >
    <Handle id="in" type="target" :position="Position.Left" class="node-target-handle" />
    <div class="node-head">
      <span class="node-kind">{{ props.data.kindLabel }}</span>
      <span v-if="props.data.isStart" class="node-badge badge-start">入口</span>
      <span v-if="props.data.isFallback" class="node-badge badge-fallback">兜底</span>
      <span v-if="props.data.errors > 0" class="node-badge badge-error" :title="`${props.data.errors} 个错误`">
        {{ props.data.errors }}
      </span>
      <span
        v-else-if="props.data.warnings > 0"
        class="node-badge badge-warning"
        :title="`${props.data.warnings} 条警告`"
      >
        {{ props.data.warnings }}
      </span>
    </div>
    <div class="node-title">{{ props.data.title || props.data.nodeId }}</div>
    <div v-if="props.data.title" class="node-id">{{ props.data.nodeId }}</div>
    <div v-if="props.data.outcomes.length > 0" class="node-outcomes">
      <div
        v-for="outcome in props.data.outcomes"
        :key="outcome.value"
        class="outcome-row"
        :class="{ 'is-failure': outcome.failure, 'is-custom': outcome.custom }"
      >
        <span class="outcome-label">{{ outcome.value }}</span>
        <Handle
          :id="outcome.value"
          type="source"
          :position="Position.Right"
          class="node-source-handle"
        />
      </div>
    </div>
    <div v-else-if="props.data.endsRun" class="node-terminal">流程在此结束</div>
  </div>
</template>

<style scoped>
.flow-node {
  position: relative;
  width: 224px;
  min-height: 56px;
  border: 1px solid var(--oc-border-strong);
  border-left: 4px solid var(--oc-flow-control);
  border-radius: 8px;
  background: var(--oc-surface);
  box-shadow: 0 1px 3px rgba(15, 23, 42, 0.12);
  font-size: 12px;
  color: var(--oc-text-1);
  box-sizing: border-box;
  transition: box-shadow 0.15s ease, border-color 0.15s ease;
}

.flow-node:hover {
  box-shadow: 0 3px 8px rgba(15, 23, 42, 0.16);
}

.flow-node.is-selected {
  border-color: var(--oc-primary);
  box-shadow: 0 0 0 2px rgba(64, 158, 255, 0.25);
}

.flow-node.has-error {
  border-color: var(--oc-danger);
}

.flow-node.has-warning {
  border-color: var(--oc-warning);
}

.flow-node.category-media {
  border-left-color: var(--oc-primary);
}

.flow-node.category-logic {
  border-left-color: var(--oc-flow-logic);
}

.flow-node.category-route {
  border-left-color: var(--oc-success);
}

.flow-node.category-subflow {
  border-left-color: var(--oc-warning);
}

.flow-node.category-control {
  border-left-color: var(--oc-text-3);
}

.node-head {
  display: flex;
  align-items: center;
  gap: 4px;
  padding: 6px 10px 0;
}

.node-kind {
  font-size: 11px;
  font-weight: 600;
  color: var(--oc-text-2);
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.node-badge {
  flex: 0 0 auto;
  padding: 0 4px;
  border-radius: 3px;
  font-size: 10px;
  line-height: 16px;
  color: #fff;
}

.badge-start {
  background: var(--oc-primary);
}

.badge-fallback {
  background: var(--oc-warning);
}

.badge-error {
  background: var(--oc-danger);
}

.badge-warning {
  background: var(--oc-warning);
}

.node-title {
  padding: 2px 10px 6px;
  font-size: 13px;
  font-weight: 500;
  line-height: 1.4;
  word-break: break-word;
}

.node-id {
  padding: 0 10px 6px;
  color: var(--oc-text-3);
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 11px;
}

.node-outcomes {
  border-top: 1px solid var(--oc-border);
  padding: 4px 0;
}

.outcome-row {
  position: relative;
  display: flex;
  align-items: center;
  justify-content: flex-end;
  padding: 2px 12px 2px 10px;
  min-height: 20px;
  color: var(--oc-text-2);
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 11px;
}

.outcome-row.is-failure .outcome-label {
  color: var(--oc-warning);
}

.outcome-row.is-custom .outcome-label {
  color: var(--oc-primary);
}

.outcome-label {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.node-terminal {
  border-top: 1px solid var(--oc-border);
  padding: 4px 10px;
  color: var(--oc-text-3);
  font-size: 11px;
}

.flow-node :deep(.node-target-handle) {
  left: -6px;
  width: 10px;
  height: 10px;
  background: var(--oc-surface);
  border: 2px solid var(--oc-text-3);
}

.flow-node :deep(.node-source-handle) {
  right: -16px;
  width: 10px;
  height: 10px;
  background: var(--oc-primary);
  border: 2px solid #fff;
}
</style>
