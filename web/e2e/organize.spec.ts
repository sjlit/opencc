import { expect, test } from '@playwright/test'

import { MockBackend, adminUser } from './support/mockBackend'

test.describe('组织机构管理', () => {
  let backend: MockBackend

  test.beforeEach(async ({ page }) => {
    backend = new MockBackend()
    backend.currentUser = adminUser
    backend.install(page)
  })

  test('创建部门并展示在部门树中', async ({ page }) => {
    await page.goto('/console/organize/department')
    await expect(page.getByRole('heading', { name: '部门管理' })).toBeVisible()
    await page.getByRole('button', { name: '新增部门' }).click()
    const dialog = page.locator('.el-dialog', { hasText: '新增部门' })
    await expect(dialog).toBeVisible()
    await dialog.locator('.el-form-item').filter({ hasText: '名称' }).locator('input').fill('质检组')
    await dialog.getByRole('button', { name: '保存' }).click()
    await expect(page.getByText('部门已创建')).toBeVisible()
    await expect(page.locator('.el-table__row', { hasText: '质检组' })).toBeVisible()
    const request = backend.lastRequest('POST', '/departments')
    expect(request?.body).toMatchObject({ name: '质检组' })
  })

  test('创建自定义角色并一次勾选共享监听权限', async ({ page }) => {
    await page.goto('/console/organize/role')
    await expect(page.getByRole('heading', { name: '角色管理' })).toBeVisible()
    await page.getByRole('button', { name: '新增角色' }).click()
    const dialog = page.locator('.el-dialog', { hasText: '新增角色' })
    await expect(dialog).toBeVisible()
    await dialog.locator('.el-form-item').filter({ hasText: '标识' }).locator('input').fill('dispatcher')
    await dialog.locator('.el-form-item').filter({ hasText: '名称' }).locator('input').fill('调度员')
    const listenRow = dialog.locator('.permission-row', { hasText: '监听' }).first()
    await listenRow.locator('.el-checkbox').click()
    // 勾选共享监听后自动带上两个入口页面的查看权限。
    await expect(dialog.locator('.el-checkbox', { hasText: '坐席状态' })).toHaveClass(/is-checked/)
    await expect(dialog.locator('.el-checkbox', { hasText: '实时通话' })).toHaveClass(/is-checked/)
    await dialog.getByRole('button', { name: '保存' }).click()
    await expect(page.getByText('角色已创建')).toBeVisible()
    await expect(page.locator('.el-table__row', { hasText: '调度员' })).toBeVisible()
    const request = backend.lastRequest('POST', '/roles')
    expect(request?.body?.permissions).toEqual(
      expect.arrayContaining(['monitor.listen', 'monitor.agent.view', 'monitor.call.view']),
    )
  })
})
