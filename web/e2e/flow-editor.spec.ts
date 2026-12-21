import { expect, test } from '@playwright/test'

import { MockBackend, adminUser } from './support/mockBackend'

const flowKinds = [
  {
    name: 'playback',
    ends_run: false,
    takes_input: false,
    outcomes: [
      { value: '@success', failure: false },
      { value: '@error', failure: true },
    ],
    fields: [{ name: 'sound', type: 'string', required: true, template: true }],
  },
  { name: 'hangup', ends_run: true, takes_input: false, outcomes: [], fields: [] },
]

const limits = {
  max_nodes: 500,
  max_exports: 30,
  node_id_pattern: '^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$',
  call_attributes: ['call.id'],
}

const flowVersion = {
  domain: 'ssa.dialme.cn',
  flow_id: 'support',
  name: 'support ivr',
  version: 1,
  active: true,
  definition: {
    id: 'support',
    domain: 'ssa.dialme.cn',
    name: 'support ivr',
    version: 1,
    start: 'welcome',
    nodes: [
      {
        id: 'welcome',
        title: '欢迎音',
        runnable: 'playback',
        arguments: { sound: 'spec/busy.wav' },
        transitions: [{ result: '@success', next: 'bye' }],
      },
      { id: 'bye', title: '挂断', runnable: 'hangup' },
    ],
    layout: { nodes: { welcome: { x: 80, y: 80 }, bye: { x: 420, y: 80 } } },
  },
  created_at: '2026-12-21T09:00:00Z',
}

test.describe('流程可视化编辑', () => {
  let backend: MockBackend

  test.beforeEach(() => {
    backend = new MockBackend()
    backend.currentUser = adminUser
    backend.flowKinds = flowKinds
    backend.flowLimits = limits
    backend.flowVersions.support = { active: 1, versions: [flowVersion] }
    backend.flows = [
      {
        flow_id: 'support',
        name: 'support ivr',
        latest_version: 1,
        active_version: 1,
        updated_at: '2026-12-21T09:00:00Z',
      },
    ]
  })

  test('流程列表进入画布，展示节点并支持 JSON 切换', async ({ page }) => {
    backend.install(page)
    await page.goto('/console/config/flows')
    await expect(page.getByRole('heading', { name: '流程管理' })).toBeVisible()
    await expect(page.getByText('support ivr')).toBeVisible()

    await page.getByRole('button', { name: '画布编辑' }).click()
    await expect(page).toHaveURL(/\/console\/config\/flows\/support$/)
    await expect(page.getByRole('heading', { name: '流程编辑：support' })).toBeVisible()
    await expect(page.getByText('当前发布版本')).toBeVisible()
    await expect(page.getByText('2 / 500 个节点')).toBeVisible()
    await expect(page.locator('.flow-node', { hasText: '欢迎音' })).toBeVisible()
    await expect(page.locator('.flow-node', { hasText: '挂断' })).toBeVisible()
    await expect(page.getByRole('button', { name: '保存为新版本' })).toBeVisible()

    await page.getByText('JSON', { exact: true }).click()
    await expect(page.getByText('编辑 JSON 后可点击「应用到画布」')).toBeVisible()
    await expect(page.locator('.cm-editor')).toBeVisible()
  })

  test('版本管理对非 active 版本只展示一个动作，刷新前确认未保存修改', async ({ page }) => {
    const v2 = {
      ...flowVersion,
      version: 2,
      active: true,
      definition: { ...flowVersion.definition, version: 2 },
    }
    const v1 = { ...flowVersion, version: 1, active: false }
    backend.flowVersions.support = { active: 2, versions: [v1, v2] }
    backend.install(page)
    await page.goto('/console/config/flows/support')
    await expect(page.getByText('2 / 500 个节点')).toBeVisible()

    await page.getByRole('button', { name: '整理布局' }).click()
    await expect(page.getByText('有未保存修改')).toBeVisible()

    await page.getByRole('button', { name: '刷新' }).click()
    const confirm = page.locator('.el-message-box', { hasText: '刷新流程' })
    await expect(confirm).toBeVisible()
    await confirm.getByRole('button', { name: '取消' }).click()
    await expect(page.getByText('有未保存修改')).toBeVisible()

    await page.getByRole('button', { name: '版本管理' }).click()
    const dialog = page.locator('.el-dialog', { hasText: '版本管理' })
    await expect(dialog).toBeVisible()
    const oldRow = dialog.locator('.el-table__row', { hasText: 'v1' })
    await expect(oldRow.getByRole('button', { name: '回滚到此版本' })).toBeVisible()
    await expect(oldRow.getByRole('button', { name: '发布' })).toHaveCount(0)
  })

  test('校验失败在面板展示错误并定位到对应节点', async ({ page }) => {
    backend.intercept = (req) => {
      if (req.method === 'POST' && req.path === '/flows/support/validate') {
        return {
          status: 200,
          body: {
            flow_id: 'support',
            valid: false,
            errors: [
              {
                node_id: 'welcome',
                code: 'NO_ERROR_EDGE',
                message: '节点可能失败但没有 @error 出边，流程也没有 fallback',
              },
            ],
            warnings: [],
          },
        }
      }
      return undefined
    }
    backend.install(page)
    await page.goto('/console/config/flows/support')
    await expect(page.getByText('2 / 500 个节点')).toBeVisible()

    await page.getByRole('button', { name: '校验', exact: true }).first().click()
    await expect(page.getByText('校验未通过：1 个错误')).toBeVisible()
    await expect(
      page.locator('.validation-panel').getByText('1 个错误', { exact: true }),
    ).toBeVisible()
    await expect(
      page.getByText('节点可能失败但没有 @error 出边，流程也没有 fallback'),
    ).toBeVisible()
    await expect(page.getByText('节点 welcome')).toBeVisible()
    await expect(page.locator('.flow-node', { hasText: '欢迎音' }).locator('.badge-error')).toBeVisible()

    const request = backend.lastRequest('POST', '/flows/support/validate')
    expect(request?.body).toMatchObject({
      start: 'welcome',
      nodes: expect.arrayContaining([
        expect.objectContaining({ id: 'welcome', runnable: 'playback' }),
        expect.objectContaining({ id: 'bye', runnable: 'hangup' }),
      ]),
    })
  })
})
