import type { Page, Route, WebSocketRoute } from '@playwright/test'

import { AUTHZ_ACTIONS, AUTHZ_PAGES } from '../../src/generated/authzCatalog'

export interface MockRole {
  id: number
  domain: string
  code: string
  name: string
  description: string
  revision: number
  user_count: number
  permissions?: string[]
  created_at: string
  updated_at: string
}

export interface MockDepartment {
  id: number
  domain: string
  parent_id?: number
  name: string
  path: string
  sort: number
  revision: number
  user_count: number
  created_at: string
  updated_at: string
}

export interface MockUser {
  id: number
  domain: string
  username: string
  display_name?: string
  role_id: number
  role: { id: number; code: string; name: string }
  department_id?: number
  department?: { id: number; name: string }
  permissions: string[]
  primary_device_number?: string
  acd_enabled?: boolean
  enabled: boolean
  revision?: number
  last_login_at?: string
  created_at?: string
  updated_at?: string
}

export interface MockRequest {
  method: string
  path: string
  query: URLSearchParams
  body: any
}

export interface MockReply {
  status: number
  body?: unknown
  rawBody?: string
  contentType?: string
  headers?: Record<string, string>
}

interface SocketEntry {
  ws: WebSocketRoute
  subscriptions: Map<string, { types: string[] }>
}

const nowISO = () => new Date().toISOString()

const allPermissionCodes = [
  ...AUTHZ_PAGES.map((page) => page.view),
  ...AUTHZ_ACTIONS.map((action) => action.code),
]
const supervisorPermissionCodes = [
  'monitor.realtime.view',
  'monitor.agent.view',
  'monitor.queue.view',
  'monitor.call.view',
  'monitor.wallboard.view',
  'record.cdr.view',
  'record.queue-attempt.view',
  'record.flow-run.view',
  'report.operation.view',
  'system.status.view',
  'system.status.runtime',
  'system.status.nodes',
  'monitor.agent.login',
  'monitor.agent.logout',
  'monitor.agent.pause',
  'monitor.agent.resume',
  'monitor.listen',
  'monitor.whisper',
  'monitor.barge',
  'monitor.stop',
  'monitor.call.originate',
  'monitor.call.answer',
  'monitor.call.hangup',
  'monitor.call.transfer',
  'monitor.call.hold',
  'monitor.call.unhold',
  'monitor.call.mute',
  'monitor.call.unmute',
  'record.cdr.recording',
]
const agentPermissionCodes = ['system.status.view']

export const adminRole: MockRole = {
  id: 1,
  domain: 'test.local',
  code: 'admin',
  name: '管理员',
  description: '全量权限角色',
  revision: 1,
  user_count: 1,
  permissions: allPermissionCodes,
  created_at: '2026-12-21T09:00:00Z',
  updated_at: '2026-12-21T09:00:00Z',
}
export const supervisorRole: MockRole = {
  id: 2,
  domain: 'test.local',
  code: 'supervisor',
  name: '值班主管',
  description: '运营与记录权限',
  revision: 1,
  user_count: 1,
  permissions: supervisorPermissionCodes,
  created_at: '2026-12-21T09:00:00Z',
  updated_at: '2026-12-21T09:00:00Z',
}
export const agentRole: MockRole = {
  id: 3,
  domain: 'test.local',
  code: 'agent',
  name: '坐席',
  description: '仅系统状态查看',
  revision: 1,
  user_count: 1,
  permissions: agentPermissionCodes,
  created_at: '2026-12-21T09:00:00Z',
  updated_at: '2026-12-21T09:00:00Z',
}

export const rootDepartment: MockDepartment = {
  id: 1,
  domain: 'test.local',
  name: '客服中心',
  path: '/1/',
  sort: 0,
  revision: 1,
  user_count: 1,
  created_at: '2026-12-21T09:00:00Z',
  updated_at: '2026-12-21T09:00:00Z',
}

export const adminUser: MockUser = {
  id: 1,
  domain: 'test.local',
  username: 'admin',
  display_name: '管理员',
  role_id: 1,
  role: { id: 1, code: 'admin', name: '管理员' },
  department_id: 1,
  department: { id: 1, name: '客服中心' },
  permissions: allPermissionCodes,
  primary_device_number: '',
  acd_enabled: false,
  enabled: true,
  revision: 1,
  last_login_at: '2026-12-21T09:00:00Z',
  created_at: '2026-12-21T09:00:00Z',
  updated_at: '2026-12-21T09:00:00Z',
}

export const supervisorUser: MockUser = {
  id: 2,
  domain: 'test.local',
  username: 'supervisor',
  display_name: '值班主管',
  role_id: 2,
  role: { id: 2, code: 'supervisor', name: '值班主管' },
  permissions: supervisorPermissionCodes,
  primary_device_number: '1001',
  acd_enabled: false,
  enabled: true,
  revision: 1,
  created_at: '2026-12-21T09:00:00Z',
  updated_at: '2026-12-21T09:00:00Z',
}

export const agentUser: MockUser = {
  id: 3,
  domain: 'test.local',
  username: 'agent1',
  display_name: '客服小王',
  role_id: 3,
  role: { id: 3, code: 'agent', name: '坐席' },
  department_id: 1,
  department: { id: 1, name: '客服中心' },
  permissions: agentPermissionCodes,
  primary_device_number: '1002',
  acd_enabled: true,
  enabled: true,
  revision: 1,
  created_at: '2026-12-21T09:00:00Z',
  updated_at: '2026-12-21T09:00:00Z',
}

export const defaultPasswords: Record<string, string> = {
  admin: 'admin12345',
  supervisor: 'supervisor12345',
  agent1: 'agent12345',
}

export function makeAgent(overrides: Record<string, unknown> = {}) {
  return {
    user_id: 3,
    domain: 'test.local',
    username: 'agent1',
    display_name: '客服小王',
    acd_state: 'available',
    current_device_number: '1002',
    registered: true,
    registrar: 'fs1',
    state_since: '2026-12-21T09:00:00Z',
    stats: { answered: 3, missed: 0, talk_seconds: 120 },
    revision: 1,
    ...overrides,
  }
}

export function makeQueue(overrides: Record<string, unknown> = {}) {
  return {
    domain: 'test.local',
    name: 'sales',
    strategy: 'longest_idle_agent',
    max_wait_seconds: 300,
    ring_timeout_seconds: 30,
    retry_delay_seconds: 10,
    wrap_up_seconds: 15,
    max_waiting_calls: 50,
    service_level_target_seconds: 20,
    moh: 'local_stream://default',
    tts_engine: '',
    tts_voice: '',
    announce_template: '',
    announce_interval_seconds: 0,
    enabled: true,
    revision: 1,
    members: [{ user_id: 3, penalty: 0, enabled: true }],
    ...overrides,
  }
}

export function makeQueueState(overrides: Record<string, unknown> = {}) {
  return {
    queue_name: 'sales',
    waiting_calls: 1,
    longest_wait_seconds: 42,
    assigned_agents: 0,
    agents: { total: 1, available: 1, paused: 0, wrap_up: 0, logged_out: 0, not_ready: 0 },
    stats: { offered: 5, answered: 3, abandoned: 1, canceled: 0, timeout: 0, overflow: 0, unavailable: 0 },
    ...overrides,
  }
}

export function makeWaitingCall(overrides: Record<string, unknown> = {}) {
  return {
    call_id: 'call-waiting-1',
    node: 'fs1',
    queue_attempt_id: 'attempt-1',
    queue_name: 'sales',
    caller: '13800000001',
    callee: '9999',
    direction: 'inbound',
    enqueued_at: new Date(Date.now() - 30_000).toISOString(),
    max_wait_seconds: 300,
    ...overrides,
  }
}

export function makeCall(overrides: Record<string, unknown> = {}) {
  return {
    call_id: 'call-1',
    node: 'fs1',
    domain: 'test.local',
    direction: 'inbound',
    state: 'bridged',
    caller: '13800000001',
    callee: '1002',
    started_at: new Date(Date.now() - 60_000).toISOString(),
    answered_at: new Date(Date.now() - 50_000).toISOString(),
    bridged_at: new Date(Date.now() - 45_000).toISOString(),
    legs: [],
    ...overrides,
  }
}

export function makeMonitor(overrides: Record<string, unknown> = {}) {
  return {
    id: 'monitor-1',
    state: 'active',
    mode: 'listen',
    supervisor_device_number: '1001',
    target_device_number: '1002',
    target_call_id: 'call-1',
    target_leg_id: 'leg-1',
    supervisor_leg_id: 'monitor-1',
    dtmf_control: true,
    requested_at: new Date(Date.now() - 10_000).toISOString(),
    activated_at: new Date(Date.now() - 9_000).toISOString(),
    ...overrides,
  }
}

export class MockBackend {
  currentUser: MockUser | null = null
  users: MockUser[] = [adminUser, supervisorUser, agentUser]
  roles: MockRole[] = [adminRole, supervisorRole, agentRole]
  departments: MockDepartment[] = [rootDepartment]
  passwords: Record<string, string> = { ...defaultPasswords }
  devices: any[] = [
    {
      domain: 'test.local',
      number: '1002',
      display_name: '客服小王',
      enabled: true,
      call_timeout: 30,
      user_context: 'default',
      caller_id_name: '1002',
      caller_id_number: '1002',
      revision: 1,
    },
  ]
  queues: any[] = [makeQueue()]
  queueStates: Record<string, any> = { sales: makeQueueState() }
  agents: any[] = [makeAgent()]
  waiting: any[] = [makeWaitingCall()]
  calls: any[] = [makeCall()]
  monitors: any[] = [makeMonitor()]
  cdrCalls: any[] = []
  flows: any[] = []
  flowVersions: Record<string, any> = {}
  flowKinds: any[] = []
  flowLimits: any = {
    max_nodes: 500,
    max_exports: 30,
    node_id_pattern: '^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$',
    call_attributes: ['call.id'],
  }
  auditLogs: any[] = []
  configStatus: any = {
    generation: 3,
    routing_generation: 3,
    queues_applied_generation: 3,
    gateways_applied_generation: 3,
    pending: false,
    loaded_at: '2026-12-21T09:00:00Z',
    last_attempt_at: '2026-12-21T09:00:00Z',
    last_success_at: '2026-12-21T09:00:00Z',
    last_error: '',
    consecutive_failures: 0,
    device_count: 1,
    inbound_route_count: 0,
    trunk_count: 0,
    outbound_route_count: 0,
    queue_count: 1,
  }
  systemStatus: any = {
    version: 'test-version',
    uptime_seconds: 3600,
    nodes: [
      {
        name: 'fs1',
        addr: '127.0.0.1:8021',
        connected: true,
        writer_count: 2,
        reconnect_count: 0,
        connected_at: '2026-12-21T09:00:00Z',
        last_event_at: '2026-12-21T09:30:00Z',
      },
    ],
    active_call_count: 1,
  }
  retentionStatus: any[] = [
    {
      target: 'cdr',
      configured: true,
      retention_seconds: 2592000,
      interval_seconds: 3600,
      last_run_at: '2026-12-21T08:00:00Z',
      last_success_at: '2026-12-21T08:00:00Z',
      last_deleted_rows: 0,
      last_deleted_files: 0,
      total_deleted_rows: 0,
      total_deleted_files: 0,
    },
  ]

  loginError: MockReply | null = null
  refreshFails = false
  intercept: ((req: MockRequest) => MockReply | undefined | Promise<MockReply | undefined>) | null =
    null

  requests: MockRequest[] = []
  socketEntries: SocketEntry[] = []
  wsTicketCount = 0
  wsConnectCount = 0
  wsSubscriptions: Array<{ id: string; types: string[] }> = []
  revisions = new Map<string, number>()
  pageErrors: string[] = []
  consoleErrors: string[] = []

  install(page: Page): void {
    this.pageErrors = []
    this.consoleErrors = []
    page.on('pageerror', (error) => this.pageErrors.push(error.message))
    page.on('console', (message) => {
      if (message.type() === 'error') this.consoleErrors.push(message.text())
    })
    void page.route('**/api/v1/**', (route) => this.handle(route))
    void page.routeWebSocket(/\/api\/v1\/events\/ws/, (ws) => this.handleWebSocket(ws))
  }

  async login(page: Page, username: string, password: string): Promise<void> {
    await page.goto('/console/login')
    await page.getByPlaceholder('请输入用户名').fill(username)
    await page.getByPlaceholder('请输入密码').fill(password)
    await page.getByRole('button', { name: '登录' }).click()
  }

  async handle(route: Route): Promise<void> {
    const request = route.request()
    const url = new URL(request.url())
    const path = url.pathname.replace(/^\/api\/v1/, '')
    let body: any
    try {
      body = request.postDataJSON()
    } catch {
      body = undefined
    }
    const ctx: MockRequest = {
      method: request.method(),
      path,
      query: url.searchParams,
      body,
    }
    this.requests.push(ctx)

    const intercepted = await this.intercept?.(ctx)
    if (intercepted) {
      await this.fulfillReply(route, this.wrapReply(intercepted))
      return
    }

    const reply = await this.dispatch(ctx)
    await this.fulfillReply(route, this.wrapReply(reply))
  }

  private async fulfillReply(route: Route, reply: MockReply): Promise<void> {
    await route.fulfill({
      status: reply.status,
      contentType: reply.contentType ?? 'application/json',
      body: reply.rawBody !== undefined ? reply.rawBody : JSON.stringify(reply.body ?? {}),
      headers: reply.headers,
    })
  }

  private wrapReply(reply: MockReply): MockReply {
    if (reply.rawBody !== undefined) {
      return reply
    }
    const body = reply.body as any
    if (body && typeof body === 'object' && 'code' in body && 'data' in body && 'request_id' in body) {
      return reply
    }
    if (reply.status >= 400) {
      return {
        ...reply,
        body: {
          code: typeof body?.code === 'string' ? body.code : 'ERROR',
          message: typeof body?.message === 'string' ? body.message : '',
          data: body?.data ?? null,
          request_id: 'mock-request',
        },
      }
    }
    return {
      ...reply,
      body: { code: 'OK', message: 'ok', data: reply.body ?? null, request_id: 'mock-request' },
    }
  }

  private async dispatch(req: MockRequest): Promise<MockReply> {
    const { method, path } = req

    if (method === 'POST' && path === '/auth/console/login') {
      if (this.loginError) return this.loginError
      const username = String(req.body?.username ?? '')
      const password = String(req.body?.password ?? '')
      const user = this.users.find((item) => item.username === username)
      if (!user || this.passwords[username] !== password || !user.enabled) {
        return { status: 401, body: { code: 'INVALID_CREDENTIALS', message: 'invalid credentials' } }
      }
      this.currentUser = user
      return { status: 200, body: this.tokenResponse(user) }
    }
    if (method === 'POST' && path === '/auth/console/refresh') {
      if (!this.currentUser || this.refreshFails) {
        return { status: 401, body: { code: 'UNAUTHORIZED', message: 'session expired' } }
      }
      return { status: 200, body: this.tokenResponse(this.currentUser) }
    }
    if (method === 'POST' && (path === '/auth/console/logout' || path === '/auth/logout')) {
      this.currentUser = null
      return { status: 200, body: { result: 'logged_out' } }
    }
    if (method === 'POST' && path === '/auth/password') {
      return { status: 200, body: { result: 'password_changed' } }
    }

    if (!this.currentUser) {
      return { status: 401, body: { code: 'UNAUTHORIZED', message: '未登录或登录已过期' } }
    }

    if (method === 'GET' && path === '/auth/me') {
      return { status: 200, body: this.currentUser }
    }
    if (method === 'POST' && path === '/events/tickets') {
      this.wsTicketCount += 1
      return {
        status: 200,
        body: { ticket: `ticket-${this.wsTicketCount}`, expires_at: new Date(Date.now() + 30_000).toISOString() },
      }
    }
    if (method === 'GET' && path === '/query-policies') {
      return {
        status: 200,
        body: {
          timezone: 'Asia/Shanghai',
          utc_offset_seconds: 28800,
          server_now: '2026-12-21T12:00:00+08:00',
          policies: {
            cdr_calls: {
              default_preset: 'last24h',
              default_span_seconds: 86400,
              max_span_seconds: 31 * 86400,
              max_lookback_seconds: 180 * 86400,
              presets: ['today', 'last24h', 'last7d', 'last30d'],
            },
            cdr_queue_attempts: {
              default_preset: 'last24h',
              default_span_seconds: 86400,
              max_span_seconds: 31 * 86400,
              max_lookback_seconds: 180 * 86400,
              presets: ['today', 'last24h', 'last7d', 'last30d'],
            },
            audit_logs: {
              default_preset: 'last7d',
              default_span_seconds: 7 * 86400,
              max_span_seconds: 30 * 86400,
              max_lookback_seconds: 90 * 86400,
              presets: ['last24h', 'last7d', 'last30d'],
            },
            flow_runs: {
              default_preset: 'last7d',
              default_span_seconds: 7 * 86400,
              max_span_seconds: 30 * 86400,
              max_lookback_seconds: 31 * 86400,
              presets: ['last24h', 'last7d', 'last30d'],
            },
            reports: {
              default_preset: 'today',
              default_span_seconds: 86400,
              max_span_seconds: 366 * 86400,
              max_lookback_seconds: 0,
              presets: ['today', 'yesterday', 'last7d', 'last30d'],
            },
            report_timeline: {
              default_preset: 'last7d',
              default_span_seconds: 7 * 86400,
              max_span_seconds: 7 * 86400,
              max_lookback_seconds: 0,
              presets: ['last24h', 'last7d'],
            },
          },
        },
      }
    }
    if (method === 'GET' && path === '/version') {
      return { status: 200, body: { version: this.systemStatus.version } }
    }
    if (method === 'GET' && path === '/system/status') {
      return { status: 200, body: this.systemStatus }
    }
    if (method === 'GET' && path === '/system/config/status') {
      return { status: 200, body: this.configStatus }
    }
    if (method === 'GET' && path === '/system/retention/status') {
      return { status: 200, body: { targets: this.retentionStatus } }
    }
    if (method === 'POST' && path === '/system/config/reload') {
      return { status: 202, body: { result: 'reconcile_requested' } }
    }
    if (method === 'GET' && path === '/system/nodes') {
      return { status: 200, body: { nodes: this.systemStatus.nodes.map((n: any) => ({ name: n.name, connected: n.connected })) } }
    }
    if (method === 'GET' && path === '/agents') {
      return { status: 200, body: { agents: this.agents } }
    }
    if (method === 'GET' && path === '/devices/options') {
      const items = this.devices.map((d: any) => ({
        value: d.number,
        label: d.display_name ? `${d.display_name} (${d.number})` : d.number,
        enabled: d.enabled !== false,
        number: d.number,
        display_name: d.display_name,
      }))
      return { status: 200, body: { items, total: items.length, limit: 200 } }
    }
    if (method === 'GET' && path === '/users/options') {
      const roleId = Number(req.query.get('role_id') || 0)
      const items = this.users
        .filter((u) => !roleId || u.role_id === roleId)
        .map((u) => ({
          value: u.id,
          label: u.display_name ? `${u.display_name} (${u.username})` : u.username,
          enabled: u.enabled,
          acd_enabled: Boolean(u.acd_enabled),
          role_id: u.role_id,
          role: u.role,
          department_id: u.department_id,
          department: u.department,
          username: u.username,
          display_name: u.display_name,
        }))
      return { status: 200, body: { items, total: items.length, limit: 200 } }
    }
    if (method === 'GET' && path === '/roles/options') {
      const items = this.roles.map((role) => ({
        value: role.id, label: `${role.name} (${role.code})`, enabled: true,
        id: role.id, code: role.code, name: role.name, description: role.description,
      }))
      return { status: 200, body: { items, total: items.length, limit: 200 } }
    }
    if (method === 'GET' && path === '/roles') {
      const items = this.roles.map((role) => ({
        ...role,
        permissions: undefined,
        user_count: this.users.filter((u) => u.role_id === role.id).length,
      }))
      return { status: 200, body: { items, total: items.length, limit: 20, offset: 0 } }
    }
    if (method === 'POST' && path === '/roles') {
      if (this.roles.some((role) => role.code === req.body?.code)) {
        return { status: 409, body: { code: 'ROLE_CODE_EXISTS', message: '角色标识已存在' } }
      }
      const created: MockRole = {
        id: Math.max(0, ...this.roles.map((role) => role.id)) + 1,
        domain: 'test.local', code: req.body?.code, name: req.body?.name,
        description: req.body?.description ?? '', revision: 1, user_count: 0,
        permissions: req.body?.permissions ?? [], created_at: nowISO(), updated_at: nowISO(),
      }
      this.roles.push(created)
      return { status: 201, body: created }
    }
    if (method === 'GET' && path.startsWith('/roles/')) {
      const id = Number(path.slice('/roles/'.length))
      const role = this.roles.find((item) => item.id === id)
      return role ? { status: 200, body: role } : { status: 404, body: { code: 'ROLE_NOT_FOUND', message: '角色不存在' } }
    }
    if (method === 'PUT' && path.startsWith('/roles/')) {
      const id = Number(path.slice('/roles/'.length))
      const role = this.roles.find((item) => item.id === id)
      if (!role) return { status: 404, body: { code: 'ROLE_NOT_FOUND', message: '角色不存在' } }
      if (req.body?.revision !== undefined && req.body.revision !== role.revision) {
        return { status: 409, body: { code: 'ROLE_REVISION_CONFLICT', message: 'role changed' } }
      }
      Object.assign(role, {
        code: req.body?.code ?? role.code, name: req.body?.name ?? role.name,
        description: req.body?.description ?? role.description,
        permissions: req.body?.permissions ?? role.permissions,
        revision: role.revision + 1, updated_at: nowISO(),
      })
      for (const user of this.users) {
        if (user.role_id === role.id) {
          user.permissions = [...(role.permissions ?? [])]
          user.role = { id: role.id, code: role.code, name: role.name }
        }
      }
      if (this.currentUser?.role_id === role.id) {
        this.currentUser.permissions = [...(role.permissions ?? [])]
        this.currentUser.role = { id: role.id, code: role.code, name: role.name }
      }
      return { status: 200, body: role }
    }
    if (method === 'DELETE' && path.startsWith('/roles/')) {
      const id = Number(path.slice('/roles/'.length))
      if (this.users.some((u) => u.role_id === id)) {
        return { status: 409, body: { code: 'ROLE_IN_USE', message: '角色仍分配给用户' } }
      }
      this.roles = this.roles.filter((role) => role.id !== id)
      return { status: 200, body: null }
    }
    if (method === 'GET' && path === '/departments')
      return { status: 200, body: { items: this.departments, total: this.departments.length } }
    if (method === 'GET' && path === '/departments/options')
      return { status: 200, body: { items: this.departments.map((d) => ({
        value: d.id, label: d.name, enabled: true, id: d.id, parent_id: d.parent_id, name: d.name, path: d.path,
      })), total: this.departments.length, limit: 200 } }
    if (method === 'POST' && path === '/departments') {
      const created: MockDepartment = {
        id: Math.max(0, ...this.departments.map((d) => d.id)) + 1,
        domain: 'test.local', parent_id: req.body?.parent_id ?? undefined,
        name: req.body?.name, path: '/', sort: req.body?.sort ?? 0,
        revision: 1, user_count: 0, created_at: nowISO(), updated_at: nowISO(),
      }
      created.path = `${this.departments.find((d) => d.id === created.parent_id)?.path ?? '/'}${created.id}/`
      this.departments.push(created)
      return { status: 201, body: created }
    }
    if (method === 'GET' && path.startsWith('/departments/')) {
      const id = Number(path.slice('/departments/'.length))
      const dept = this.departments.find((item) => item.id === id)
      return dept ? { status: 200, body: dept } : { status: 404, body: { code: 'DEPARTMENT_NOT_FOUND', message: '部门不存在' } }
    }
    if (method === 'PUT' && path.startsWith('/departments/')) {
      const id = Number(path.slice('/departments/'.length))
      const dept = this.departments.find((item) => item.id === id)
      if (!dept) return { status: 404, body: { code: 'DEPARTMENT_NOT_FOUND', message: '部门不存在' } }
      Object.assign(dept, {
        parent_id: req.body?.parent_id ?? undefined, name: req.body?.name ?? dept.name,
        sort: req.body?.sort ?? dept.sort, revision: dept.revision + 1, updated_at: nowISO(),
      })
      return { status: 200, body: dept }
    }
    if (method === 'DELETE' && path.startsWith('/departments/')) {
      const id = Number(path.slice('/departments/'.length))
      if (this.users.some((u) => u.department_id === id)) {
        return { status: 409, body: { code: 'DEPARTMENT_IN_USE', message: '部门仍有用户' } }
      }
      this.departments = this.departments.filter((dept) => dept.id !== id)
      return { status: 200, body: null }
    }
    if (method === 'GET' && path === '/queues/options') {
      const items = this.queues.map((q: any) => ({
        value: q.name,
        label: q.name,
        enabled: q.enabled !== false,
        name: q.name,
        strategy: q.strategy,
        members: q.members ?? [],
      }))
      return { status: 200, body: { items, total: items.length, limit: 200 } }
    }
    if (method === 'GET' && path === '/trunks/options') {
      return { status: 200, body: { items: [], total: 0, limit: 200 } }
    }
    if (method === 'GET' && path === '/flows/options') {
      const items = this.flows.map((f: any) => ({
        value: f.flow_id,
        label: `${f.name} (${f.flow_id})`,
        enabled: true,
        flow_id: f.flow_id,
        name: f.name,
      }))
      return { status: 200, body: { items, total: items.length, limit: 200 } }
    }
    if (method === 'GET' && path === '/queues') {
      const items = this.queues
      return { status: 200, body: { items, total: items.length, limit: 20, offset: 0 } }
    }
    if (method === 'GET' && path === '/queues/waiting') {
      const queueName = req.query.get('queue_name') || ''
      const waiting = queueName
        ? this.waiting.filter((item: any) => item.queue_name === queueName)
        : this.waiting
      return { status: 200, body: { waiting } }
    }
    if (method === 'GET' && path.startsWith('/queues/') && path.endsWith('/state')) {
      const name = decodeURIComponent(path.slice('/queues/'.length, -'/state'.length))
      return { status: 200, body: this.queueStates[name] ?? makeQueueState({ queue_name: name, waiting_calls: 0 }) }
    }
    if (method === 'GET' && path.startsWith('/queues/')) {
      const name = decodeURIComponent(path.slice('/queues/'.length))
      const queue = this.queues.find((item) => item.name === name)
      return queue ? { status: 200, body: queue } : { status: 404, body: { code: 'QUEUE_NOT_FOUND', message: 'not found' } }
    }
    if (method === 'GET' && path === '/calls') {
      return {
        status: 200,
        body: { items: this.calls, total: this.calls.length, limit: 50, offset: 0 },
      }
    }
    if (method === 'GET' && path.startsWith('/calls/')) {
      const callId = decodeURIComponent(path.slice('/calls/'.length))
      const call = this.calls.find((item) => item.call_id === callId)
      return call ? { status: 200, body: call } : { status: 404, body: { code: 'CALL_NOT_FOUND', message: '通话不存在' } }
    }
    if (method === 'POST' && path.startsWith('/calls')) {
      return { status: 200, body: { result: 'ok' } }
    }
    if (method === 'GET' && path === '/monitors') {
      return { status: 200, body: { monitors: this.monitors } }
    }
    if (method === 'POST' && path.startsWith('/monitors/') && path.endsWith('/stop')) {
      return { status: 200, body: { result: 'monitor_stopped', monitor_id: 'monitor-1' } }
    }
    if (method === 'POST' && (path === '/monitors/listen' || path === '/monitors/whisper' || path === '/monitors/barge')) {
      const mode = path.split('/').pop()
      return { status: 202, body: { result: 'monitor_requested', monitor: { id: 'monitor-new', state: 'starting', mode, ...req.body } } }
    }
    if (method === 'PUT' && path.startsWith('/monitors/') && path.includes('/mode/')) {
      const mode = path.split('/').pop()
      return { status: 200, body: { result: 'mode_changed', monitor_id: 'monitor-1', mode, monitor: { ...this.monitors[0], mode } } }
    }
    if (method === 'GET' && path === '/users') {
      const items = this.users
      return { status: 200, body: { items, total: items.length, limit: 20, offset: 0 } }
    }
    if (method === 'GET' && path.startsWith('/users/') && !path.endsWith('/options')) {
      const id = Number(path.slice('/users/'.length).split('/')[0])
      const user = this.users.find((item) => item.id === id)
      return user ? { status: 200, body: user } : { status: 404, body: { code: 'USER_NOT_FOUND', message: '用户不存在' } }
    }
    if (method === 'POST' && path === '/users') {
      if (this.users.some((user) => user.username === req.body?.username)) {
        return { status: 409, body: { code: 'USER_EXISTS', message: '用户名已存在' } }
      }
      const role = this.roles.find((item) => item.id === Number(req.body.role_id))
      if (!role) return { status: 400, body: { code: 'ROLE_NOT_FOUND', message: '角色不存在' } }
      const dept = this.departments.find((item) => item.id === Number(req.body.department_id))
      const created: MockUser = {
        id: Math.max(0, ...this.users.map((u) => u.id)) + 1,
        domain: this.currentUser.domain,
        username: req.body.username,
        display_name: req.body.display_name ?? '',
        role_id: role.id,
        role: { id: role.id, code: role.code, name: role.name },
        department_id: dept?.id,
        department: dept ? { id: dept.id, name: dept.name } : undefined,
        permissions: [...(role.permissions ?? [])],
        primary_device_number: req.body.primary_device_number ?? '',
        acd_enabled: Boolean(req.body.acd_enabled),
        enabled: req.body.enabled !== false,
        revision: 1,
        created_at: nowISO(),
        updated_at: nowISO(),
      }
      this.users.push(created)
      return { status: 201, body: created }
    }
    if (method === 'PUT' && path.startsWith('/users/')) {
      const id = Number(path.slice('/users/'.length).split('/')[0])
      const user = this.users.find((item) => item.id === id)
      if (!user) return { status: 404, body: { code: 'USER_NOT_FOUND', message: '用户不存在' } }
      const role = req.body?.role_id !== undefined ? this.roles.find((item) => item.id === Number(req.body.role_id)) : this.roles.find((item) => item.id === user.role_id)
      if (!role) return { status: 400, body: { code: 'ROLE_NOT_FOUND', message: '角色不存在' } }
      const deptId = req.body?.department_id === undefined ? user.department_id : req.body.department_id
      const dept = this.departments.find((item) => item.id === Number(deptId))
      Object.assign(user, {
        display_name: req.body?.display_name ?? user.display_name,
        role_id: role.id,
        role: { id: role.id, code: role.code, name: role.name },
        department_id: dept?.id,
        department: dept ? { id: dept.id, name: dept.name } : undefined,
        permissions: [...(role.permissions ?? [])],
        primary_device_number: req.body?.primary_device_number ?? user.primary_device_number,
        acd_enabled: req.body?.acd_enabled ?? user.acd_enabled,
        enabled: req.body?.enabled ?? user.enabled,
        revision: (req.body?.revision ?? user.revision ?? 0) + 1,
        updated_at: nowISO(),
      })
      return { status: 200, body: user }
    }
    if (method === 'DELETE' && path.startsWith('/users/')) {
      const id = Number(path.slice('/users/'.length).split('/')[0])
      this.users = this.users.filter((item) => item.id !== id)
      return { status: 200, body: { result: 'deleted' } }
    }
    if (method === 'GET' && path === '/devices') {
      const items = this.devices
      return { status: 200, body: { items, total: items.length, limit: 20, offset: 0 } }
    }
    if (method === 'GET' && path === '/audit-logs') {
      return {
        status: 200,
        body: {
          items: this.auditLogs,
          total: this.auditLogs.length,
          limit: 50,
          offset: 0,
          window: { from: req.query.get('from') ?? '', to: req.query.get('to') ?? '' },
        },
      }
    }
    if (method === 'GET' && path === '/cdr/calls') {
      return {
        status: 200,
        body: {
          items: this.cdrCalls,
          total: this.cdrCalls.length,
          limit: 50,
          offset: 0,
          window: { from: req.query.get('from') ?? '', to: req.query.get('to') ?? '' },
        },
      }
    }
    if (method === 'GET' && path.startsWith('/cdr/calls/')) {
      const callId = decodeURIComponent(path.slice('/cdr/calls/'.length))
      const call = this.cdrCalls.find((item) => item.call_id === callId)
      return call
        ? { status: 200, body: { call, legs: [], queue_attempts: [], flow_runs: [] } }
        : { status: 404, body: { code: 'CDR_NOT_FOUND', message: 'CDR 不存在' } }
    }
    if (method === 'GET' && path === '/cdr/queue-attempts') {
      return {
        status: 200,
        body: {
          items: [],
          total: 0,
          limit: 50,
          offset: 0,
          window: { from: req.query.get('from') ?? '', to: req.query.get('to') ?? '' },
        },
      }
    }
    if (method === 'GET' && path === '/flow-runs') {
      return {
        status: 200,
        body: {
          items: [],
          total: 0,
          limit: 20,
          offset: 0,
          window: { from: req.query.get('from') ?? '', to: req.query.get('to') ?? '' },
        },
      }
    }
    if (method === 'GET' && path === '/flow-runs/stats') {
      return {
        status: 200,
        body: {
          stats: [],
          window: { from: req.query.get('from') ?? '', to: req.query.get('to') ?? '' },
        },
      }
    }
    if (method === 'GET' && path === '/flow-kinds') {
      return { status: 200, body: { kinds: this.flowKinds, limits: this.flowLimits } }
    }
    if (method === 'GET' && path === '/flows') {
      const items = this.flows
      return { status: 200, body: { items, total: items.length, limit: 20, offset: 0 } }
    }
    if (method === 'GET' && path.startsWith('/flows/') && path.endsWith('/versions/options')) {
      const flowId = decodeURIComponent(path.slice('/flows/'.length, -'/versions/options'.length))
      const versions = this.flowVersions[flowId]
      const items = (versions?.versions ?? []).map((v: any) => ({
        value: v.version,
        label: `v${v.version}${v.version === versions.active ? '（当前发布）' : ''}`,
        enabled: true,
        version: v.version,
        active: v.version === versions.active,
      }))
      return { status: 200, body: { items, total: items.length, limit: 200 } }
    }
    if (method === 'GET' && path.startsWith('/flows/') && path.endsWith('/versions')) {
      const flowId = decodeURIComponent(path.slice('/flows/'.length, -'/versions'.length))
      const versions = this.flowVersions[flowId]
      const items = (versions?.versions ?? []).map((v: any) => ({
        flow_id: flowId,
        domain: this.currentUser.domain,
        name: v.name ?? flowId,
        version: v.version,
        active: v.version === versions.active,
        created_at: v.created_at ?? nowISO(),
        updated_at: v.created_at ?? nowISO(),
      }))
      return {
        status: 200,
        body: { items, total: items.length, limit: 20, offset: 0 },
      }
    }
    if (method === 'GET' && path.startsWith('/flows/')) {
      const rest = path.slice('/flows/'.length).split('/')
      const flowId = decodeURIComponent(rest[0])
      const versions = this.flowVersions[flowId]
      if (!versions) return { status: 404, body: { code: 'FLOW_NOT_FOUND', message: '流程不存在' } }
      const requested = rest[1] === 'versions' ? Number(rest[2]) : versions.active
      const version = versions.versions.find((item: any) => item.version === requested) ?? versions.versions[0]
      return version ? { status: 200, body: version } : { status: 404, body: { code: 'FLOW_NOT_FOUND', message: '流程版本不存在' } }
    }
    if (method === 'POST' && path.startsWith('/flows/') && path.endsWith('/validate')) {
      return { status: 200, body: { flow_id: '', valid: true, errors: [], warnings: [] } }
    }
    if (method === 'POST' && path.startsWith('/flows')) {
      return { status: 200, body: { flow_id: req.body?.flow_id, version: 1, definition: req.body } }
    }

    return { status: 404, body: { code: 'NOT_FOUND', message: `mock: no route for ${method} ${path}` } }
  }

  private tokenResponse(user: MockUser) {
    return {
      access_token: `test-access-${user.id}`,
      token_type: 'Bearer',
      expires_in: 900,
      refresh_expires_in: 3600,
      user,
    }
  }

  private handleWebSocket(ws: WebSocketRoute): void {
    this.wsConnectCount += 1
    const entry: SocketEntry = { ws, subscriptions: new Map() }
    this.socketEntries.push(entry)
    ws.onMessage((raw) => {
      let frame: any
      try {
        frame = JSON.parse(String(raw))
      } catch {
        return
      }
      if (frame.op === 'subscribe') {
        entry.subscriptions.set(frame.id, { types: Array.isArray(frame.types) ? frame.types : [] })
        this.wsSubscriptions.push({ id: frame.id, types: frame.types ?? [] })
        ws.send(JSON.stringify({ op: 'ack', id: frame.id, action: 'subscribe' }))
        for (const type of frame.types ?? []) {
          const data = this.snapshotData(type)
          if (data === null) continue
          const revision = this.revisions.get(type) ?? 1
          ws.send(
            JSON.stringify({
              op: 'snapshot',
              id: frame.id,
              type,
              ts: nowISO(),
              revision,
              data,
            }),
          )
        }
      } else if (frame.op === 'unsubscribe') {
        entry.subscriptions.delete(frame.id)
        ws.send(JSON.stringify({ op: 'unsubscribed', id: frame.id }))
      }
    })
  }

  private snapshotData(type: string): unknown[] | null {
    switch (type) {
      case 'device.state.changed':
        return this.agents
      case 'queue.waiting.changed':
        return this.waiting
      case 'call.state.changed':
        return this.calls
      case 'monitor.state.changed':
        return this.monitors
      default:
        return null
    }
  }

  private typeForFrameType(type?: string): string | null {
    if (type === 'agent') return 'device.state.changed'
    if (type === 'waiting') return 'queue.waiting.changed'
    if (type === 'call') return 'call.state.changed'
    if (type === 'monitor') return 'monitor.state.changed'
    return type ?? null
  }

  private sendToSubscribers(type: string, frame: unknown): void {
    for (const entry of this.socketEntries) {
      for (const subscription of entry.subscriptions.values()) {
        if (subscription.types.some((pattern) => this.matchesType(pattern, type))) {
          entry.ws.send(JSON.stringify(frame))
          break
        }
      }
    }
  }

  private matchesType(pattern: string, type: string): boolean {
    if (pattern === type) return true
    if (pattern.endsWith('.*')) {
      return type.startsWith(pattern.slice(0, -1))
    }
    return false
  }

  pushEvent(type: string, data: unknown, id = `event-${Date.now()}`): void {
    this.sendToSubscribers(type, { op: 'event', id, type, ts: nowISO(), data })
  }

  pushDelta(
    kind: 'agent' | 'waiting' | 'call' | 'monitor',
    upsert: unknown[] = [],
    remove: string[] = [],
    revision?: number,
  ): number {
    const type = this.typeForFrameType(kind)!
    const next = revision ?? (this.revisions.get(type) ?? 1) + 1
    this.revisions.set(type, next)
    for (const entry of this.socketEntries) {
      for (const [id, subscription] of entry.subscriptions) {
        if (subscription.types.includes(type)) {
          entry.ws.send(
            JSON.stringify({
              op: 'delta',
              id,
              type,
              ts: nowISO(),
              revision: next,
              data: { upsert, remove },
            }),
          )
        }
      }
    }
    return next
  }

  async dropConnections(): Promise<void> {
    const entries = [...this.socketEntries]
    this.socketEntries = []
    for (const entry of entries) {
      try {
        await entry.ws.close({ code: 1011, reason: 'test disconnect' })
      } catch {
        // Already closed.
      }
    }
  }

  hasRequest(method: string, path: string): boolean {
    return this.requests.some((item) => item.method === method && item.path === path)
  }

  lastRequest(method: string, path: string): MockRequest | undefined {
    return [...this.requests].reverse().find((item) => item.method === method && item.path === path)
  }
}
