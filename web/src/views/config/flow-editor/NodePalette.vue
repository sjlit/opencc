<script setup lang="ts">
import { computed, ref } from 'vue'

import type { FlowKindInfo } from '@/apis/types'
import { CATEGORIES, kindMeta } from './labels'

const props = withDefaults(
  defineProps<{
    kinds: FlowKindInfo[]
    readonly?: boolean
  }>(),
  { readonly: false },
)

const emit = defineEmits<{
  (event: 'add', runnable: string): void
}>()

const keyword = ref('')

const grouped = computed(() => {
  const term = keyword.value.trim().toLowerCase()
  return CATEGORIES.map((category) => {
    const items = props.kinds
      .filter((kind) => kindMeta(kind.name).category === category.id)
      .filter((kind) => {
        if (!term) return true
        const meta = kindMeta(kind.name)
        return (
          kind.name.toLowerCase().includes(term) ||
          meta.label.toLowerCase().includes(term) ||
          meta.description.toLowerCase().includes(term)
        )
      })
    return { ...category, items }
  }).filter((group) => group.items.length > 0)
})

function onDragStart(event: DragEvent, runnable: string): void {
  if (props.readonly) return
  if (!event.dataTransfer) return
  event.dataTransfer.setData('application/x-opencc-node', runnable)
  event.dataTransfer.setData('text/plain', runnable)
  event.dataTransfer.effectAllowed = 'copy'
}
</script>

<template>
  <div class="node-palette">
    <div class="palette-header">
      <div class="palette-title">节点</div>
      <el-input v-model="keyword" size="small" placeholder="搜索节点" clearable />
    </div>
    <div class="palette-body">
      <div v-for="group in grouped" :key="group.id" class="palette-group">
        <div class="group-title">{{ group.label }}</div>
        <div
          v-for="kind in group.items"
          :key="kind.name"
          class="palette-item"
          :class="{ disabled: props.readonly }"
          :draggable="!props.readonly"
          :title="kindMeta(kind.name).description"
          @dragstart="onDragStart($event, kind.name)"
          @click="!props.readonly && emit('add', kind.name)"
        >
          <span class="item-label">{{ kindMeta(kind.name).label }}</span>
          <span class="item-code">{{ kind.name }}</span>
        </div>
      </div>
      <el-empty v-if="grouped.length === 0" description="没有匹配的节点" :image-size="48" />
    </div>
    <div class="palette-hint">拖拽到画布或点击添加</div>
  </div>
</template>

<style scoped>
.node-palette {
  width: 210px;
  flex: 0 0 210px;
  display: flex;
  flex-direction: column;
  border-right: 1px solid var(--oc-border);
  background: var(--oc-surface);
  min-height: 0;
}

.palette-header {
  padding: 10px;
  display: flex;
  flex-direction: column;
  gap: 8px;
  border-bottom: 1px solid var(--oc-border);
}

.palette-title {
  font-size: 13px;
  font-weight: 600;
}

.palette-body {
  flex: 1;
  overflow: auto;
  padding: 8px;
}

.palette-group + .palette-group {
  margin-top: 10px;
}

.group-title {
  color: var(--oc-text-3);
  font-size: 11px;
  margin-bottom: 4px;
}

.palette-item {
  display: flex;
  flex-direction: column;
  gap: 1px;
  padding: 6px 8px;
  margin-bottom: 4px;
  border: 1px solid var(--oc-border);
  border-radius: 6px;
  cursor: grab;
  user-select: none;
  transition: border-color 0.15s ease, background 0.15s ease;
}

.palette-item:hover {
  border-color: var(--oc-primary);
  background: var(--oc-primary-soft);
}

.palette-item.disabled {
  cursor: not-allowed;
  opacity: 0.6;
}

.item-label {
  font-size: 12px;
  color: var(--oc-text-1);
}

.item-code {
  font-size: 10px;
  color: var(--oc-text-3);
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
}

.palette-hint {
  padding: 8px 10px;
  border-top: 1px solid var(--oc-border);
  color: var(--oc-text-3);
  font-size: 11px;
}
</style>
