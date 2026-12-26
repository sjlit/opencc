import type { FlowKindInfo } from '@/apis/types'

export interface KindMeta {
  label: string
  category: string
  description: string
}

export const CATEGORIES = [
  { id: 'media', label: '媒体交互' },
  { id: 'logic', label: '逻辑控制' },
  { id: 'route', label: '路由交接' },
  { id: 'subflow', label: '子流程' },
  { id: 'control', label: '流程控制' },
] as const

export const KIND_META: Record<string, KindMeta> = {
  playback: { label: '播放语音', category: 'media', description: '播放一个声音文件或流' },
  speak: { label: 'TTS 播报', category: 'media', description: '通过 FreeSWITCH speak 播放文本' },
  input: { label: '放音收号', category: 'media', description: '播放提示音并收集主叫按键' },
  condition: { label: '条件比较', category: 'logic', description: '比较变量与字面量' },
  expression: { label: '表达式', category: 'logic', description: '用无副作用表达式判断条件' },
  switch: { label: '值分支', category: 'logic', description: '按变量值匹配多个分支' },
  assignment: { label: '变量赋值', category: 'logic', description: '写入一个流程变量' },
  queue: { label: '进入队列', category: 'route', description: '进入 ACD 队列等待坐席' },
  schedule: { label: '日历路由', category: 'route', description: '按工作日与例外日历选择分支' },
  transfer: { label: '转接', category: 'route', description: '转接到分机或 dialplan' },
  wait_bridge_end: { label: '等待桥接结束', category: 'route', description: '等待当前通话桥接结束' },
  subflow: { label: '调用子流程', category: 'subflow', description: '调用另一个已发布流程' },
  return: { label: '返回', category: 'subflow', description: '子流程结束并返回调用方' },
  sleep: { label: '等待', category: 'control', description: '暂停流程若干秒' },
  hangup: { label: '挂断', category: 'control', description: '挂断并结束流程' },
}

export function kindMeta(runnable: string): KindMeta {
  return (
    KIND_META[runnable] ?? {
      label: runnable || '未知节点',
      category: 'control',
      description: '未识别的节点类型',
    }
  )
}

export function kindLabel(runnable: string): string {
  return kindMeta(runnable).label
}

const FIELD_LABELS: Record<string, Record<string, string>> = {
  playback: { sound: '提示音', timeout_seconds: '超时时间（秒）' },
  speak: { engine: 'TTS 引擎', voice: '声音', text: '播报文本', timeout_seconds: '超时时间（秒）' },
  input: {
    sound: '提示音',
    invalid_sound: '无效按键提示音',
    store_variable: '保存变量',
    min: '最少位数',
    max: '最多位数',
    tries: '尝试次数',
    timeout_ms: '收号超时（毫秒）',
    digit_timeout_ms: '位间超时（毫秒）',
    terminator: '结束键',
    regexp: '输入校验正则',
    timeout_seconds: '节点超时（秒）',
  },
  condition: {
    variable: '变量',
    equals: '等于',
    not_equals: '不等于',
    in: '属于列表',
    matches: '正则匹配',
    empty: '是否为空',
  },
  expression: { expression: '表达式' },
  switch: { variable: '变量', cases: '匹配值列表' },
  assignment: { variable: '变量名', value: '值' },
  subflow: { flow_id: '子流程', version: '版本（0=当前发布）', inputs: '输入映射', outputs: '输出映射' },
  queue: {
    queue_name: '队列名称',
    max_wait_seconds: '最大等待（秒，0=队列配置）',
    dtmf: '允许按键退出',
    dtmf_variable: '保存按键的变量',
    priority: '优先排队',
  },
  schedule: { calendar: '日历名称' },
  transfer: {
    target: '目标',
    transfer_mode: '转接模式',
    target_domain: '目标 domain',
    timeout_seconds: '超时时间（秒）',
    context: 'Dialplan context',
  },
  wait_bridge_end: { timeout_seconds: '超时时间（秒）' },
  sleep: { seconds: '等待秒数' },
  hangup: { cause: '挂断原因' },
}

const GENERIC_LABELS: Record<string, string> = {
  sound: '提示音',
  timeout_seconds: '超时时间（秒）',
  seconds: '秒数',
  variable: '变量',
  value: '值',
  target: '目标',
}

export function fieldLabel(kind: string, field: string): string {
  return FIELD_LABELS[kind]?.[field] ?? GENERIC_LABELS[field] ?? field
}

const FIELD_HELP: Record<string, string> = {
  'playback.sound': 'FreeSWITCH 可播放的路径或流，支持 ${变量} 模板',
  'input.regexp': '整串匹配输入值，默认 \\d+',
  'input.store_variable': '收号成功后把结果写入该变量',
  'input.terminator': '结束按键，默认 #',
  'condition.variable': '流程变量名或 call.<属性>',
  'assignment.value': '字符串、数字或布尔，可写 ${变量} 模板',
  'switch.variable': '流程变量名或 call.<属性>',
  'switch.cases': '每个 case 会成为一个出线口；未命中走 @success',
  'subflow.version': '0 表示跟随子流程的当前发布版本',
  'queue.queue_name': '数据库中的队列名；支持 ${变量} 模板',
  'queue.dtmf': '开启后等待期间按任意键会退出排队并返回 @digit',
  'queue.dtmf_variable': '仅在开启按键退出时生效',
  'queue.priority': '优先呼叫排在普通呼叫之前，常用于释放后回队；默认关闭',
  'schedule.calendar': '数据库中的日历名；支持 ${变量} 模板',
  'transfer.target': '分机号或 dialplan 目标；device 模式按分机号校验',
  'transfer.transfer_mode': 'device：opencc 自己呼叫目标分机；dialplan：交给 FreeSWITCH dialplan',
  'wait_bridge_end.timeout_seconds': '典型接在 queue/transfer 的 @success 之后',
  'sleep.seconds': '超过 300 秒会给出警告',
  'hangup.cause': 'FreeSWITCH cause 名称，默认 NORMAL_CLEARING',
}

export function fieldHelp(kind: string, field: string): string {
  return FIELD_HELP[`${kind}.${field}`] ?? ''
}

export function isTemplateField(kind: string, field: string, kinds: Record<string, FlowKindInfo>): boolean {
  return kinds[kind]?.fields.find((item) => item.name === field)?.template ?? false
}

export const COMMON_CAUSES = [
  'NORMAL_CLEARING',
  'USER_BUSY',
  'NO_ANSWER',
  'CALL_REJECTED',
  'UNALLOCATED_NUMBER',
  'SERVICE_UNAVAILABLE',
  'EXCHANGE_ROUTING_ERROR',
  'ORIGINATOR_CANCEL',
  'NO_ROUTE_DESTINATION',
  'NORMAL_TEMPORARY_FAILURE',
]
