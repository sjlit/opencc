import { expect, test } from '@playwright/test'

import type { MockReply } from './support/mockBackend'
import { MockBackend, adminUser, makeAgent } from './support/mockBackend'

const CALLER = '13800138000'
const AGENT_ID = 3

type Actions = Array<{ path: string; query: string; body: unknown }>

test.describe('坐席工作台', () => {
  let backend: MockBackend
  let device: Record<string, unknown>
  let agent: Record<string, unknown>
  let actions: Actions
  let wsDown: boolean

  function pushAgent(patch: Record<string, unknown>): void {
    agent = { ...agent, ...patch, revision: Number(agent.revision ?? 1) + 1 }
    backend.agents = [agent]
    backend.pushDelta('agent', [agent])
  }

  function hasAction(path: string): boolean {
    return actions.some((item) => item.path === path)
  }

  // Self-service endpoints the generic mock backend does not know.
  function installWorkbenchApi(): void {
    backend.intercept = (req): MockReply | undefined => {
      if (wsDown && req.method === 'POST' && req.path === '/events/tickets') {
        return { status: 503, body: { code: 'UNAVAILABLE', message: 'events are down' } }
      }
      if (req.method === 'GET' && req.path === '/me/device') return { status: 200, body: device }
      if (req.method === 'GET' && req.path === '/me/disposition-codes') {
        return {
          status: 200,
          body: {
            items: [
              { id: 1, queue_name: 'sales', code: 'sold', label: '成交', require_note: false, enabled: true, sort: 0, revision: 1 },
              { id: 2, queue_name: 'sales', code: 'callback', label: '回访', require_note: true, enabled: true, sort: 1, revision: 1 },
            ],
            total: 2,
          },
        }
      }
      if (req.method === 'POST' && req.path.startsWith('/me/')) {
        actions.push({ path: req.path, query: req.query.toString(), body: req.body })
        if (req.path === '/me/agent/wrap-up') {
          return {
            status: 200,
            body: {
              result: 'wrap_up_finished',
              agent: { ...agent, acd_state: 'available', assignment: undefined, wrap_up_call_id: undefined, last_call_id: 'call-1' },
            },
          }
        }
        if (req.path.startsWith('/me/agent/')) return { status: 200, body: { result: 'ok', agent } }
        // The device follows hold/unhold a moment later, like FreeSWITCH does.
        if (req.path === '/me/device/hold' || req.path === '/me/device/unhold') {
          const held = req.path.endsWith('/hold')
          device = {
            ...device,
            state: held ? 'held' : 'talking',
            call: { ...(device.call as object | undefined), call_id: 'call-1', node: 'fs1', state: 'bridged', leg_id: 'leg-a', held },
          }
        }
        return {
          status: 200,
          body: { result: 'requested', device_number: '1002', domain: 'test.local', call_id: 'call-1', node: 'fs1' },
        }
      }
      return undefined
    }
  }

  test.beforeEach(async ({ page }) => {
    backend = new MockBackend()
    // A workspace-only account: no monitoring permission at all.
    backend.users = backend.users.map((user) =>
      user.username === 'agent1' ? { ...user, permissions: ['workspace.view'] } : user,
    )
    agent = makeAgent({ acd_state: 'logged_out', current_device_number: undefined, registered: false })
    backend.agents = [agent]
    backend.waiting = []
    backend.calls = []
    backend.monitors = []
    device = { number: '1002', state: 'idle', registration: { registered: true } }
    actions = []
    wsDown = false
    installWorkbenchApi()
    backend.install(page)
  })

  test('坐席登录后收到来电弹屏、接听、保持，并在话后小结后恢复可用', async ({ page }) => {
    await backend.login(page, 'agent1', 'agent12345')
    await expect(page).toHaveURL(/\/console\/workspace$/)
    await expect(page.getByRole('heading', { name: '坐席工作台' })).toBeVisible()
    await expect(page.getByText('未登录坐席')).toBeVisible()
    await expect(page.getByRole('menuitem', { name: '运营总览' })).toHaveCount(0)

    // 登录走自助接口，不需要班长权限。
    await page.getByRole('button', { name: '登录坐席' }).first().click()
    const loginDialog = page.getByRole('dialog', { name: '登录坐席' })
    await expect(loginDialog).toBeVisible()
    await loginDialog.getByRole('button', { name: '确认登录' }).click()
    await expect.poll(() => hasAction('/me/agent/login')).toBe(true)
    expect(actions.find((item) => item.path === '/me/agent/login')?.body).toEqual({ device_number: '1002' })
    expect(backend.hasRequest('POST', '/agents/3/login')).toBe(false)

    pushAgent({ acd_state: 'available', current_device_number: '1002', registered: true })
    await expect(page.getByText('可用，等待来电')).toBeVisible()
    await expect(page.getByText('实时', { exact: true })).toBeVisible()

    // 队列分配到达：弹屏显示主叫、队列和客户已等待时长。
    const now = Date.now()
    const assignment = {
      queue_name: 'sales',
      call_id: 'call-1',
      node: 'fs1',
      offered_at: new Date(now - 5_000).toISOString(),
      enqueued_at: new Date(now - 47_000).toISOString(),
      wait_seconds: 42,
      caller: CALLER,
      callee: '9999',
      direction: 'inbound',
    }
    pushAgent({ assignment })
    const incoming = page.getByRole('dialog', { name: '来电' })
    await expect(incoming).toBeVisible()
    await expect(incoming.getByText(CALLER)).toBeVisible()
    await expect(incoming.getByText('sales', { exact: true })).toBeVisible()
    await expect(incoming.getByText(/客户已等待 00:(4[7-9]|5\d)/)).toBeVisible()

    // 接听：自助接口挂断的是坐席自己的分机 leg。
    await incoming.getByRole('button', { name: '接听' }).click()
    await expect.poll(() => hasAction('/me/device/answer')).toBe(true)
    const answeredAt = new Date().toISOString()
    pushAgent({ assignment: { ...assignment, answered_at: answeredAt, connected_at: answeredAt } })
    await expect(incoming).toBeHidden()
    await expect(page.getByText('通话中', { exact: true }).first()).toBeVisible()
    await expect(page.getByRole('button', { name: '挂断' })).toBeVisible()

    // 保持 / 取消保持：按钮立即翻转，接口各调用一次。
    await page.getByRole('button', { name: '保持', exact: true }).click()
    await expect.poll(() => hasAction('/me/device/hold')).toBe(true)
    await page.getByRole('button', { name: '取消保持' }).click()
    await expect.poll(() => hasAction('/me/device/unhold')).toBe(true)

    // 客户挂断：进入话后处理。设备轮询此刻仍会报出旧通话，不能让通话面板残留。
    pushAgent({
      assignment: undefined,
      acd_state: 'wrap_up',
      wrap_up_call_id: 'call-1',
      wrap_up_queue_name: 'sales',
      wrap_up_until: new Date(Date.now() + 60_000).toISOString(),
    })
    const wrapUp = page.locator('.wrap-up')
    await expect(wrapUp).toBeVisible()
    await expect(wrapUp.getByText(/剩余 00:\d\d/)).toBeVisible()
    await expect(page.getByRole('button', { name: '完成话后' }).first()).toBeVisible()

    await wrapUp.locator('.el-select').click()
    await page.locator('.el-select-dropdown__item:visible', { hasText: '成交（sold）' }).click()
    await wrapUp.getByRole('button', { name: '完成话后' }).click()
    await expect
      .poll(() => actions.find((item) => item.path === '/me/agent/wrap-up')?.body)
      .toEqual({ code: 'sold', finish: true })

    device = { number: '1002', state: 'idle', registration: { registered: true } }
    pushAgent({
      acd_state: 'available',
      wrap_up_call_id: undefined,
      wrap_up_queue_name: undefined,
      wrap_up_until: undefined,
      last_call_id: 'call-1',
      last_queue_name: 'sales',
    })
    await expect(wrapUp).toBeHidden()
    await expect(page.getByText('可用，等待来电')).toBeVisible()
    // 本通已填写小结，不再提示补录。
    await expect(page.getByText('补录上一通小结')).toHaveCount(0)

    expect(backend.pageErrors).toEqual([])
  })

  test('实时通道不可用时按设备轮询弹屏，拒接只挂断坐席自己的 leg', async ({ page }) => {
    await backend.login(page, 'agent1', 'agent12345')
    await expect(page.getByText('未登录坐席')).toBeVisible()

    pushAgent({ acd_state: 'available', current_device_number: '1002', registered: true })
    await expect(page.getByText('可用，等待来电')).toBeVisible()

    // 通道断开且无法重连：页面退回 5 秒一次的设备轮询。
    wsDown = true
    await backend.dropConnections()
    await expect(page.getByText('轮询', { exact: true })).toBeVisible({ timeout: 15_000 })

    const ringingAt = new Date(Date.now() - 3_000).toISOString()
    device = {
      number: '1002',
      state: 'ringing',
      registration: { registered: true },
      current_user: { user_id: AGENT_ID, acd_state: 'available' },
      call: { call_id: 'call-2', node: 'fs1', state: 'ringing', leg_id: 'leg-b', started_at: ringingAt, peer: CALLER },
    }
    const incoming = page.getByRole('dialog', { name: '来电' })
    await expect(incoming).toBeVisible({ timeout: 15_000 })
    await expect(incoming.getByText(CALLER)).toBeVisible()
    // 直接呼入没有队列信息。
    await expect(incoming.getByText('直接呼入')).toBeVisible()

    await incoming.getByRole('button', { name: '拒接' }).click()
    await expect.poll(() => hasAction('/me/device/hangup')).toBe(true)
    const reject = actions.find((item) => item.path === '/me/device/hangup')
    expect(reject?.query).toBe('scope=leg&cause=CALL_REJECTED')

    device = { number: '1002', state: 'idle', registration: { registered: true }, current_user: { user_id: AGENT_ID, acd_state: 'available' } }
    await expect(incoming).toBeHidden({ timeout: 15_000 })
    await expect(page.getByText('可用，等待来电')).toBeVisible()
  })
})

test.describe('结果码管理', () => {
  test('管理员新增结果码并按队列筛选', async ({ page }) => {
    const backend = new MockBackend()
    backend.currentUser = adminUser
    const items = [
      { id: 1, domain: 'test.local', code: 'sold', label: '成交', require_note: false, enabled: true, sort: 0, revision: 1 },
      { id: 2, domain: 'test.local', queue_name: 'sales', code: 'callback', label: '回访', require_note: true, enabled: true, sort: 1, revision: 1 },
    ]
    const created: unknown[] = []
    backend.intercept = (req): MockReply | undefined => {
      if (req.method === 'GET' && req.path === '/disposition-codes') return { status: 200, body: { items, total: items.length } }
      if (req.method === 'POST' && req.path === '/disposition-codes') {
        created.push(req.body)
        return { status: 201, body: { id: 3, domain: 'test.local', ...req.body, revision: 1 } }
      }
      return undefined
    }
    backend.install(page)

    await page.goto('/console/setting/disposition')
    await expect(page.getByRole('heading', { name: '结果码' })).toBeVisible()
    await expect(page.getByText('callback')).toBeVisible()
    await expect(page.getByText('通用', { exact: true })).toBeVisible()
    await expect(page.getByText('共 2 条')).toBeVisible()

    await page.getByRole('button', { name: '新增结果码' }).click()
    const dialog = page.getByRole('dialog', { name: '新增结果码' })
    await dialog.getByPlaceholder('如 sold、callback、not_interested').fill('not_interested')
    await dialog.getByPlaceholder('坐席在话后处理中看到的名称').fill('暂无需求')
    await dialog.getByRole('button', { name: '保存' }).click()
    await expect
      .poll(() => created[0])
      .toEqual({
        queue_name: '',
        code: 'not_interested',
        label: '暂无需求',
        require_note: false,
        sort: 0,
        enabled: true,
      })
    await expect(dialog).toBeHidden()
    expect(backend.pageErrors).toEqual([])
  })
})
