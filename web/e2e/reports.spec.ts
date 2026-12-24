import { readFileSync } from 'node:fs'

import { expect, test } from '@playwright/test'

import { MockBackend, adminUser } from './support/mockBackend'

function callsReport(dataUntil = '2026-12-21T11:00:00Z') {
  return {
    from: '2026-12-21T00:00:00Z',
    to: dataUntil,
    data_until: dataUntil,
    truncated: true,
    interval: 'hour',
    timezone: 'Asia/Shanghai',
    summary: {
      total: 10,
      answered: 8,
      unanswered: 2,
      system_answered: 9,
      total_bill_seconds: 1200,
      total_agent_talk_seconds: 900,
      answered_bill_seconds: 1000,
      answered_agent_talk_seconds: 800,
      avg_bill_seconds: 125,
      avg_agent_talk_seconds: 100,
    },
    series: [
      {
        bucket: '2026-12-21T10:00:00Z',
        total: 10,
        answered: 8,
        unanswered: 2,
        system_answered: 9,
        total_bill_seconds: 1200,
        total_agent_talk_seconds: 900,
        answered_bill_seconds: 1000,
        answered_agent_talk_seconds: 800,
        avg_bill_seconds: 125,
        avg_agent_talk_seconds: 100,
      },
    ],
  }
}

function queuesReport(dataUntil = '2026-12-21T10:00:00Z') {
  const stats = {
    offered: 12,
    finished: 12,
    unfinished: 0,
    answered: 9,
    abandoned: 1,
    timeout: 1,
    overflow: 1,
    unavailable: 0,
    canceled: 0,
    node_restart: 0,
    interrupted: 0,
    other: 0,
    answered_within_target: 8,
    service_level_pct: 88.89,
    answer_rate_pct: 75,
    abandonment_rate_pct: 8.33,
    avg_wait_seconds: 12,
    avg_answered_wait_seconds: 8,
    max_wait_seconds: 60,
    by_result: { answered: 9, abandoned: 1, timeout: 1, overflow: 1 },
  }
  return {
    from: '2026-12-21T00:00:00Z',
    to: dataUntil,
    data_until: dataUntil,
    truncated: true,
    interval: 'hour',
    timezone: 'Asia/Shanghai',
    summary: stats,
    queues: [{ queue_name: 'sales', ...stats }],
    series: [{ bucket: '2026-12-21T10:00:00Z', ...stats }],
  }
}

function agentsReport(dataUntil = '2026-12-21T09:00:00Z') {
  const row = {
    user_id: 3,
    username: 'agent1',
    display_name: '客服小王',
    logged_in_seconds: 3600,
    idle_seconds: 1200,
    unavailable_seconds: 0,
    paused_seconds: 600,
    ringing_seconds: 100,
    talking_seconds: 800,
    wrap_up_seconds: 300,
    pause_reasons: { break: 600 },
    occupancy_pct: 50,
    offered: 5,
    answered: 4,
    missed: 1,
    answered_calls: 4,
    talk_seconds: 800,
  }
  return {
    from: '2026-12-21T00:00:00Z',
    to: dataUntil,
    data_until: dataUntil,
    truncated: true,
    timezone: 'Asia/Shanghai',
    agents: [row],
    summary: row,
  }
}

test.describe('运营报表', () => {
  let backend: MockBackend

  test.beforeEach(async ({ page }) => {
    backend = new MockBackend()
    backend.currentUser = adminUser
    backend.install(page)
  })

  test('加载、切换 Tab、查询参数和 data_until 展示', async ({ page }) => {
    backend.intercept = (req) => {
      if (req.method !== 'GET') return undefined
      if (req.path === '/reports/calls') return { status: 200, body: callsReport() }
      if (req.path === '/reports/queues') return { status: 200, body: queuesReport() }
      if (req.path === '/reports/agents') return { status: 200, body: agentsReport() }
      return undefined
    }
    await page.goto('/console/report/operation')
    await expect(page.getByRole('heading', { name: '运营报表' })).toBeVisible()
    await expect(page.getByText('话务趋势')).toBeVisible()
    await expect(page.getByText('通话总量')).toBeVisible()
    await expect(page.getByText(/数据截至 2026-12-21 19:00:00/)).toBeVisible()
    await expect
      .poll(
        () =>
          backend.requests
            .filter((item) => item.method === 'GET' && item.path === '/reports/calls')
            .at(-1)?.query.get('from') ?? '',
      )
      .not.toBe('')
    const firstCalls = backend.requests
      .filter((item) => item.method === 'GET' && item.path === '/reports/calls')
      .at(-1)
    expect(firstCalls?.query.get('to')).not.toBe('')

    await page.getByRole('tab', { name: '队列报表' }).click()
    await expect(page.getByText('队列汇总')).toBeVisible()
    await expect(page.locator('.el-table__body').getByText('sales', { exact: true })).toBeVisible()
    await expect(page.getByText(/数据截至 2026-12-21 18:00:00/)).toBeVisible()
    expect(backend.hasRequest('GET', '/reports/queues')).toBe(true)

    await page.getByRole('tab', { name: '坐席报表' }).click()
    await expect(page.getByText('坐席明细')).toBeVisible()
    await expect(page.locator('.el-table__body').getByText('客服小王', { exact: true })).toBeVisible()
    await expect(page.getByText(/数据截至 2026-12-21 17:00:00/)).toBeVisible()
    expect(backend.hasRequest('GET', '/reports/agents')).toBe(true)
  })

  test('409 REPORT_RECOMPUTING 显示提示，刷新后恢复数据', async ({ page }) => {
    let failing = true
    backend.intercept = (req) => {
      if (req.method === 'GET' && req.path === '/reports/calls') {
        if (failing) {
          return {
            status: 409,
            body: {
              code: 'REPORT_RECOMPUTING',
              message: 'report data is being recomputed; retry shortly',
            },
          }
        }
        return { status: 200, body: callsReport() }
      }
      return undefined
    }
    await page.goto('/console/report/operation')
    await expect(page.getByText('报表历史数据正在重算，请稍后刷新')).toBeVisible()
    await expect(page.getByText('通话总量')).toHaveCount(0)

    failing = false
    await page.getByRole('button', { name: '刷新' }).first().click()
    await expect(page.getByText('通话总量')).toBeVisible()
    await expect(page.getByText('报表历史数据正在重算，请稍后刷新')).toHaveCount(0)
    await expect(page.getByText(/数据截至 2026-12-21 19:00:00/)).toBeVisible()
  })

  test('导出 CSV 使用接口返回的文件名与内容', async ({ page }) => {
    backend.intercept = (req) => {
      if (req.method === 'GET' && req.path === '/reports/calls' && req.query.get('format') === 'csv') {
        return {
          status: 200,
          contentType: 'text/csv; charset=utf-8',
          headers: {
            'Content-Disposition': 'attachment; filename="calls-report-20261221.csv"',
            'X-Report-Data-Until': '2026-12-21T11:00:00Z',
          },
          rawBody: '\uFEFFbucket,total\r\n2026-12-21T10:00:00Z,10\r\nTOTAL,10\r\n',
        }
      }
      if (req.method === 'GET' && req.path === '/reports/calls') {
        return { status: 200, body: callsReport() }
      }
      return undefined
    }
    await page.goto('/console/report/operation')
    await expect(page.getByText('通话总量')).toBeVisible()
    const downloadPromise = page.waitForEvent('download')
    await page.getByRole('button', { name: '导出 CSV' }).click()
    const download = await downloadPromise
    expect(download.suggestedFilename()).toBe('calls-report-20261221.csv')
    const path = await download.path()
    expect(path).toBeTruthy()
    const content = readFileSync(path!, 'utf8')
    expect(content.startsWith('\uFEFFbucket,total')).toBe(true)
    expect(content).toContain('TOTAL,10')
    expect(
      backend.requests.some(
        (item) =>
          item.method === 'GET' &&
          item.path === '/reports/calls' &&
          item.query.get('format') === 'csv',
      ),
    ).toBe(true)
  })
})
