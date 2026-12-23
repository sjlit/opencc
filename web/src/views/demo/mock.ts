/**
 * 监控视觉改造 Demo 的模拟引擎（纯前端、内存态，不接任何后端接口）。
 * 状态以模拟秒为时间轴，视图层每秒触发一次 stepDemo() 推进。
 */

export type DemoAgentState = 'available' | 'busy' | 'ringing' | 'paused' | 'wrap_up' | 'logged_out'

export interface DemoAgent {
  id: number
  name: string
  device: string
  state: DemoAgentState
  /** 进入当前状态的模拟时刻（秒）。 */
  stateSince: number
  pauseReason?: string
  queueName?: string
  caller?: string
  queues: string[]
}

export interface DemoWaitingCall {
  id: string
  caller: string
  callee: string
  queueName: string
  enqueuedAt: number
  maxWaitSeconds: number
}

export type DemoEventType = 'arrived' | 'assigned' | 'answered' | 'hungup' | 'abandoned'

export interface DemoEvent {
  id: number
  type: DemoEventType
  at: number
  summary: string
  queueName: string
}

export interface DemoTrendPoint {
  tick: number
  waiting: number
  activeCalls: number
  available: number
}

export interface DemoState {
  tick: number
  agents: DemoAgent[]
  waiting: DemoWaitingCall[]
  events: DemoEvent[]
  trend: DemoTrendPoint[]
  monitorsActive: number
  offeredToday: number
  answeredToday: number
  answeredWithinSla: number
  seq: number
}

export interface DemoStepResult {
  enteredWaitingIds: string[]
  changedAgentIds: number[]
  newEventIds: number[]
}

const QUEUES = ['sales', 'support', 'billing'] as const

const AGENT_SEED: Array<{
  name: string
  state: DemoAgentState
  ago: number
  pauseReason?: string
  queueName?: string
  caller?: string
}> = [
  { name: '王小满', state: 'busy', ago: 142, queueName: 'sales', caller: '156****2841' },
  { name: '李嘉豪', state: 'busy', ago: 68, queueName: 'support', caller: '138****9023' },
  { name: '张思远', state: 'busy', ago: 310, queueName: 'sales', caller: '189****7750' },
  { name: '刘子墨', state: 'busy', ago: 45, queueName: 'billing', caller: '135****3318' },
  { name: '陈雨桐', state: 'available', ago: 96 },
  { name: '杨晨曦', state: 'available', ago: 22 },
  { name: '周亦航', state: 'available', ago: 150 },
  { name: '吴若溪', state: 'paused', ago: 240, pauseReason: '休息' },
  { name: '郑浩然', state: 'paused', ago: 80, pauseReason: '培训' },
  { name: '孙一諾', state: 'wrap_up', ago: 6, queueName: 'support' },
  { name: '林墨白', state: 'wrap_up', ago: 3, queueName: 'sales' },
  { name: '赵清扬', state: 'logged_out', ago: 0 },
]

function mulberry32(seed: number): () => number {
  let a = seed
  return () => {
    a |= 0
    a = (a + 0x6d2b79f5) | 0
    let t = Math.imul(a ^ (a >>> 15), 1 | a)
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296
  }
}

let rng: () => number = mulberry32(20261222)

function pick<T>(items: readonly T[]): T {
  return items[Math.floor(rng() * items.length)] as T
}

function randomCaller(): string {
  const prefixes = ['138', '156', '189', '135', '150', '177']
  const suffix = String(Math.floor(1000 + rng() * 9000))
  return `${pick(prefixes)}****${suffix}`
}

function pushEvent(state: DemoState, result: DemoStepResult, type: DemoEventType, summary: string, queueName: string): void {
  state.seq += 1
  state.events.unshift({ id: state.seq, type, at: state.tick, summary, queueName })
  state.events = state.events.slice(0, 24)
  result.newEventIds.push(state.seq)
}

function addWaiting(state: DemoState, result: DemoStepResult, queueName: string, enqueuedAgo = 0): void {
  state.seq += 1
  const maxWaitSeconds = queueName === 'support' ? 90 : 60
  const call: DemoWaitingCall = {
    id: `demo-call-${state.seq}`,
    caller: randomCaller(),
    callee: queueName === 'sales' ? '4008001234' : queueName === 'support' ? '4008005678' : '4008009012',
    queueName,
    enqueuedAt: state.tick - enqueuedAgo,
    maxWaitSeconds,
  }
  state.waiting.push(call)
  state.offeredToday += 1
  result.enteredWaitingIds.push(call.id)
  pushEvent(state, result, 'arrived', `${call.caller} 进入 ${queueName}`, queueName)
}

export function createDemoState(): DemoState {
  rng = mulberry32(20261222)
  const state: DemoState = {
    tick: 0,
    agents: AGENT_SEED.map((seed, index) => ({
      id: index + 1,
      name: seed.name,
      device: `10${10 + index}`,
      state: seed.state,
      stateSince: -seed.ago,
      pauseReason: seed.pauseReason,
      queueName: seed.queueName,
      caller: seed.caller,
      queues: QUEUES.filter((_, i) => (i + index) % 3 !== 2).map(String),
    })),
    waiting: [],
    events: [],
    trend: [],
    monitorsActive: 2,
    offeredToday: 128,
    answeredToday: 96,
    answeredWithinSla: 88,
    seq: 0,
  }
  const initial: Array<{ queue: string; ago: number }> = [
    { queue: 'sales', ago: 42 },
    { queue: 'sales', ago: 18 },
    { queue: 'support', ago: 38 },
    { queue: 'billing', ago: 9 },
  ]
  const silent: DemoStepResult = { enteredWaitingIds: [], changedAgentIds: [], newEventIds: [] }
  for (const item of initial) addWaiting(state, silent, item.queue, item.ago)
  state.events = []
  state.trend = [{ tick: 0, waiting: state.waiting.length, activeCalls: 4, available: 3 }]
  return state
}

/** 注入突发等待：一次加入 4 路长等待电话，制造危险告警演示。 */
export function burstDemoWaiting(state: DemoState): DemoStepResult {
  const result: DemoStepResult = { enteredWaitingIds: [], changedAgentIds: [], newEventIds: [] }
  for (const ago of [52, 48, 44, 57]) {
    addWaiting(state, result, ago % 2 === 0 ? 'sales' : 'support', ago)
  }
  return result
}

export function stepDemo(state: DemoState): DemoStepResult {
  const result: DemoStepResult = { enteredWaitingIds: [], changedAgentIds: [], newEventIds: [] }
  state.tick += 1
  const now = state.tick
  const changed = (agent: DemoAgent) => result.changedAgentIds.push(agent.id)

  // 坐席状态机：振铃→通话→话后→可用；暂停随机恢复。
  for (const agent of state.agents) {
    const elapsed = now - agent.stateSince
    if (agent.state === 'ringing' && elapsed >= 2) {
      agent.state = 'busy'
      agent.stateSince = now
      state.answeredToday += 1
      state.answeredWithinSla += 1
      pushEvent(state, result, 'answered', `${agent.name}（${agent.device}）已接听 ${agent.caller ?? ''}`, agent.queueName ?? '-')
      changed(agent)
    } else if (agent.state === 'busy' && elapsed > 25 && rng() < 0.045) {
      agent.state = 'wrap_up'
      agent.stateSince = now
      pushEvent(state, result, 'hungup', `${agent.name} 通话结束，进入话后处理`, agent.queueName ?? '-')
      changed(agent)
      agent.queueName = undefined
      agent.caller = undefined
    } else if (agent.state === 'wrap_up' && elapsed >= 10) {
      agent.state = 'available'
      agent.stateSince = now
      changed(agent)
    } else if (agent.state === 'paused' && elapsed > 30 && rng() < 0.01) {
      agent.state = 'available'
      agent.stateSince = now
      agent.pauseReason = undefined
      changed(agent)
    }
  }

  // 等待超时放弃。
  const expired = state.waiting.filter((call) => now - call.enqueuedAt >= call.maxWaitSeconds)
  if (expired.length > 0) {
    state.waiting = state.waiting.filter((call) => now - call.enqueuedAt < call.maxWaitSeconds)
    for (const call of expired) {
      pushEvent(state, result, 'abandoned', `${call.caller} 在 ${call.queueName} 等待超时放弃`, call.queueName)
    }
  }

  // 新来电入队（约每 5 秒一通）。
  if (rng() < 0.2) {
    addWaiting(state, result, pick(QUEUES))
  }

  // 空闲坐席接起等待最久的电话（每 3 秒尝试一次）。
  if (now % 3 === 0 && state.waiting.length > 0) {
    const agent = state.agents.find((item) => item.state === 'available')
    if (agent) {
      const call = [...state.waiting].sort((a, b) => a.enqueuedAt - b.enqueuedAt)[0] as DemoWaitingCall
      state.waiting = state.waiting.filter((item) => item.id !== call.id)
      agent.state = 'ringing'
      agent.stateSince = now
      agent.queueName = call.queueName
      agent.caller = call.caller
      pushEvent(state, result, 'assigned', `${call.queueName} → 分机 ${agent.device}（${agent.name}）`, call.queueName)
      changed(agent)
    }
  }

  // 监听数随机游走 0–3。
  if (rng() < 0.08) {
    state.monitorsActive = Math.max(0, Math.min(3, state.monitorsActive + (rng() < 0.5 ? -1 : 1)))
  }

  const available = state.agents.filter((item) => item.state === 'available' || item.state === 'ringing').length
  const activeCalls = state.agents.filter((item) => item.state === 'busy' || item.state === 'ringing').length
  state.trend.push({ tick: now, waiting: state.waiting.length, activeCalls, available })
  state.trend = state.trend.slice(-60)
  return result
}
