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
    await page.goto('/console/realtime')
    await expect(page.getByRole('heading', { name: '实时总览' })).toBeVisible()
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
    const onlineCard = page.locator('.el-card', { hasText: '坐席在线' })
    await expect(onlineCard.getByText('1 / 1')).toBeVisible()
    const availableCard = page.locator('.el-card', { hasText: '可用坐席' })
    await expect(availableCard.locator('.stat-value')).toHaveText('1')
    const waitingCard = page.locator('.el-card', { hasText: '排队等待' })
    await expect(waitingCard.locator('.stat-value')).toHaveText('1')
    const activeCallCard = page.locator('.el-card', { hasText: '活跃通话' })
    await expect(activeCallCard.locator('.stat-value')).toHaveText('1')
    await expect(page.getByText('13800000001')).toBeVisible()
    await expect(page.getByText('共 1 路等待')).toBeVisible()

    // 坐席状态增量：变为暂停。
    backend.pushDelta('agent', [
      makeAgent({
        acd_state: 'paused',
        pause_reason: 'break',
        assignment: undefined,
        revision: 2,
      }),
    ])
    await expect(availableCard.locator('.stat-value')).toHaveText('0')
    await expect(availableCard.getByText('暂停 1')).toBeVisible()

    // 排队增量：新增一路等待，计数变 2。
    backend.pushDelta('waiting', [makeWaitingCall({ call_id: 'call-waiting-2', caller: '13800000002' })])
    await expect(page.getByText('13800000002')).toBeVisible()
    await expect(page.getByText('共 2 路等待')).toBeVisible()

    // 过期 revision 的增量（revision=1 <= 已应用 revision）必须被忽略。
    backend.pushDelta('waiting', [], ['call-waiting-2'], 1)
    await page.waitForTimeout(300)
    await expect(page.getByText('13800000002')).toBeVisible()
    await expect(page.getByText('共 2 路等待')).toBeVisible()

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
    await page.goto('/console/realtime')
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

    const availableCard = page.locator('.el-card', { hasText: '可用坐席' })
    await expect(availableCard.getByText('暂停 1')).toBeVisible()
    const onlineCard = page.locator('.el-card', { hasText: '坐席在线' })
    await expect(onlineCard.getByText('2 / 2')).toBeVisible()
  })

  test('通话列表使用 WS 活跃通话快照，监听页展示会话', async ({ page }) => {
    await page.goto('/console/calls')
    await expect(page.getByRole('heading', { name: '通话' })).toBeVisible()
    await expect(page.getByText('13800000001')).toBeVisible()

    await page.getByRole('menuitem', { name: '监听会话' }).click()
    await expect(page).toHaveURL(/\/console\/monitors$/)
    await expect(page.getByRole('heading', { name: '监听会话' })).toBeVisible()
    await expect(page.getByText('1002').first()).toBeVisible()
  })
})
