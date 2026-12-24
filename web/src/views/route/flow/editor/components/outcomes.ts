import type { FlowKindInfo, FlowOutcomeInfo } from '@/apis/types'

import type { EditableNode } from './graph'

export interface OutcomeDescriptor extends FlowOutcomeInfo {
  custom?: boolean
}

const EMPTY_KIND: FlowKindInfo = {
  name: '',
  ends_run: false,
  takes_input: false,
  outcomes: [],
  fields: [],
}

function stringList(value: unknown): string[] {
  if (!Array.isArray(value)) return []
  return value
    .filter((item): item is string => typeof item === 'string')
    .map((item) => item.trim())
    .filter((item) => item !== '')
}

// nodeOutcomes lists every source handle the node currently exposes.
// Fixed outcomes come from the backend catalog; input/switch add the
// caller-selected results that exist as transitions or cases. A queue only
// exposes @digit while dtmf exit is enabled.
export function nodeOutcomes(node: EditableNode, kind?: FlowKindInfo): OutcomeDescriptor[] {
  const info = kind ?? EMPTY_KIND
  if (info.ends_run && (node.runnable === 'hangup' || node.runnable === 'return')) {
    return []
  }
  const result: OutcomeDescriptor[] = []
  const seen = new Set<string>()
  const push = (value: string, failure: boolean, custom = false) => {
    if (!value || seen.has(value)) return
    if (node.runnable === 'queue' && value === '@digit' && node.arguments.dtmf !== true) {
      return
    }
    seen.add(value)
    result.push({ value, failure, custom })
  }
  for (const outcome of info.outcomes) {
    push(outcome.value, outcome.failure)
  }
  if (node.runnable === 'switch') {
    for (const value of stringList(node.arguments.cases)) {
      push(value, false, true)
    }
  }
  for (const transition of node.transitions) {
    if (transition.result.startsWith('@')) continue
    push(transition.result, false, true)
  }
  return result
}

export function defaultHandles(node: EditableNode, kind?: FlowKindInfo): OutcomeDescriptor[] {
  // Ends-run kinds still may have transitions from malformed JSON; keep them
  // visible as invalid edges in the property panel, but they out no handles.
  return nodeOutcomes(node, kind)
}

export function resultOptions(node: EditableNode, kind?: FlowKindInfo): string[] {
  return nodeOutcomes(node, kind).map((item) => item.value)
}

export function caseValues(node: EditableNode): string[] {
  if (node.runnable !== 'switch') return []
  return stringList(node.arguments.cases)
}

export function isFixedOutcome(result: string, kind?: FlowKindInfo): boolean {
  if (!result.startsWith('@')) return false
  return (kind?.outcomes ?? []).some((item) => item.value === result)
}

export function outcomeFailure(result: string, kind?: FlowKindInfo): boolean {
  if (kind?.outcomes.some((item) => item.value === result && item.failure)) return true
  return ['@timeout', '@invalid', '@overflow', '@no_answer', '@busy', '@error'].includes(result)
}
