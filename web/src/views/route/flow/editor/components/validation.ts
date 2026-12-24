import type { FlowIssue, FlowKindInfo, FlowKindsLimits } from '@/apis/types'

import { validNodeID, type EditableFlow, type EditableNode } from './graph'

const VARIABLE_RE = /^[A-Za-z0-9_]{1,64}$/
const EXPORT_RE = /^cc_var_[a-z0-9_]{1,55}$/
const NUMBER_RE = /^-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?$/

function isBlank(value: unknown): boolean {
  if (value === undefined || value === null) return true
  if (typeof value === 'string') return value.trim() === ''
  if (Array.isArray(value)) return value.length === 0
  return false
}

function textNumber(value: unknown): number | null {
  if (typeof value === 'number' && Number.isFinite(value)) return value
  if (typeof value === 'string' && NUMBER_RE.test(value.trim())) return Number(value)
  return null
}

function validateNodeFields(
  node: EditableNode,
  kind: FlowKindInfo,
  errors: FlowIssue[],
): void {
  const known = new Map(kind.fields.map((field) => [field.name, field]))
  for (const key of Object.keys(node.arguments)) {
    if (!known.has(key)) {
      errors.push({
        node_id: node.id,
        field: key,
        code: 'UNKNOWN_ARGUMENT',
        message: `未知参数 ${key}`,
      })
    }
  }
  for (const field of kind.fields) {
    const value = node.arguments[field.name]
    if (field.required && isBlank(value)) {
      errors.push({
        node_id: node.id,
        field: field.name,
        code: `MISSING_${field.name.toUpperCase()}`,
        message: `${field.name} 为必填项`,
      })
      continue
    }
    if (value === undefined || value === null) continue
    if (field.enum && field.enum.length > 0 && typeof value === 'string') {
      if (!field.enum.includes(value)) {
        errors.push({
          node_id: node.id,
          field: field.name,
          code: `INVALID_${field.name.toUpperCase()}`,
          message: `${field.name} 必须是 ${field.enum.join('、')} 之一`,
        })
      }
    }
    if ((field.type === 'int' || field.type === 'seconds') && value !== '') {
      const number = textNumber(value)
      if (number === null || !Number.isInteger(number)) {
        errors.push({
          node_id: node.id,
          field: field.name,
          code: `INVALID_${field.name.toUpperCase()}`,
          message: `${field.name} 必须是整数`,
        })
      } else if (
        (field.min !== undefined && number < field.min) ||
        (field.max !== undefined && number > field.max)
      ) {
        const range = `${field.min ?? '-∞'} ~ ${field.max ?? '∞'}`
        errors.push({
          node_id: node.id,
          field: field.name,
          code: `INVALID_${field.name.toUpperCase()}`,
          message: `${field.name} 必须在 ${range} 之间`,
        })
      }
    }
  }
  if (node.runnable === 'condition') {
    const operators = ['equals', 'not_equals', 'in', 'matches', 'empty'].filter(
      (name) => node.arguments[name] !== undefined,
    )
    if (operators.length !== 1) {
      errors.push({
        node_id: node.id,
        field: 'variable',
        code: operators.length === 0 ? 'CONDITION_NO_OPERATOR' : 'CONDITION_MULTIPLE_OPERATORS',
        message: 'condition 必须且只能配置一个比较操作符',
      })
    }
    if (Array.isArray(node.arguments.in) && node.arguments.in.length === 0) {
      errors.push({
        node_id: node.id,
        field: 'in',
        code: 'CONDITION_EMPTY_IN',
        message: 'in 列表不能为空',
      })
    }
  }
  if (node.runnable === 'input') {
    const min = textNumber(node.arguments.min)
    const max = textNumber(node.arguments.max)
    if (min !== null && max !== null && min > max) {
      errors.push({
        node_id: node.id,
        field: 'min',
        code: 'INVALID_DIGIT_RANGE',
        message: 'min 不能大于 max',
      })
    }
  }
  if (node.runnable === 'switch') {
    const cases = node.arguments.cases
    if (!Array.isArray(cases) || cases.length === 0) {
      errors.push({
        node_id: node.id,
        field: 'cases',
        code: 'SWITCH_NO_CASES',
        message: 'cases 至少需要一个匹配值',
      })
    } else {
      const seen = new Set<string>()
      for (const item of cases) {
        const text = typeof item === 'string' ? item : String(item)
        if (text.trim() === '' || text !== text.trim() || text.startsWith('@')) {
          errors.push({
            node_id: node.id,
            field: 'cases',
            code: 'INVALID_SWITCH_CASE',
            message: 'case 值不能为空、不能有前后空白、不能以 @ 开头',
          })
          break
        }
        if (seen.has(text)) {
          errors.push({
            node_id: node.id,
            field: 'cases',
            code: 'DUPLICATE_SWITCH_CASE',
            message: `case 值重复：${text}`,
          })
          break
        }
        seen.add(text)
      }
    }
  }
}

export function validateDraft(
  flow: EditableFlow,
  kinds: Record<string, FlowKindInfo>,
  limits: FlowKindsLimits | null,
): FlowIssue[] {
  const errors: FlowIssue[] = []
  const maxNodes = limits?.max_nodes ?? 500
  const maxExports = limits?.max_exports ?? 30
  if (flow.name.length > 128) {
    errors.push({ code: 'NAME_TOO_LONG', message: 'name 不能超过 128 个字符' })
  }
  if (flow.nodes.length === 0) {
    errors.push({ code: 'NO_NODES', message: '流程至少需要一个节点' })
    return errors
  }
  if (flow.nodes.length > maxNodes) {
    errors.push({ code: 'TOO_MANY_NODES', message: `流程最多 ${maxNodes} 个节点` })
  }
  const byId = new Map<string, EditableNode>()
  flow.nodes.forEach((node, index) => {
    if (node.id.trim() === '') {
      errors.push({ code: 'MISSING_NODE_ID', message: `第 ${index + 1} 个节点缺少 id` })
      return
    }
    if (!validNodeID(node.id)) {
      errors.push({ node_id: node.id, code: 'INVALID_NODE_ID', message: '节点 id 格式不合法' })
    }
    if (byId.has(node.id)) {
      errors.push({ node_id: node.id, code: 'DUPLICATE_NODE_ID', message: `节点 id 重复：${node.id}` })
      return
    }
    byId.set(node.id, node)
    if ((node.title?.length ?? 0) > 128) {
      errors.push({ node_id: node.id, code: 'NODE_TITLE_TOO_LONG', message: '节点标题不能超过 128 个字符' })
    }
  })
  if (flow.start.trim() === '') {
    errors.push({ code: 'MISSING_START', message: '未设置入口节点' })
  } else if (!byId.has(flow.start)) {
    errors.push({ code: 'MISSING_START_NODE', message: `入口节点 ${flow.start} 不存在` })
  }
  if (flow.fallback.trim() !== '' && !byId.has(flow.fallback)) {
    errors.push({ code: 'MISSING_FALLBACK_NODE', message: `兜底节点 ${flow.fallback} 不存在` })
  }

  const declared = new Map<string, string>()
  for (let index = 0; index < flow.variables.length; index += 1) {
    const variable = flow.variables[index]
    if (!VARIABLE_RE.test(variable.name)) {
      errors.push({ code: 'INVALID_VARIABLE_NAME', message: `变量名 ${variable.name || `#${index + 1}`} 不合法` })
      continue
    }
    if (declared.has(variable.name)) {
      errors.push({ code: 'DUPLICATE_VARIABLE', message: `变量 ${variable.name} 重复声明` })
      continue
    }
    const type = variable.type ?? 'string'
    if (!['string', 'number', 'bool'].includes(type)) {
      errors.push({ code: 'INVALID_VARIABLE_TYPE', message: `变量 ${variable.name} 的类型 ${type} 不支持` })
    }
    declared.set(variable.name, type)
  }
  if (flow.exports.length > maxExports) {
    errors.push({ code: 'TOO_MANY_EXPORTS', message: `最多导出 ${maxExports} 个变量` })
  }
  const exportNames = new Set<string>()
  for (const item of flow.exports) {
    if (!EXPORT_RE.test(item.name)) {
      errors.push({ code: 'INVALID_EXPORT_NAME', message: `导出变量名 ${item.name || '(空)'} 必须匹配 cc_var_[a-z0-9_]{1,55}` })
      continue
    }
    if (exportNames.has(item.name)) {
      errors.push({ code: 'DUPLICATE_EXPORT_NAME', message: `导出变量名 ${item.name} 重复` })
      continue
    }
    exportNames.add(item.name)
    if (item.variable.trim() === '') {
      errors.push({ code: 'INVALID_EXPORT_VARIABLE', message: '导出变量必须指定来源变量' })
    }
  }

  for (const node of flow.nodes) {
    if (node.id.trim() === '') continue
    if (node.runnable.trim() === '') {
      errors.push({ node_id: node.id, code: 'MISSING_RUNNABLE', message: '未选择节点类型' })
      continue
    }
    const kind = kinds[node.runnable]
    if (!kind) {
      errors.push({ node_id: node.id, code: 'UNKNOWN_RUNNABLE', message: `未知节点类型 ${node.runnable}` })
      continue
    }
    validateNodeFields(node, kind, errors)
    const seenResults = new Set<string>()
    const outcomeValues = new Set(kind.outcomes.map((item) => item.value))
    const caseValues = new Set(
      Array.isArray(node.arguments.cases)
        ? (node.arguments.cases as unknown[]).map((item) => String(item))
        : [],
    )
    if (node.runnable === 'return' && node.transitions.length > 0) {
      errors.push({ node_id: node.id, code: 'RETURN_HAS_TRANSITIONS', message: 'return 节点不能配置出边' })
    }
    for (const transition of node.transitions) {
      if (transition.result.trim() === '') {
        errors.push({ node_id: node.id, code: 'EMPTY_TRANSITION_RESULT', message: '连线结果不能为空' })
        continue
      }
      if (transition.result !== transition.result.trim()) {
        errors.push({
          node_id: node.id,
          transition_result: transition.result,
          code: 'INVALID_TRANSITION_RESULT',
          message: `结果 "${transition.result}" 不能有前后空白`,
        })
        continue
      }
      if (seenResults.has(transition.result)) {
        errors.push({
          node_id: node.id,
          transition_result: transition.result,
          code: 'DUPLICATE_TRANSITION_RESULT',
          message: `结果 ${transition.result} 重复连线`,
        })
        continue
      }
      seenResults.add(transition.result)
      if (transition.result.startsWith('@')) {
        if (!outcomeValues.has(transition.result)) {
          errors.push({
            node_id: node.id,
            transition_result: transition.result,
            code: 'IMPOSSIBLE_TRANSITION',
            message: `${node.runnable} 不会产生结果 ${transition.result}`,
          })
        }
      } else if (node.runnable === 'switch') {
        if (!caseValues.has(transition.result)) {
          errors.push({
            node_id: node.id,
            transition_result: transition.result,
            code: 'IMPOSSIBLE_TRANSITION',
            message: `switch 的 cases 中没有 ${transition.result}`,
          })
        }
      } else if (node.runnable !== 'input') {
        errors.push({
          node_id: node.id,
          transition_result: transition.result,
          code: 'IMPOSSIBLE_TRANSITION',
          message: `${node.runnable} 不会产生结果 ${transition.result}`,
        })
      }
      if (!byId.has(transition.next)) {
        errors.push({
          node_id: node.id,
          transition_result: transition.result,
          code: 'MISSING_TRANSITION_TARGET',
          message: `连线目标 ${transition.next || '(空)'} 不存在`,
        })
      }
    }
  }
  return errors
}

export function issueKey(issue: FlowIssue): string {
  const anchor = issue.node_id || issue.field || issue.transition_result
  if (anchor) {
    // Local structural checks and the server often describe the same finding
    // with different wording; keep one entry per node/field/edge + code.
    return [
      issue.node_id ?? '',
      issue.field ?? '',
      issue.transition_result ?? '',
      issue.code,
    ].join('|')
  }
  return [issue.code, issue.message].join('|')
}

export function mergeIssues(...groups: FlowIssue[][]): FlowIssue[] {
  const seen = new Set<string>()
  const merged: FlowIssue[] = []
  for (const group of groups) {
    for (const issue of group) {
      const key = issueKey(issue)
      if (seen.has(key)) continue
      seen.add(key)
      merged.push(issue)
    }
  }
  return merged
}

export function issuesForNode(issues: FlowIssue[], nodeId: string): FlowIssue[] {
  return issues.filter((issue) => issue.node_id === nodeId)
}

export function issuesForField(issues: FlowIssue[], nodeId: string, field: string): FlowIssue[] {
  return issues.filter((issue) => issue.node_id === nodeId && issue.field === field)
}

export function issuesForEdge(issues: FlowIssue[], nodeId: string, result: string): FlowIssue[] {
  return issues.filter(
    (issue) => issue.node_id === nodeId && issue.transition_result === result,
  )
}

export function warningCodes(): Set<string> {
  return new Set([
    'NO_FALLBACK',
    'SLEEP_TOO_LONG',
    'VARIABLE_MAY_BE_UNSET',
    'EXPORT_MAY_BE_UNSET',
    'HANDOFF_MEDIA_NODE',
    'SUBFLOW_INPUT_UNKNOWN',
  ])
}
