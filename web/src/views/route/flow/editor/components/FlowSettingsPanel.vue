<script setup lang="ts">
import { computed } from 'vue'
import { Delete, Plus } from '@element-plus/icons-vue'

import { useFlowEditorStore } from '@/stores/flowEditor'
import ScalarField from './fields/ScalarField.vue'

const store = useFlowEditorStore()

const flow = computed(() => store.flow)

const flowIssues = computed(() =>
  store.errorIssues.filter((issue) => !issue.node_id),
)

function nodeLabel(id: string): string {
  const node = flow.value?.nodes.find((item) => item.id === id)
  if (!node) return id || '(未设置)'
  return node.title ? `${node.id}（${node.title}）` : node.id
}

function updateStart(value: string | undefined): void {
  store.setStart(value ?? '')
}

function updateFallback(value: string | undefined): void {
  if (!value) store.clearFallback()
  else store.setFallback(value)
}

function enableDefault(index: number): void {
  const variable = flow.value?.variables[index]
  if (!variable) return
  const type = variable.type ?? 'string'
  const value = type === 'number' ? 0 : type === 'bool' ? false : ''
  store.updateVariable(index, { default: value })
}

function clearDefault(index: number): void {
  store.updateVariable(index, { default: undefined })
}

const variableNames = computed(() =>
  (flow.value?.variables ?? []).map((item) => item.name).filter((name) => name.trim() !== ''),
)

const maxExports = computed(() => store.limits?.max_exports ?? 30)
const maxNodes = computed(() => store.limits?.max_nodes ?? 500)
</script>

<template>
  <div class="settings-panel">
    <template v-if="flow">
      <el-form label-position="top" size="small" class="panel-form">
        <el-form-item label="流程名称">
          <el-input
            :model-value="flow.name"
            maxlength="128"
            show-word-limit
            placeholder="流程显示名称"
            @update:model-value="(value: string) => store.setFlowName(value)"
          />
        </el-form-item>
        <el-form-item label="入口节点" required>
          <el-select
            :model-value="flow.start"
            clearable
            filterable
            placeholder="选择起始节点"
            class="full-width"
            @change="updateStart"
          >
            <el-option
              v-for="node in flow.nodes"
              :key="node.id"
              :label="nodeLabel(node.id)"
              :value="node.id"
            />
          </el-select>
        </el-form-item>
        <el-form-item label="兜底节点">
          <el-select
            :model-value="flow.fallback || ''"
            clearable
            filterable
            placeholder="可选：未命中结果时的兜底节点"
            class="full-width"
            @change="updateFallback"
          >
            <el-option
              v-for="node in flow.nodes"
              :key="node.id"
              :label="nodeLabel(node.id)"
              :value="node.id"
            />
          </el-select>
          <div class="field-hint">没有兜底节点时，未匹配的结果会直接挂断主叫</div>
        </el-form-item>
      </el-form>

      <div v-if="flowIssues.length" class="issue-block">
        <div v-for="(issue, index) in flowIssues" :key="index" class="issue-row">
          <el-tag size="small" type="danger">{{ issue.code }}</el-tag>
          <span>{{ issue.message }}</span>
        </div>
      </div>

      <el-divider content-position="left">流程变量（{{ flow.variables.length }}）</el-divider>
      <div class="variables">
        <div v-if="flow.variables.length === 0" class="empty-hint">未声明变量；模板和条件可以直接使用 call.* 属性</div>
        <div v-for="(variable, index) in flow.variables" :key="index" class="variable-row">
          <div class="variable-line">
            <el-input
              :model-value="variable.name"
              size="small"
              placeholder="变量名"
              @update:model-value="(value: string) => store.updateVariable(index, { name: value })"
            />
            <el-select
              :model-value="variable.type ?? 'string'"
              size="small"
              class="type-select"
              @change="(value: string) => store.updateVariable(index, { type: value })"
            >
              <el-option label="文本" value="string" />
              <el-option label="数字" value="number" />
              <el-option label="布尔" value="bool" />
            </el-select>
            <el-button
              :icon="Delete"
              size="small"
              text
              type="danger"
              @click="store.removeVariable(index)"
            />
          </div>
          <div v-if="variable.default !== undefined" class="variable-default">
            <span class="default-label">默认值</span>
            <ScalarField
              :model-value="variable.default"
              @update:model-value="(value) => store.updateVariable(index, { default: value })"
            />
            <el-button size="small" text @click="clearDefault(index)">不设默认值</el-button>
          </div>
          <div v-else class="variable-default">
            <el-button size="small" text type="primary" :icon="Plus" @click="enableDefault(index)">
              添加默认值
            </el-button>
          </div>
        </div>
        <el-button size="small" :icon="Plus" text type="primary" @click="store.addVariable">
          添加变量
        </el-button>
      </div>

      <el-divider content-position="left">
        导出变量（{{ flow.exports.length }} / {{ maxExports }}）
      </el-divider>
      <div class="exports">
        <div class="field-hint export-hint">
          交接给队列入坐席/转接目标时，把流程变量写到 leg 的 cc_var_* channel 变量
        </div>
        <div v-if="flow.exports.length === 0" class="empty-hint">未声明导出变量</div>
        <div v-for="(item, index) in flow.exports" :key="index" class="export-row">
          <el-select
            :model-value="item.variable"
            size="small"
            filterable
            allow-create
            default-first-option
            placeholder="流程变量"
            @change="(value: string) => store.updateExport(index, { variable: value })"
          >
            <el-option v-for="name in variableNames" :key="name" :label="name" :value="name" />
          </el-select>
          <el-input
            :model-value="item.name"
            size="small"
            placeholder="cc_var_xxx"
            @update:model-value="(value: string) => store.updateExport(index, { name: value })"
          />
          <el-button
            :icon="Delete"
            size="small"
            text
            type="danger"
            @click="store.removeExport(index)"
          />
        </div>
        <el-button
          size="small"
          :icon="Plus"
          text
          type="primary"
          :disabled="flow.exports.length >= maxExports"
          @click="store.addExport"
        >
          添加导出
        </el-button>
      </div>

      <el-divider />
      <div class="flow-facts">
        <span>节点数：{{ flow.nodes.length }} / {{ maxNodes }}</span>
        <span v-if="store.limits">节点 ID 规则：{{ store.limits.node_id_pattern }}</span>
      </div>
    </template>
    <el-empty v-else description="流程尚未加载" :image-size="64" />
  </div>
</template>

<style scoped>
.settings-panel {
  padding: 12px;
  height: 100%;
  overflow: auto;
  box-sizing: border-box;
  font-size: 12px;
}

.panel-form :deep(.el-form-item) {
  margin-bottom: 12px;
}

.panel-form :deep(.el-form-item__label) {
  padding-bottom: 2px;
  line-height: 20px;
  color: var(--oc-text-2);
}

.full-width {
  width: 100% !important;
}

.field-hint {
  color: var(--oc-text-3);
  font-size: 11px;
  line-height: 1.5;
  margin-top: 4px;
}

.empty-hint {
  color: var(--oc-text-3);
  font-size: 11px;
  line-height: 1.6;
  margin-bottom: 6px;
}

.issue-block {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin-bottom: 8px;
}

.issue-row {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  color: var(--oc-danger);
  font-size: 11px;
  line-height: 1.6;
}

.variables,
.exports {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.variable-row {
  border: 1px solid var(--oc-border);
  border-radius: 4px;
  padding: 6px;
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.variable-line {
  display: flex;
  align-items: center;
  gap: 4px;
}

.variable-line .el-input {
  flex: 1;
  min-width: 0;
}

.type-select {
  width: 78px;
  flex: 0 0 auto;
}

.variable-default {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  flex-wrap: wrap;
}

.default-label {
  color: var(--oc-text-2);
  line-height: 24px;
  flex: 0 0 auto;
}

.variable-default :deep(.scalar-field) {
  flex: 1;
  min-width: 180px;
}

.export-hint {
  margin-bottom: 2px;
}

.export-row {
  display: flex;
  align-items: center;
  gap: 4px;
}

.export-row .el-select,
.export-row .el-input {
  flex: 1;
  min-width: 0;
}

.flow-facts {
  display: flex;
  flex-direction: column;
  gap: 4px;
  color: var(--oc-text-3);
  font-size: 11px;
  line-height: 1.5;
}
</style>
