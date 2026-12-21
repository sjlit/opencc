import { expect, test } from '@playwright/test'

import { MockBackend, adminUser } from './support/mockBackend'

test.describe('配置管理交互', () => {
  let backend: MockBackend

  test.beforeEach(async ({ page }) => {
    backend = new MockBackend()
    backend.currentUser = adminUser
    backend.install(page)
  })

  test('创建用户并提交完整字段', async ({ page }) => {
    await page.goto('/console/config/users')
    await expect(page.getByRole('heading', { name: '用户管理' })).toBeVisible()
    await expect(page.getByText('客服小王')).toBeVisible()

    await page.getByRole('button', { name: '新增用户' }).click()
    const dialog = page.locator('.el-dialog', { hasText: '新增用户' })
    await expect(dialog).toBeVisible()
    await dialog.getByPlaceholder('字母、数字、_.@+-，最长 64').fill('newagent')
    await dialog.locator('input[type="password"]').fill('newpass12345')
    await dialog
      .locator('.el-form-item')
      .filter({ hasText: '显示名' })
      .locator('input')
      .fill('新坐席')
    await dialog.getByRole('button', { name: '保存' }).click()

    await expect(page.getByText('用户已创建')).toBeVisible()
    await expect(dialog).toBeHidden()
    await expect(page.locator('.el-table__row', { hasText: 'newagent' })).toBeVisible()
    const request = backend.lastRequest('POST', '/users')
    expect(request?.body).toMatchObject({
      username: 'newagent',
      password: 'newpass12345',
      display_name: '新坐席',
      role: 'agent',
      enabled: true,
    })
  })

  test('编辑用户遇到版本冲突不自动重试，确认后加载最新数据', async ({ page }) => {
    let putCount = 0
    backend.intercept = (req) => {
      if (req.method === 'PUT' && req.path === '/users/3') {
        putCount += 1
        if (putCount === 1) {
          return {
            status: 409,
            body: { code: 'USER_REVISION_CONFLICT', message: 'revision conflict' },
          }
        }
      }
      return undefined
    }
    await page.goto('/console/config/users')
    await expect(page.getByText('客服小王')).toBeVisible()
    const row = page.locator('.el-table__row', { hasText: '客服小王' })
    await row.getByRole('button', { name: '编辑' }).click()
    const dialog = page.locator('.el-dialog', { hasText: '编辑用户' })
    await expect(dialog).toBeVisible()
    const displayInput = dialog
      .locator('.el-form-item')
      .filter({ hasText: '显示名' })
      .locator('input')
    await displayInput.fill('被覆盖的名字')

    const usersGetBefore = backend.requests.filter(
      (item) => item.method === 'GET' && item.path === '/users',
    ).length
    await dialog.getByRole('button', { name: '保存' }).click()
    const conflict = page.locator('.el-message-box', { hasText: '配置版本冲突' })
    await expect(conflict).toBeVisible()
    await conflict.getByRole('button', { name: '加载最新数据' }).click()

    await expect
      .poll(() => backend.requests.filter((item) => item.method === 'GET' && item.path === '/users').length)
      .toBeGreaterThan(usersGetBefore)
    await expect(displayInput).toHaveValue('客服小王')
    expect(putCount).toBe(1)
  })

  test('503 生效中提示且横幅轮询恢复后消失', async ({ page }) => {
    let pendingAt = 0
    backend.intercept = (req) => {
      if (req.method === 'PUT' && req.path === '/users/3') {
        pendingAt = Date.now()
        return {
          status: 503,
          body: {
            code: 'CONFIG_APPLIED_RELOAD_PENDING',
            message: 'config applied, reload pending',
            applied: true,
          },
        }
      }
      if (
        req.method === 'GET' &&
        req.path === '/system/config/status' &&
        pendingAt > 0 &&
        Date.now() - pendingAt < 1200
      ) {
        return {
          status: 200,
          body: { ...backend.configStatus, stale: true, consecutive_failures: 1, last_error: 'reload failed' },
        }
      }
      return undefined
    }
    await page.goto('/console/config/users')
    await expect(page.getByText('客服小王')).toBeVisible()
    const row = page.locator('.el-table__row', { hasText: '客服小王' })
    await row.getByRole('button', { name: '编辑' }).click()
    const dialog = page.locator('.el-dialog', { hasText: '编辑用户' })
    await dialog.getByRole('button', { name: '保存' }).click()

    await expect(page.getByText('配置已保存，正在生效；请勿重复提交。')).toBeVisible()
    await expect(
      page.getByText('配置已保存，配置快照或网关/队列正在后台重试生效；请勿重复提交相同修改。'),
    ).toBeVisible()
    await expect(
      page.getByText('配置已保存，配置快照或网关/队列正在后台重试生效；请勿重复提交相同修改。'),
    ).toBeHidden({ timeout: 8_000 })
    expect(
      backend.requests.filter((item) => item.method === 'PUT' && item.path === '/users/3').length,
    ).toBe(1)
  })
})
