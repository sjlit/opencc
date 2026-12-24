import { expect, test } from '@playwright/test'

import { MockBackend, adminUser } from './support/mockBackend'

test.describe('页签保活与溢出', () => {
  let backend: MockBackend

  test.beforeEach(async ({ page }) => {
    backend = new MockBackend()
    backend.currentUser = adminUser
    backend.install(page)
  })

  test('保活页切走再切回保留筛选，刷新与关闭后重新打开回到初始状态', async ({ page }) => {
    await page.goto('/console/record/cdr')
    await expect(page.getByRole('heading', { name: '通话记录' })).toBeVisible()
    const callerInput = page.getByPlaceholder('主叫号码')
    await callerInput.fill('1380000')

    // 切到固定页签再切回：筛选条件应保留（KeepAlive）。
    await page.locator('.tabs-bar .tab-item', { hasText: '运营总览' }).click()
    await expect(page).toHaveURL(/\/console\/monitor\/realtime$/)
    await page.locator('.tabs-bar .tab-item', { hasText: '通话记录' }).click()
    await expect(page).toHaveURL(/\/console\/record\/cdr$/)
    await expect(callerInput).toHaveValue('1380000')

    // 右键刷新：缓存被修剪重挂载，筛选条件清空。
    await page.locator('.tabs-bar .tab-item', { hasText: '通话记录' }).click({ button: 'right' })
    await page.locator('.el-dropdown-menu__item:visible', { hasText: '刷新' }).click()
    await expect(callerInput).toHaveValue('')

    // 关闭页签后从菜单重新打开：同样是全新状态，不应恢复旧筛选。
    await callerInput.fill('1391111')
    await page.locator('.tabs-bar .tab-item', { hasText: '通话记录' }).locator('.tab-close').click()
    await expect(page).toHaveURL(/\/console\/monitor\/realtime$/)

    const menuItem = page.locator('.layout-menu .el-menu-item', { hasText: '通话记录' })
    if (!(await menuItem.isVisible())) {
      await page.locator('.el-sub-menu__title', { hasText: '历史记录' }).click()
    }
    await menuItem.click()
    await expect(page).toHaveURL(/\/console\/record\/cdr$/)
    await expect(page.getByPlaceholder('主叫号码')).toHaveValue('')
  })

  test('页签过多溢出时出现左右箭头且激活页签自动滚入可见', async ({ page }) => {
    await page.setViewportSize({ width: 560, height: 720 })
    const paths = [
      '/console/monitor/realtime',
      '/console/monitor/agent',
      '/console/monitor/queue',
      '/console/monitor/call',
      '/console/organize/department',
      '/console/record/cdr',
      '/console/record/queue-attempt',
      '/console/record/flow-run',
      '/console/report/operation',
      '/console/system/status',
      '/console/system/audit-log',
      '/console/organize/user',
      '/console/setting/trunk',
    ]
    for (const path of paths) {
      await page.goto(path, { waitUntil: 'domcontentloaded' })
      await page.locator('.tabs-bar .tab-item.is-active').waitFor()
    }
    await expect(page.getByLabel('向右滚动页签')).toBeVisible()

    // 最后一个（当前激活）页签已由自动滚动带入可视区。
    await expect
      .poll(async () => {
        const bar = await page.locator('.tabs-bar').boundingBox()
        const active = await page.locator('.tabs-bar .tab-item.is-active').boundingBox()
        if (!bar || !active) return false
        return active.x >= bar.x && active.x + active.width <= bar.x + bar.width
      })
      .toBe(true)

    // 收缩到下限后页签不应互相重叠（按钮矩形按 x 排序两两不交叠）。
    await expect
      .poll(async () => {
        const boxes = await page.locator('.tabs-bar .tab-item').evaluateAll((els) =>
          els.map((el) => {
            const rect = el.getBoundingClientRect()
            return { x: rect.x, right: rect.right }
          }),
        )
        const sorted = [...boxes].sort((a, b) => a.x - b.x)
        return sorted.every((box, i) => i === 0 || box.x >= sorted[i - 1].right - 1)
      })
      .toBe(true)

    // 已在最右端（右箭头禁用）；点左箭头滚回后右箭头变为可用。
    await expect(page.getByLabel('向右滚动页签')).toBeDisabled()
    await page.getByLabel('向左滚动页签').click()
    await expect(page.getByLabel('向右滚动页签')).toBeEnabled()
  })

  test('内容区滚动位置切页签保留，刷新与关闭重开后归零', async ({ page }) => {
    const base = {
      node: 'fs1',
      domain: 'test.local',
      direction: 'inbound',
      caller: '13800000000',
      callee: '9999',
      state: 'ended',
      end_reason: 'normal_clearing',
      started_at: '2026-12-21T09:00:00Z',
      answered_at: '2026-12-21T09:00:02Z',
      hangup_at: '2026-12-21T09:01:00Z',
      bill_seconds: 58,
      agent_talk_seconds: 40,
      queue_wait_seconds: 10,
      transfer_count: 0,
      last_agent_device_number: '1002',
      last_queue_name: 'sales',
    }
    backend.cdrCalls = Array.from({ length: 30 }, (_, i) => ({
      ...base,
      call_id: `cdr-scroll-${i}`,
      caller: `138000000${String(i).padStart(2, '0')}`,
    }))

    const content = page.locator('.layout-content')
    const scrollTop = () => content.evaluate((el) => el.scrollTop)
    const scrollTo600 = async () => {
      await content.evaluate((el) => {
        el.scrollTop = 600
        el.dispatchEvent(new Event('scroll'))
      })
      await expect.poll(scrollTop).toBe(600)
      await page.waitForTimeout(100)
    }

    await page.goto('/console/record/cdr')
    await expect(page.getByRole('heading', { name: '通话记录' })).toBeVisible()
    await scrollTo600()

    // 切走再切回：滚动位置恢复到 600。
    await page.locator('.tabs-bar .tab-item', { hasText: '运营总览' }).click()
    await expect(page).toHaveURL(/\/console\/monitor\/realtime$/)
    await page.locator('.tabs-bar .tab-item', { hasText: '通话记录' }).click()
    await expect(page).toHaveURL(/\/console\/record\/cdr$/)
    await expect.poll(scrollTop).toBe(600)

    // 右键刷新（当前页）：回到顶部。
    await page.locator('.tabs-bar .tab-item', { hasText: '通话记录' }).click({ button: 'right' })
    await page.locator('.el-dropdown-menu__item:visible', { hasText: '刷新' }).click()
    await expect.poll(scrollTop).toBe(0)

    // 关闭页签再从菜单重开：同样回到顶部，不带上次的深度。
    await scrollTo600()
    await page.locator('.tabs-bar .tab-item', { hasText: '通话记录' }).locator('.tab-close').click()
    await expect(page).toHaveURL(/\/console\/monitor\/realtime$/)
    const menuItem = page.locator('.layout-menu .el-menu-item', { hasText: '通话记录' })
    if (!(await menuItem.isVisible())) {
      await page.locator('.el-sub-menu__title', { hasText: '历史记录' }).click()
    }
    await menuItem.click()
    await expect(page).toHaveURL(/\/console\/record\/cdr$/)
    await expect.poll(scrollTop).toBe(0)
  })
})
