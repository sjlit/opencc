<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { CopyDocument, Delete, Plus } from '@element-plus/icons-vue'

import { listFlows } from '@/apis/flows'
import { listQueues } from '@/apis/queues'
import type { FlowFieldInfo, FlowSummary } from '@/apis/types'
import { useFlowEditorStore } from '@/stores/flowEditor'
import { COMMON_CAUSES, fieldHelp, fieldLabel, kindLabel } from './labels'
import { resultOptions } from './outcomes'
import ScalarField from './fields/ScalarField.vue'
import ScalarListField from './fields/ScalarListField.vue'
import StringMapField from './fields/StringMapField.vue'

const store = useFlowEditorStore()

const flows = ref<FlowSummary[]>([])
const queueNames = ref<string[]>([])
const nodeIdInput = ref('')
const newNodeResult = ref('')
const newNodeTarget = ref('')

const CONDITION_OPERATORS = ['equals', 'not_equals', 'in', 'matches', 'empty'] as const
type ConditionOperator = (typeof CONDITION_OPERATORS)[number]

function hasKey(obj: Record<string, unknown>, key: string): boolean {
  return Object.prototype.hasOwnProperty.call(obj, key)
}

const node = computed(() => store.selectedNode)
const kind = computed(() => store.selectedKind)

const edgeInfo = computed(() => {
  const selection = store.selectedEdge
  if (!selection || !store.flow) return null
  const source = store.flow.nodes.find((item) => item.id === selection.nodeId)
  if (!source) return null
  const transition = source.transitions.find((item) => item.result === selection.result)
  if (!transition) return null
  return {
    source,
    transition,
    kind: store.kindMap[source.runnable],
  }
})

watch(
  () => store.selectedNodeId,
  () => {
    nodeIdInput.value = node.value?.id ?? ''
    newNodeResult.value = ''
    newNodeTarget.value = ''
  },
  { immediate: true },
)

onMounted(() => {
  void listFlows()
    .then((response) => {
      flows.value = response.flows
    })
    .catch(() => undefined)
  void listQueues()
    .then((response) => {
      queueNames.value = (response.queues ?? []).map((item) => item.name)
    })
    .catch(() => undefined)
})

const visibleFields = computed<FlowFieldInfo[]>(() => {
  if (!node.value || !kind.value) return []
  const args = node.value.arguments
  return kind.value.fields.filter((field) => {
    if (node.value?.runnable === 'condition' && (CONDITION_OPERATORS as readonly string[]).includes(field.name)) {
      return false
    }
    if (node.value?.runnable === 'transfer') {
      const mode = typeof args.transfer_mode === 'string' ? args.transfer_mode : 'device'
      if (mode === 'device' && field.name === 'context') return false
      if (mode !== 'device' && (field.name === 'target_domain' || field.name === 'timeout_seconds')) {
        return false
      }
    }
    if (node.value?.runnable === 'queue' && field.name === 'dtmf_variable' && args.dtmf !== true) {
      return false
    }
    return true
  })
})

const extraArguments = computed<string[]>(() => {
  if (!node.value || !kind.value) return []
  const known = new Set(kind.value.fields.map((field) => field.name))
  return Object.keys(node.value.arguments).filter((key) => !known.has(key))
})

const conditionOperator = computed<ConditionOperator | ''>(() => {
  const args = node.value?.arguments ?? {}
  return CONDITION_OPERATORS.find((operator) => hasKey(args, operator)) ?? ''
})

const conditionEmpty = computed<boolean>(() => Boolean(node.value?.arguments.empty))

const templateVariables = computed<string[]>(() => {
  const names = new Set<string>(store.limits?.call_attributes ?? [])
  for (const variable of store.flow?.variables ?? []) {
    if (variable.name.trim() !== '') names.add(variable.name)
  }
  return [...names]
})

function fieldIssues(fieldName: string) {
  if (!node.value) return []
  return store.allIssues.filter(
    (issue) => issue.node_id === node.value?.id && issue.field === fieldName,
  )
}

function nodeGeneralIssues() {
  if (!node.value) return []
  const results = new Set(node.value.transitions.map((item) => item.result))
  return store.allIssues.filter((issue) => {
    if (issue.node_id !== node.value?.id || issue.field) return false
    if (!issue.transition_result) return true
    return !results.has(issue.transition_result)
  })
}

function edgeIssues() {
  const info = edgeInfo.value
  if (!info) return []
  return store.allIssues.filter(
    (issue) =>
      issue.node_id === info.source.id &&
      issue.transition_result === info.transition.result,
  )
}

function argValue(fieldName: string): unknown {
  return node.value?.arguments[fieldName]
}

function setArg(fieldName: string, value: unknown): void {
  if (!node.value) return
  store.updateArguments(node.value.id, { [fieldName]: value })
}

function stringArg(fieldName: string): string {
  const value = argValue(fieldName)
  if (typeof value === 'string') return value
  if (value === undefined || value === null) return ''
  return String(value)
}

function numberArg(fieldName: string): number | undefined {
  const value = argValue(fieldName)
  if (typeof value === 'number') return value
  if (typeof value === 'string' && value.trim() !== '' && Number.isFinite(Number(value))) {
    return Number(value)
  }
  return undefined
}

function boolArg(fieldName: string): boolean {
  return argValue(fieldName) === true
}

function updateStringArg(fieldName: string, value: string): void {
  setArg(fieldName, value)
}

function handleEnumChange(fieldName: string, value: string): void {
  if (!node.value) return
  if (node.value.runnable === 'transfer' && fieldName === 'transfer_mode') {
    const patch: Record<string, unknown> = { transfer_mode: value }
    if (value === 'dialplan') {
      patch.target_domain = undefined
      patch.timeout_seconds = undefined
    } else {
      patch.context = undefined
    }
    store.updateArguments(node.value.id, patch)
    return
  }
  setArg(fieldName, value)
}

function handleBoolChange(fieldName: string, value: boolean): void {
  if (!node.value) return
  if (node.value.runnable === 'queue' && fieldName === 'dtmf' && !value) {
    store.updateArguments(node.value.id, { dtmf: false, dtmf_variable: undefined })
    return
  }
  setArg(fieldName, value)
}

function updateNumberArg(fieldName: string, value: number | undefined): void {
  setArg(fieldName, value === undefined || value === null || Number.isNaN(value) ? undefined : value)
}

function insertVariable(fieldName: string, token: string): void {
  if (!token) return
  setArg(fieldName, `${stringArg(fieldName)}\${${token}}`)
}

function setConditionOperator(operator: ConditionOperator): void {
  if (!node.value) return
  const patch: Record<string, unknown> = {}
  for (const name of CONDITION_OPERATORS) patch[name] = undefined
  if (operator === 'in') patch.in = ['']
  else if (operator === 'matches') patch.matches = ''
  else if (operator === 'empty') patch.empty = true
  else patch[operator] = ''
  store.updateArguments(node.value.id, patch)
}

function setConditionOperatorValue(value: unknown): void {
  if (!node.value || conditionOperator.value === '') return
  setArg(conditionOperator.value, value)
}

function handleNodeIdChange(): void {
  if (!node.value) return
  const error = store.renameNode(node.value.id, nodeIdInput.value)
  if (error) {
    ElMessage.error(error)
    nodeIdInput.value = node.value.id
  }
}

async function handleRunnableChange(runnable: string): Promise<void> {
  if (!node.value || node.value.runnable === runnable) return
  try {
    await ElMessageBox.confirm(
      `切换节点类型会清空当前参数（${kindLabel(node.value.runnable)} → ${kindLabel(runnable)}），已配置的连线会保留。确认切换？`,
      '切换节点类型',
      { type: 'warning', confirmButtonText: '切换', cancelButtonText: '取消' },
    )
  } catch {
    return
  }
  store.changeNodeRunnable(node.value.id, runnable)
}

async function handleRemoveNode(): Promise<void> {
  if (!node.value) return
  try {
    await ElMessageBox.confirm(
      `删除节点 ${node.value.id}？引用它的连线、入口或兜底设置会一并清理。`,
      '删除节点',
      { type: 'warning', confirmButtonText: '删除', cancelButtonText: '取消' },
    )
  } catch {
    return
  }
  store.removeNode(node.value.id)
}

function handleDuplicateNode(): void {
  if (!node.value) return
  const id = store.duplicateNode(node.value.id)
  if (!id) ElMessage.warning('已达到节点上限，无法复制')
}

function removeExtraArgument(name: string): void {
  if (!node.value) return
  store.updateArguments(node.value.id, { [name]: undefined })
}

function addTransition(): void {
  if (!node.value) return
  const result = newNodeResult.value.trim()
  const target = newNodeTarget.value
  if (result === '') {
    ElMessage.warning('请输入结果（例如 @success、@error、1）')
    return
  }
  if (!target) {
    ElMessage.warning('请选择目标节点')
    return
  }
  const error = store.connect(node.value.id, result, target)
  if (error) {
    ElMessage.error(error)
    return
  }
  newNodeResult.value = ''
  newNodeTarget.value = ''
}

function selectTransition(result: string): void {
  if (!node.value) return
  store.selectEdge({ nodeId: node.value.id, result })
}

function removeTransition(result: string): void {
  if (!node.value) return
  store.removeTransition(node.value.id, result)
}

function nodeLabel(id: string): string {
  const target = store.flow?.nodes.find((item) => item.id === id)
  if (!target) return id || '(空)'
  return target.title ? `${target.id}（${target.title}）` : target.id
}

function parentNodeLabel(nodeId: string): string {
  return nodeLabel(nodeId)
}

const edgeResultOptions = computed<string[]>(() => {
  const info = edgeInfo.value
  if (!info) return []
  const values = resultOptions(info.source, info.kind)
  if (!values.includes(info.transition.result)) values.unshift(info.transition.result)
  return values
})

function updateEdgeResult(result: string): void {
  const info = edgeInfo.value
  if (!info) return
  const error = store.updateTransition(info.source.id, info.transition.result, { result })
  if (error) ElMessage.error(error)
}

function updateEdgeTarget(target: string): void {
  const info = edgeInfo.value
  if (!info) return
  const error = store.updateTransition(info.source.id, info.transition.result, { next: target })
  if (error) ElMessage.error(error)
}

function removeSelectedEdge(): void {
  const info = edgeInfo.value
  if (!info) return
  store.removeTransition(info.source.id, info.transition.result)
}
</script>

<template>
  <div class="property-panel">
    <!-- Edge editor -->
    <template v-if="edgeInfo">
      <div class="panel-header">
        <span class="panel-title">连线属性</span>
        <el-button link type="primary" @click="store.selectNode(edgeInfo.source.id)">查看源节点</el-button>
      </div>
      <el-form label-position="top" size="small" class="panel-form">
        <el-form-item label="源节点">
          <div class="readonly-value">{{ parentNodeLabel(edgeInfo.source.id) }}</div>
        </el-form-item>
        <el-form-item label="结果">
          <el-select
            :model-value="edgeInfo.transition.result"
            filterable
            allow-create
            default-first-option
            class="full-width"
            @change="updateEdgeResult"
          >
            <el-option
              v-for="value in edgeResultOptions"
              :key="value"
              :label="value"
              :value="value"
            />
          </el-select>
          <div class="field-hint">从结果出线口拖出时自动填写；也可修改为其他结果值</div>
        </el-form-item>
        <el-form-item label="目标节点">
          <el-select
            :model-value="edgeInfo.transition.next"
            filterable
            class="full-width"
            @change="updateEdgeTarget"
          >
            <el-option
              v-for="item in store.flow?.nodes ?? []"
              :key="item.id"
              :label="nodeLabel(item.id)"
              :value="item.id"
            />
          </el-select>
        </el-form-item>
      </el-form>
      <div v-if="edgeIssues().length" class="issue-block">
        <div v-for="(issue, index) in edgeIssues()" :key="index" class="issue-row issue-row--error">
          <el-tag size="small" type="danger">{{ issue.code }}</el-tag>
          <span>{{ issue.message }}</span>
        </div>
      </div>
      <div class="edge-actions">
        <el-button type="danger" plain size="small" :icon="Delete" @click="removeSelectedEdge">
          删除连线
        </el-button>
      </div>
    </template>

    <!-- Node editor -->
    <template v-else-if="node">
      <div class="panel-header">
        <div class="panel-title-group">
          <span class="panel-title">{{ kind ? kindLabel(node.runnable) : '未知节点' }}</span>
          <el-tag v-if="store.flow?.start === node.id" size="small" type="primary">入口</el-tag>
          <el-tag v-if="store.flow?.fallback === node.id" size="small" type="warning">兜底</el-tag>
        </div>
        <div class="header-buttons">
          <el-button size="small" text :icon="CopyDocument" @click="handleDuplicateNode">复制</el-button>
          <el-button size="small" text type="danger" :icon="Delete" @click="handleRemoveNode">删除</el-button>
        </div>
      </div>

      <el-alert
        v-if="!kind"
        type="error"
        :closable="false"
        show-icon
        :title="`未知节点类型：${node.runnable || '(空)'}`"
        class="panel-alert"
      />

      <el-form label-position="top" size="small" class="panel-form">
        <el-form-item label="节点 ID" required>
          <el-input
            v-model="nodeIdInput"
            placeholder="字母或数字开头，可含 _ . -"
            @change="handleNodeIdChange"
          />
        </el-form-item>
        <el-form-item label="标题">
          <el-input
            :model-value="node.title ?? ''"
            placeholder="可选，画布上显示的名称"
            @update:model-value="(value: string) => store.updateNodeTitle(node!.id, value)"
          />
        </el-form-item>
        <el-form-item label="节点类型">
          <el-select
            :model-value="node.runnable"
            filterable
            class="full-width"
            @change="handleRunnableChange"
          >
            <el-option
              v-for="item in store.kinds"
              :key="item.name"
              :label="`${kindLabel(item.name)} (${item.name})`"
              :value="item.name"
            />
          </el-select>
        </el-form-item>
        <el-form-item label="流程位置">
          <el-button-group>
            <el-button
              size="small"
              :type="store.flow?.start === node.id ? 'primary' : 'default'"
              :disabled="store.flow?.start === node.id"
              @click="store.setStart(node.id)"
            >
              设为入口
            </el-button>
            <el-button
              v-if="store.flow?.fallback === node.id"
              size="small"
              type="warning"
              @click="store.clearFallback()"
            >
              取消兜底
            </el-button>
            <el-button v-else size="small" @click="store.setFallback(node.id)">设为兜底</el-button>
          </el-button-group>
        </el-form-item>
      </el-form>

      <div v-if="nodeGeneralIssues().length" class="issue-block">
        <div v-for="(issue, index) in nodeGeneralIssues()" :key="index" class="issue-row issue-row--error">
          <el-tag size="small" type="danger">{{ issue.code }}</el-tag>
          <span>{{ issue.message }}</span>
        </div>
      </div>

      <template v-if="kind">
        <el-divider content-position="left">参数</el-divider>
        <el-form label-position="top" size="small" class="panel-form">
          <!-- condition operators -->
          <template v-if="node.runnable === 'condition'">
            <el-form-item label="比较操作符" required>
              <el-select
                :model-value="conditionOperator"
                class="full-width"
                @change="setConditionOperator"
              >
                <el-option label="equals（等于）" value="equals" />
                <el-option label="not_equals（不等于）" value="not_equals" />
                <el-option label="in（属于列表）" value="in" />
                <el-option label="matches（正则匹配）" value="matches" />
                <el-option label="empty（是否为空）" value="empty" />
              </el-select>
            </el-form-item>
            <el-form-item v-if="conditionOperator" :label="fieldLabel('condition', conditionOperator)">
              <el-switch
                v-if="conditionOperator === 'empty'"
                :model-value="conditionEmpty"
                @change="(value: string | number | boolean) => setConditionOperatorValue(Boolean(value))"
              />
              <ScalarListField
                v-else-if="conditionOperator === 'in'"
                :key="`${node.id}:cond:in`"
                :model-value="argValue('in')"
                @update:model-value="setConditionOperatorValue"
              />
              <el-input
                v-else-if="conditionOperator === 'matches'"
                :model-value="stringArg('matches')"
                placeholder="Go 正则"
                @update:model-value="(value: string) => setConditionOperatorValue(value)"
              />
              <ScalarField
                v-else
                :key="`${node.id}:cond:${conditionOperator}`"
                :model-value="argValue(conditionOperator)"
                @update:model-value="setConditionOperatorValue"
              />
              <div
                v-for="(issue, index) in fieldIssues(conditionOperator)"
                :key="index"
                class="field-error"
              >
                {{ issue.message }}
              </div>
            </el-form-item>
          </template>

          <!-- generic fields from metadata -->
          <el-form-item
            v-for="field in visibleFields"
            :key="field.name"
            :label="fieldLabel(node.runnable, field.name)"
            :required="field.required"
          >
            <!-- subflow target picker -->
            <el-select
              v-if="node.runnable === 'subflow' && field.name === 'flow_id'"
              :model-value="stringArg(field.name)"
              filterable
              allow-create
              default-first-option
              class="full-width"
              placeholder="选择或输入 flow_id"
              @change="(value: string) => setArg(field.name, value)"
            >
              <el-option
                v-for="item in flows"
                :key="item.flow_id"
                :label="`${item.flow_id}（${item.name}）`"
                :value="item.flow_id"
              />
            </el-select>

            <!-- queue picker -->
            <el-select
              v-else-if="node.runnable === 'queue' && field.name === 'queue_name'"
              :model-value="stringArg(field.name)"
              filterable
              allow-create
              default-first-option
              class="full-width"
              placeholder="选择或输入队列名"
              @change="(value: string) => setArg(field.name, value)"
            >
              <el-option v-for="name in queueNames" :key="name" :label="name" :value="name" />
            </el-select>

            <!-- hangup cause picker -->
            <el-select
              v-else-if="node.runnable === 'hangup' && field.name === 'cause'"
              :model-value="stringArg(field.name)"
              filterable
              allow-create
              default-first-option
              class="full-width"
              @change="(value: string) => setArg(field.name, value)"
            >
              <el-option v-for="cause in COMMON_CAUSES" :key="cause" :label="cause" :value="cause" />
            </el-select>

            <!-- enum -->
            <el-select
              v-else-if="field.enum && field.enum.length > 0"
              :model-value="stringArg(field.name)"
              class="full-width"
              @change="(value: string) => handleEnumChange(field.name, value)"
            >
              <el-option v-for="value in field.enum" :key="value" :label="value" :value="value" />
            </el-select>

            <!-- bool -->
            <el-switch
              v-else-if="field.type === 'bool'"
              :model-value="boolArg(field.name)"
              @change="(value: string | number | boolean) => handleBoolChange(field.name, Boolean(value))"
            />

            <!-- int / seconds -->
            <el-input-number
              v-else-if="field.type === 'int' || field.type === 'seconds'"
              :model-value="numberArg(field.name)"
              :min="field.min"
              :max="field.max"
              :step="1"
              controls-position="right"
              class="full-width"
              @update:model-value="(value: number | undefined) => updateNumberArg(field.name, value)"
            />

            <!-- scalar -->
            <ScalarField
              v-else-if="field.type === 'scalar'"
              :key="`${node.id}:${field.name}`"
              :model-value="argValue(field.name)"
              @update:model-value="(value) => setArg(field.name, value)"
            />

            <!-- scalar list -->
            <ScalarListField
              v-else-if="field.type === 'scalar_list'"
              :key="`${node.id}:${field.name}`"
              :model-value="argValue(field.name)"
              @update:model-value="(value) => setArg(field.name, value)"
            />

            <!-- string map -->
            <StringMapField
              v-else-if="field.type === 'string_map'"
              :key="`${node.id}:${field.name}`"
              :model-value="argValue(field.name)"
              :key-placeholder="node.runnable === 'subflow' && field.name === 'inputs' ? '子流程变量' : '键'"
              :value-placeholder="node.runnable === 'subflow' && field.name === 'inputs' ? '父流程模板（如 ${call.caller_number}）' : node.runnable === 'subflow' && field.name === 'outputs' ? '子流程变量' : '值'"
              @update:model-value="(value) => setArg(field.name, value)"
            />

            <!-- text -->
            <el-input
              v-else
              :model-value="stringArg(field.name)"
              :type="field.name === 'expression' || field.name === 'text' ? 'textarea' : 'text'"
              :autosize="field.name === 'expression' || field.name === 'text' ? { minRows: 2, maxRows: 6 } : undefined"
              :placeholder="field.template ? '支持 ${变量} 模板' : ''"
              @update:model-value="(value: string) => updateStringArg(field.name, value)"
            />

            <div v-if="field.template" class="template-row">
              <el-select
                :model-value="''"
                size="small"
                placeholder="插入变量"
                class="template-select"
                @change="(token: string) => insertVariable(field.name, token)"
              >
                <el-option
                  v-for="item in templateVariables"
                  :key="item"
                  :label="item"
                  :value="item"
                />
              </el-select>
            </div>
            <div v-if="fieldHelp(node.runnable, field.name)" class="field-hint">
              {{ fieldHelp(node.runnable, field.name) }}
            </div>
            <div
              v-for="(issue, index) in fieldIssues(field.name)"
              :key="index"
              class="field-error"
            >
              {{ issue.message }}
            </div>
          </el-form-item>

          <div v-for="name in extraArguments" :key="name" class="extra-arg">
            <el-tag size="small" type="danger">UNKNOWN_ARGUMENT</el-tag>
            <span>未知参数：{{ name }}</span>
            <el-button link type="danger" size="small" @click="removeExtraArgument(name)">移除</el-button>
          </div>
        </el-form>

        <el-divider content-position="left">结果连线</el-divider>
        <div class="transitions">
          <div v-if="node.transitions.length === 0" class="empty-hint">暂无连线，从节点右侧出线口拖出连线或手动添加</div>
          <div v-for="transition in node.transitions" :key="transition.result" class="transition-row">
            <el-button link type="primary" @click="selectTransition(transition.result)">
              <span class="transition-result">{{ transition.result }}</span>
              <span class="transition-arrow"> → </span>
              <span>{{ nodeLabel(transition.next) }}</span>
            </el-button>
            <el-button
              :icon="Delete"
              size="small"
              text
              type="danger"
              @click="removeTransition(transition.result)"
            />
          </div>
          <div class="add-transition">
            <el-input v-model="newNodeResult" size="small" placeholder="结果，如 @success、1" />
            <el-select v-model="newNodeTarget" size="small" filterable placeholder="目标节点">
              <el-option
                v-for="item in store.flow?.nodes ?? []"
                :key="item.id"
                :label="nodeLabel(item.id)"
                :value="item.id"
              />
            </el-select>
            <el-button size="small" type="primary" :icon="Plus" @click="addTransition">添加</el-button>
          </div>
        </div>
      </template>
    </template>

    <el-empty v-else description="在画布中选择节点或连线编辑属性" :image-size="64" />
  </div>
</template>

<style scoped>
.property-panel {
  padding: 12px;
  height: 100%;
  overflow: auto;
  box-sizing: border-box;
  font-size: 12px;
}

.panel-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 10px;
}

.panel-title-group {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.panel-title {
  font-size: 14px;
  font-weight: 600;
  color: var(--oc-text-1);
}

.header-buttons {
  display: flex;
  gap: 2px;
}

.panel-alert {
  margin-bottom: 10px;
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

.readonly-value {
  color: var(--oc-text-2);
  line-height: 24px;
}

.field-hint {
  color: var(--oc-text-3);
  font-size: 11px;
  line-height: 1.5;
  margin-top: 4px;
}

.field-error {
  color: var(--oc-danger);
  font-size: 11px;
  line-height: 1.5;
  margin-top: 3px;
  width: 100%;
}

.template-row {
  margin-top: 4px;
  width: 100%;
}

.template-select {
  width: 130px;
}

.issue-block {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin-bottom: 10px;
}

.issue-row {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  font-size: 11px;
  line-height: 1.6;
}

.issue-row--error {
  color: var(--oc-danger);
}

.edge-actions {
  margin-top: 12px;
}

.transitions {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.empty-hint {
  color: var(--oc-text-3);
  font-size: 11px;
  line-height: 1.6;
}

.transition-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  border: 1px solid var(--oc-border);
  border-radius: 4px;
  padding: 2px 4px;
}

.transition-row :deep(.el-button > span) {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
}

.transition-result {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
}

.transition-arrow {
  color: var(--oc-text-3);
}

.add-transition {
  display: flex;
  gap: 4px;
  align-items: center;
  margin-top: 4px;
}

.add-transition :deep(.el-input),
.add-transition :deep(.el-select) {
  flex: 1;
  min-width: 0;
}

.extra-arg {
  display: flex;
  align-items: center;
  gap: 6px;
  color: var(--oc-danger);
  font-size: 11px;
  margin-bottom: 4px;
}

.extra-arg .el-button {
  margin-left: auto;
}
</style>
