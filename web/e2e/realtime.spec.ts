import { expect, test } from '@playwright/test'

import { MockBackend, adminUser, makeAgent, makeWaitingCall } from './support/mockBackend'

test.describe('实时事件与运营总览', () => {
  let backend: MockBackend

  test.beforeEach(async ({ page }) => {
    backend = new MockBackend()
    backend.currentUser = adminUser
    backend.install(page)
  })

  test('快照渲染坐席/排队/通话/监听，增量更新且忽略过期 revision', async ({ page }) => {
    await page.goto('/console/monitor/realtime')
    await expect(page.getByRole('heading', { name: '运营总览' })).toBeVisible()
    await expect(page.getByText('实时已连接')).toBeVisible()

    await expect
      .poll(() => backend.wsSubscriptions.map((item) => item.id))
      .toEqual(
        expect.arrayContaining([
          'agents-live',
          'waiting-live',
          'call-events',
          'calls-live',
          'monitors-live',
        ]),
      )

    // 快照：1 个可用坐席、1 路等待、1 路活跃通话、1 个活跃监听。
    const onlineCard = page.locator('.kpi', { hasText: '坐席在线' })
    await expect(onlineCard.getByText('1 / 1')).toBeVisible()
    const availableCard = page.locator('.kpi', { hasText: '可用坐席' })
    await expect(availableCard.locator('.kpi__value')).toHaveText('1')
    const waitingCard = page.locator('.kpi', { hasText: '排队等待' })
    await expect(waitingCard.locator('.kpi__value')).toHaveText('1')
    const activeCallCard = page.locator('.kpi', { hasText: '活跃通话' })
    await expect(activeCallCard.locator('.kpi__value')).toHaveText('1')
    await expect(page.getByText('13800000001')).toBeVisible()
    await expect(page.getByText('排队等待（1）')).toBeVisible()

    // 坐席状态增量：变为暂停。
    backend.pushDelta('agent', [
      makeAgent({
        acd_state: 'paused',
        pause_reason: 'break',
        assignment: undefined,
        revision: 2,
      }),
    ])
    await expect(availableCard.locator('.kpi__value')).toHaveText('0')
    await expect(availableCard.getByText('暂停 1')).toBeVisible()

    // 有 assignment 的坐席保持 acd_state=available，但不算可接单/可用。
    backend.pushDelta('agent', [
      makeAgent({
        acd_state: 'available',
        assignment: {
          queue_name: 'sales',
          call_id: 'call-1',
          offered_at: '2026-12-21T09:59:50Z',
          answered_at: '2026-12-21T09:59:55Z',
        },
        revision: 3,
      }),
    ])
    await expect(availableCard.locator('.kpi__value')).toHaveText('0')
    await expect(availableCard.getByText('占用 1')).toBeVisible()

    // 排队增量：新增一路等待，计数变 2。
    backend.pushDelta('waiting', [makeWaitingCall({ call_id: 'call-waiting-2', caller: '13800000002' })])
    await expect(page.getByText('13800000002')).toBeVisible()
    await expect(page.getByText('排队等待（2）')).toBeVisible()

    // 过期 revision 的增量（revision=1 <= 已应用 revision）必须被忽略。
    backend.pushDelta('waiting', [], ['call-waiting-2'], 1)
    await page.waitForTimeout(300)
    await expect(page.getByText('13800000002')).toBeVisible()
    await expect(page.getByText('排队等待（2）')).toBeVisible()

    // 实时 call.* 事件流。
    backend.pushEvent('call.assigned', {
      call_id: 'call-1',
      node: 'fs1',
      queue_name: 'sales',
      device_number: '1002',
      caller: '13800000001',
      callee: '1002',
      direction: 'inbound',
    })
    await expect(page.getByText('分配坐席')).toBeVisible()
    await expect(page.getByText('sales → 分机 1002')).toBeVisible()
  })

  test('断线后提示重连，恢复后重新订阅并应用新快照', async ({ page }) => {
    await page.goto('/console/monitor/realtime')
    await expect(page.getByText('实时已连接')).toBeVisible()
    await expect
      .poll(() => backend.wsSubscriptions.length)
      .toBeGreaterThanOrEqual(5)
    const connectionsBefore = backend.wsConnectCount
    const ticketsBefore = backend.wsTicketCount

    backend.agents = [
      makeAgent(),
      makeAgent({
        user_id: 4,
        username: 'agent2',
        display_name: '客服小李',
        acd_state: 'paused',
        pause_reason: 'meeting',
        revision: 2,
      }),
    ]
    await backend.dropConnections()
    await expect(page.getByText('实时连接已断开，正在自动重连；当前页面数据可能不是最新。')).toBeVisible()

    await expect(page.getByText('实时已连接')).toBeVisible({ timeout: 10_000 })
    expect(backend.wsConnectCount).toBeGreaterThan(connectionsBefore)
    expect(backend.wsTicketCount).toBeGreaterThan(ticketsBefore)
    await expect
      .poll(() => backend.wsSubscriptions.filter((item) => item.id === 'agents-live').length)
      .toBeGreaterThanOrEqual(2)

    const availableCard = page.locator('.kpi', { hasText: '可用坐席' })
    await expect(availableCard.getByText('暂停 1')).toBeVisible()
    const onlineCard = page.locator('.kpi', { hasText: '坐席在线' })
    await expect(onlineCard.getByText('2 / 2')).toBeVisible()
  })

  test('WS 断线且重连受阻时运营页面回退 REST 轮询', async ({ page }) => {
    await page.goto('/console/monitor/agent')
    await expect(page.getByText('实时已连接')).toBeVisible()
    await expect(page.getByText('客服小王')).toBeVisible()

    backend.intercept = (req) => {
      if (req.method === 'POST' && req.path === '/events/tickets') {
        return { status: 503, body: { code: 'UNAVAILABLE', message: 'events unavailable' } }
      }
      return undefined
    }
    backend.agents = [
      makeAgent(),
      makeAgent({
        user_id: 4,
        username: 'agent2',
        display_name: '客服小李',
        acd_state: 'paused',
        pause_reason: 'meeting',
        revision: 2,
      }),
    ]
    backend.waiting = [
      makeWaitingCall(),
      makeWaitingCall({ call_id: 'call-waiting-2', caller: '13800000002' }),
    ]
    await backend.dropConnections()
    await expect(
      page.getByText('实时连接已断开，正在自动重连；当前页面数据可能不是最新。'),
    ).toBeVisible()
    await expect(page.getByText('客服小李')).toBeVisible({ timeout: 7_000 })

    await page.getByRole('menuitem', { name: '排队等待' }).click()
    await expect(page.getByRole('heading', { name: '排队等待' })).toBeVisible()
    await expect(page.getByText('13800000002')).toBeVisible()
    expect(backend.hasRequest('GET', '/queues/waiting')).toBe(true)
  })

  test('监控大屏在 WS 断线后回退 REST 并修正可接单口径', async ({ page }) => {
    backend.agents = [
      makeAgent(),
      makeAgent({
        user_id: 4,
        username: 'agent2',
        display_name: '客服小李',
        acd_state: 'available',
        assignment: {
          queue_name: 'sales',
          call_id: 'call-1',
          offered_at: '2026-12-21T09:59:50Z',
        },
        revision: 2,
      }),
    ]
    await page.goto('/console/monitor/wallboard')
    await expect(page.getByRole('heading', { name: '监控大屏' })).toBeVisible()
    await expect(page.getByText('客服小王')).toBeVisible()
    const readyHero = page.locator('.wb-hero', { hasText: '可用坐席' })
    await expect(readyHero.locator('.wb-hero__value')).toHaveText('1')
    const busyKpi = page.locator('.wb-kpi', { hasText: '坐席构成' })
    await expect(busyKpi).toContainText('占用 1')

    backend.intercept = (req) => {
      if (req.method === 'POST' && req.path === '/events/tickets') {
        return { status: 503, body: { code: 'UNAVAILABLE', message: 'events unavailable' } }
      }
      return undefined
    }
    backend.agents = [
      makeAgent(),
      makeAgent({
        user_id: 5,
        username: 'agent3',
        display_name: '客服小张',
        acd_state: 'paused',
        pause_reason: 'break',
        revision: 3,
      }),
    ]
    await backend.dropConnections()
    await expect(page.getByText('客服小张')).toBeVisible({ timeout: 7_000 })
    await expect(busyKpi).toContainText('占用 0')
  })

  test('通话列表使用 WS 活跃通话快照，监听页展示会话', async ({ page }) => {
    await page.goto('/console/monitor/call')
    await expect(page.getByRole('heading', { name: '实时通话' })).toBeVisible()
    await expect(page.getByText('13800000001')).toBeVisible()

    await page.getByRole('menuitem', { name: '坐席状态' }).click()
    await expect(page).toHaveURL(/\/console\/monitor\/agent$/)
    await expect(page.getByRole('heading', { name: '坐席状态' })).toBeVisible()
    await expect(page.getByRole('heading', { name: '通话监听' })).toBeVisible()
    await expect(page.getByText('1002').first()).toBeVisible()
  })
})
