<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ArrowDown, ArrowUp } from '@element-plus/icons-vue'

import type { FlowIssue } from '@/apis/types'

const props = withDefaults(
  defineProps<{
    errorIssues: FlowIssue[]
    warningIssues: FlowIssue[]
    stale?: boolean
    validating?: boolean
    hasValidated?: boolean
  }>(),
  {
    stale: false,
    validating: false,
    hasValidated: false,
  },
)

const emit = defineEmits<{
  (event: 'focus', issue: FlowIssue): void
  (event: 'validate'): void
}>()

const expanded = ref(false)

const total = computed(() => props.errorIssues.length + props.warningIssues.length)

watch(
  () => total.value,
  (count, previous) => {
    if (count > 0 && (previous ?? 0) === 0) expanded.value = true
  },
)

function location(issue: FlowIssue): string {
  const parts: string[] = []
  if (issue.node_id) parts.push(`节点 ${issue.node_id}`)
  if (issue.field) parts.push(`字段 ${issue.field}`)
  if (issue.transition_result) parts.push(`连线 ${issue.transition_result}`)
  return parts.join(' · ') || '流程'
}
</script>

<template>
  <div class="validation-panel" :class="{ 'is-collapsed': !expanded }">
    <div class="validation-header">
      <div class="validation-summary">
        <span class="summary-title">校验结果</span>
        <el-tag v-if="props.errorIssues.length > 0" size="small" type="danger">
          {{ props.errorIssues.length }} 个错误
        </el-tag>
        <el-tag v-else-if="props.hasValidated && !props.validating" size="small" type="success">
          校验通过
        </el-tag>
        <el-tag v-if="props.warningIssues.length > 0" size="small" type="warning">
          {{ props.warningIssues.length }} 条警告
        </el-tag>
        <span v-if="props.stale" class="stale-hint">结果已过期，请重新校验</span>
        <span v-else-if="total === 0 && !props.hasValidated" class="hint">点击校验检查流程定义</span>
      </div>
      <div class="validation-actions">
        <el-button size="small" text @click="emit('validate')" :loading="props.validating">
          校验
        </el-button>
        <el-button
          v-if="total > 0"
          size="small"
          text
          :icon="expanded ? ArrowDown : ArrowUp"
          @click="expanded = !expanded"
        >
          {{ expanded ? '收起' : '展开' }}
        </el-button>
      </div>
    </div>
    <div v-if="expanded && total > 0" class="validation-body">
      <div
        v-for="(issue, index) in props.errorIssues"
        :key="`e-${index}`"
        class="issue-row issue-row--error"
        @click="emit('focus', issue)"
      >
        <el-tag size="small" type="danger">{{ issue.code }}</el-tag>
        <span class="issue-location">{{ location(issue) }}</span>
        <span class="issue-message">{{ issue.message }}</span>
      </div>
      <div
        v-for="(issue, index) in props.warningIssues"
        :key="`w-${index}`"
        class="issue-row issue-row--warning"
        @click="emit('focus', issue)"
      >
        <el-tag size="small" type="warning">{{ issue.code }}</el-tag>
        <span class="issue-location">{{ location(issue) }}</span>
        <span class="issue-message">{{ issue.message }}</span>
      </div>
    </div>
  </div>
</template>

<style scoped>
.validation-panel {
  border-top: 1px solid var(--oc-border);
  background: var(--oc-surface);
  font-size: 12px;
  flex: 0 0 auto;
  max-height: 190px;
  display: flex;
  flex-direction: column;
}

.validation-panel.is-collapsed {
  max-height: none;
}

.validation-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 6px 10px;
}

.validation-summary {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  flex-wrap: wrap;
}

.summary-title {
  font-weight: 600;
  color: var(--oc-text-1);
}

.hint,
.stale-hint {
  color: var(--oc-text-3);
  font-size: 11px;
}

.stale-hint {
  color: var(--oc-warning);
}

.validation-actions {
  display: flex;
  align-items: center;
  gap: 2px;
  flex: 0 0 auto;
}

.validation-body {
  overflow: auto;
  padding: 0 10px 8px;
  border-top: 1px solid var(--oc-surface-hover);
}

.issue-row {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  padding: 4px 2px;
  cursor: pointer;
  line-height: 1.6;
  border-radius: 3px;
}

.issue-row:hover {
  background: var(--oc-bg-page);
}

.issue-row--error {
  color: var(--oc-danger);
}

.issue-row--warning {
  color: var(--oc-warning);
}

.issue-location {
  flex: 0 0 auto;
  color: var(--oc-text-2);
  white-space: nowrap;
}

.issue-message {
  flex: 1;
  min-width: 0;
  word-break: break-word;
}
</style>
