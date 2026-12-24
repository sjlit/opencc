import { expect, test } from '@playwright/test'

// Opt-in browser smoke against a real running opencc instance. It only reads
// pages/APIs and never creates or mutates call-center configuration.
const enabled = process.env.OPENCC_E2E_REAL === '1'
const username = process.env.OPENCC_E2E_USERNAME || 'admin'
const password = process.env.OPENCC_E2E_PASSWORD || 'admin12345'
const consoleBase = (process.env.PLAYWRIGHT_BASE_URL || '').replace(/\/$/, '')

test.describe('真实环境浏览器冒烟', () => {
  test.skip(!enabled, 'set OPENCC_E2E_REAL=1 to run the real-stack smoke')

  test('登录后运营/记录/报表/系统页面可访问且实时通道连接成功', async ({ page }) => {
    await page.goto(`${consoleBase}/console/login`)
    await page.getByPlaceholder('请输入用户名').fill(username)
    await page.getByPlaceholder('请输入密码').fill(password)
    await page.getByRole('button', { name: '登录' }).click()

    await expect(page).toHaveURL(/\/console\/monitor\/realtime$/, { timeout: 15_000 })
    await expect(page.getByRole('heading', { name: '运营总览' })).toBeVisible()
    await expect(page.getByText('实时已连接')).toBeVisible({ timeout: 15_000 })
    await expect(page.getByText('队列健康')).toBeVisible()
    await expect(page.getByText('实时连接已断开')).toHaveCount(0)

    await page.getByRole('menuitem', { name: '历史记录' }).click()
    await page.getByRole('menuitem', { name: '通话记录' }).click()
    await expect(page).toHaveURL(/\/console\/record\/cdr$/)
    await expect(page.getByRole('heading', { name: '通话记录' })).toBeVisible()

    await page.getByRole('menuitem', { name: '运营报表' }).click()
    await expect(page).toHaveURL(/\/console\/report\/operation$/)
    await expect(page.getByRole('heading', { name: '运营报表' })).toBeVisible()
    await expect(page.getByText(/报表仅统计已结束的整点小时/)).toBeVisible()
    await expect(page.getByRole('tab', { name: '队列报表' })).toBeVisible()
    await expect(page.getByText(/数据截至/)).toBeVisible()

    await page.getByRole('menuitem', { name: '系统管理' }).click()
    await page.getByRole('menuitem', { name: '系统状态' }).click()
    await expect(page).toHaveURL(/\/console\/system\/status$/)
    await expect(page.getByRole('heading', { name: '系统状态' })).toBeVisible()
    await expect(page.getByText('版本')).toBeVisible()

    const storage = await page.evaluate(() => ({
      local: Object.entries(localStorage),
      session: Object.entries(sessionStorage),
    }))
    expect(JSON.stringify(storage)).not.toMatch(/access_token|refresh_token|Bearer /)
  })
})
