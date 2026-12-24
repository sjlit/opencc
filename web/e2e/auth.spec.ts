import { expect, test } from '@playwright/test'

import { MockBackend, adminUser } from './support/mockBackend'

test.describe('认证与会话', () => {
  let backend: MockBackend

  test.beforeEach(() => {
    backend = new MockBackend()
  })

  test('未登录访问受保护页面会跳转登录并保留 redirect', async ({ page }) => {
    backend.install(page)
    await page.goto('/console/monitor/realtime')
    await expect(page).toHaveURL(/\/console\/login\?redirect=\/monitor\/realtime/)
    await expect(page.getByText('opencc 控制台')).toBeVisible()
  })

  test('未登录打开登录页不触发静默 refresh', async ({ page }) => {
    backend.install(page)
    await page.goto('/console/login')
    await expect(page.getByText('opencc 控制台')).toBeVisible()
    await page.waitForTimeout(200)
    expect(backend.hasRequest('POST', '/auth/console/refresh')).toBe(false)
  })

  test('登录失败显示错误文案，429 显示限流提示', async ({ page }) => {
    backend.install(page)
    backend.loginError = {
      status: 401,
      body: { code: 'INVALID_CREDENTIALS', message: 'invalid credentials' },
    }
    await page.goto('/console/login')
    await page.getByPlaceholder('请输入用户名').fill('admin')
    await page.getByPlaceholder('请输入密码').fill('wrong-password')
    await page.getByRole('button', { name: '登录' }).click()
    await expect(page.getByText('用户名或密码错误')).toBeVisible()

    backend.loginError = {
      status: 429,
      body: { code: 'RATE_LIMITED', message: 'too many' },
    }
    await page.getByPlaceholder('请输入密码').fill('admin12345')
    await page.getByRole('button', { name: '登录' }).click()
    await expect(page.getByText('登录尝试过于频繁，请稍后再试')).toBeVisible()
  })

  test('管理员登录、刷新恢复会话、登出', async ({ page }) => {
    backend.install(page)
    await backend.login(page, 'admin', 'admin12345')

    await expect(page).toHaveURL(/\/console\/monitor\/realtime$/)
    await expect(page.getByRole('heading', { name: '运营总览' })).toBeVisible()
    await expect(page.getByText('实时已连接')).toBeVisible()
    await page.getByRole('menuitem', { name: '组织机构' }).click()
    await expect(page.getByRole('menuitem', { name: '用户管理' })).toBeVisible()

    const storage = await page.evaluate(() => ({
      local: Object.entries(localStorage),
      session: Object.entries(sessionStorage),
    }))
    expect(JSON.stringify(storage)).not.toContain('test-access')

    const refreshBefore = backend.requests.filter(
      (item) => item.path === '/auth/console/refresh',
    ).length
    await page.reload()
    await expect(page.getByRole('heading', { name: '运营总览' })).toBeVisible()
    expect(
      backend.requests.filter((item) => item.path === '/auth/console/refresh').length,
    ).toBeGreaterThan(refreshBefore)

    await page.locator('.user-trigger').click()
    await page.locator('.el-dropdown-menu__item').filter({ hasText: '退出登录' }).click()
    await page.getByRole('button', { name: '退出', exact: true }).click()
    await expect(page).toHaveURL(/\/console\/login(\?.*)?$/)
    expect(backend.currentUser).toBeNull()
    expect(backend.hasRequest('POST', '/auth/console/logout')).toBe(true)
  })

  test('侧栏分组可展开收起，整体侧栏可折叠', async ({ page }) => {
    backend.install(page)
    await backend.login(page, 'admin', 'admin12345')
    await expect(page).toHaveURL(/\/console\/monitor\/realtime$/)

    const routing = page.getByRole('menuitem', { name: '路由与流程' })
    const routingTitle = page.getByText('路由与流程', { exact: true })
    await expect(routing).toHaveAttribute('aria-expanded', 'false')
    await routingTitle.click()
    await expect(routing).toHaveAttribute('aria-expanded', 'true')
    await expect(page.getByRole('menuitem', { name: '呼叫流程' })).toBeVisible()
    await routingTitle.click()
    await expect(routing).toHaveAttribute('aria-expanded', 'false')
    await expect(page.getByRole('menuitem', { name: '呼叫流程' })).toBeHidden()

    await expect(page.locator('.layout-aside')).toHaveCSS('width', '232px')
    await page.getByRole('button', { name: '收起菜单' }).click()
    await expect(page.locator('.layout-aside')).toHaveCSS('width', '64px')
    await page.getByRole('button', { name: '展开菜单' }).click()
    await expect(page.locator('.layout-aside')).toHaveCSS('width', '232px')
    await expect(page.getByRole('menuitem', { name: '运营总览' })).toBeVisible()
  })

  test('主题切换在浅色、深色间生效且刷新后保持', async ({ page }) => {
    backend.install(page)
    await backend.login(page, 'admin', 'admin12345')
    await expect(page).toHaveURL(/\/console\/monitor\/realtime$/)

    await page.getByRole('button', { name: '切换主题' }).click()
    await page.locator('.el-dropdown-menu__item').filter({ hasText: '深色' }).click()
    await expect(page.locator('html')).toHaveClass(/dark/)
    await expect(page.evaluate(() => localStorage.getItem('opencc:theme'))).resolves.toBe('dark')

    await page.reload()
    await expect(page.getByRole('heading', { name: '运营总览' })).toBeVisible()
    await expect(page.locator('html')).toHaveClass(/dark/)

    await page.getByRole('button', { name: '切换主题' }).click()
    await page.locator('.el-dropdown-menu__item').filter({ hasText: '浅色' }).click()
    await expect(page.locator('html')).not.toHaveClass(/dark/)
  })

  test('刷新失败时回到登录页，重新登录后回到原目标页', async ({ page }) => {
    backend.install(page)
    backend.refreshFails = true
    await page.goto('/console/monitor/realtime')
    await expect(page).toHaveURL(/\/console\/login\?redirect=\/monitor\/realtime/)

    backend.refreshFails = false
    await page.getByPlaceholder('请输入用户名').fill('admin')
    await page.getByPlaceholder('请输入密码').fill('admin12345')
    await page.getByRole('button', { name: '登录' }).click()
    await expect(page).toHaveURL(/\/console\/monitor\/realtime$/)
    await expect(page.getByRole('heading', { name: '运营总览' })).toBeVisible()
  })

  test.describe('角色权限', () => {
    test.use({ storageState: { cookies: [], origins: [] } })

    test('主管没有配置中心与审计菜单，直接访问配置页进入 403', async ({ page }) => {
      backend.install(page)
      await backend.login(page, 'supervisor', 'supervisor12345')
      await expect(page).toHaveURL(/\/console\/monitor\/realtime$/)
      await page.getByRole('menuitem', { name: '历史记录' }).click()
      await expect(page.getByRole('menuitem', { name: '通话记录' })).toBeVisible()
      await expect(page.getByRole('menuitem', { name: '组织机构' })).toHaveCount(0)
      await expect(page.getByRole('menuitem', { name: '审计日志' })).toHaveCount(0)

      await page.goto('/console/organize/user')
      await expect(page).toHaveURL(/\/console\/403$/)
      await expect(page.getByText('当前账号没有访问该页面的权限')).toBeVisible()
      expect(backend.hasRequest('GET', '/users')).toBe(false)
    })

    test('坐席进入系统状态页，不启动实时通道且不能访问运营页', async ({ page }) => {
      backend.install(page)
      await backend.login(page, 'agent1', 'agent12345')
      await expect(page).toHaveURL(/\/console\/system\/status$/)
      await expect(page.getByRole('heading', { name: '系统状态' })).toBeVisible()
      await expect(page.getByRole('menuitem', { name: '运营总览' })).toHaveCount(0)
      await expect(page.getByRole('menuitem', { name: '用户管理' })).toHaveCount(0)
      expect(backend.wsConnectCount).toBe(0)
      expect(backend.hasRequest('GET', '/system/status')).toBe(false)
      expect(backend.hasRequest('GET', '/version')).toBe(true)

      await page.goto('/console/monitor/realtime')
      await expect(page).toHaveURL(/\/console\/403$/)
    })
  })

  test('管理员修改密码调用密码接口并提示成功', async ({ page }) => {
    backend.install(page)
    backend.currentUser = adminUser
    await page.goto('/console/monitor/realtime')
    await expect(page.getByRole('heading', { name: '运营总览' })).toBeVisible()

    await page.locator('.user-trigger').click()
    await page.locator('.el-dropdown-menu__item').filter({ hasText: '修改密码' }).click()
    const dialog = page.getByRole('dialog', { name: '修改密码' })
    await expect(dialog).toBeVisible()
    const inputs = dialog.locator('input[type="password"]')
    await inputs.nth(0).fill('old-password')
    await inputs.nth(1).fill('new-password-123')
    await inputs.nth(2).fill('new-password-123')
    await dialog.getByRole('button', { name: '确认修改' }).click()
    await expect(page.getByText('密码已修改，其他会话已失效')).toBeVisible()
    const request = backend.lastRequest('POST', '/auth/password')
    expect(request?.body).toEqual({
      old_password: 'old-password',
      new_password: 'new-password-123',
    })
  })
})
