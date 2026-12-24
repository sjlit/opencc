import { expect, test } from '@playwright/test'

import { MockBackend, adminUser } from './support/mockBackend'

test.describe('运营查询与坐席操作', () => {
  let backend: MockBackend

  test.beforeEach(async ({ page }) => {
    backend = new MockBackend()
    backend.currentUser = adminUser
    backend.install(page)
  })

  test('CDR 列表筛选、进入详情并展示 leg/flow 信息', async ({ page }) => {
    backend.cdrCalls = [
      {
        node: 'fs1',
        call_id: 'cdr-call-1',
        domain: 'test.local',
        direction: 'inbound',
        caller: '13800000001',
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
      },
    ]
    backend.intercept = (req) => {
      if (req.method === 'GET' && req.path === '/cdr/calls/cdr-call-1') {
        return {
          status: 200,
          body: {
            call: backend.cdrCalls[0],
            legs: [
              {
                node: 'fs1',
                call_id: 'cdr-call-1',
                leg_id: 'leg-caller',
                leg_role: 'caller',
                state: 'ended',
                device_number: '',
                bill_seconds: 58,
              },
              {
                node: 'fs1',
                call_id: 'cdr-call-1',
                leg_id: 'leg-agent',
                leg_role: 'agent',
                state: 'ended',
                device_number: '1002',
                user_id: 3,
                queue_name: 'sales',
                bill_seconds: 40,
              },
            ],
            queue_attempts: [
              {
                id: 'attempt-1',
                domain: 'test.local',
                node: 'fs1',
                call_id: 'cdr-call-1',
                queue_name: 'sales',
                wait_seconds: 10,
                max_wait_seconds: 300,
                service_level_target_seconds: 20,
                result: 'answered',
                answered_leg_id: 'leg-agent',
                answered_device_number: '1002',
                finished: true,
              },
            ],
            flows: [
              {
                node: 'fs1',
                run_id: 'run-1',
                flow_id: 'support',
                flow_version: 1,
                flow_node_id: 'welcome',
                runnable: 'playback',
                result: '@success',
                started_at: '2026-12-21T09:00:00Z',
                ended_at: '2026-12-21T09:00:02Z',
              },
            ],
          },
        }
      }
      return undefined
    }
    await page.goto('/console/record/cdr')
    await expect(page.getByRole('heading', { name: '通话记录' })).toBeVisible()
    await expect
      .poll(
        () =>
          backend.requests
            .filter((item) => item.method === 'GET' && item.path === '/cdr/calls')
            .at(-1)
            ?.query.get('from') ?? '',
      )
      .not.toBe('')
    await expect(
      backend.requests
        .filter((item) => item.method === 'GET' && item.path === '/cdr/calls')
        .at(-1)
        ?.query.get('to') ?? '',
    ).not.toBe('')
    await expect(page.getByText('全部时间')).toHaveCount(0)
    await expect(page.getByText('13800000001')).toBeVisible()
    await expect(page.getByText('1002')).toBeVisible()

    await page.getByRole('button', { name: '详情' }).click()
    await expect(page).toHaveURL(/\/console\/record\/cdr\/fs1\/cdr-call-1$/)
    await expect(page.getByRole('heading', { name: '通话记录详情' })).toBeVisible()
    await expect(page.getByText('Leg 明细（2）')).toBeVisible()
    await expect(page.getByText('排队尝试（1）')).toBeVisible()
    await expect(page.getByText('support').first()).toBeVisible()
    await expect(page.getByText('@success')).toBeVisible()

    // 筛选条件组装：号码 + 节点 + 方向会进入下一次查询参数。
    await page.getByRole('button', { name: '返回列表' }).click()
    await expect(page.getByRole('heading', { name: '通话记录' })).toBeVisible()
    await page.getByPlaceholder('主叫号码').fill('13800000001')
    await page.getByRole('button', { name: '查询' }).click()
    await expect
      .poll(
        () =>
          backend.requests
            .filter((item) => item.method === 'GET' && item.path === '/cdr/calls')
            .at(-1)?.query.get('caller') ?? '',
      )
      .toBe('13800000001')
  })

  test('坐席状态展示实时状态并可执行暂停/恢复操作', async ({ page }) => {
    backend.intercept = (req) => {
      if (req.method === 'POST' && req.path === '/users/3/agent/pause') {
        return {
          status: 200,
          body: { result: 'agent_paused', agent: { ...backend.agents[0], acd_state: 'paused' } },
        }
      }
      if (req.method === 'POST' && req.path === '/users/3/agent/resume') {
        return {
          status: 200,
          body: { result: 'agent_resumed', agent: { ...backend.agents[0], acd_state: 'available' } },
        }
      }
      return undefined
    }
    await page.goto('/console/monitor/agent')
    await expect(page.getByRole('heading', { name: '坐席状态' })).toBeVisible()
    await expect(page.getByText('客服小王')).toBeVisible()
    const row = page.locator('.el-table__row', { hasText: '客服小王' })
    await expect(row.getByText('可用')).toBeVisible()

    await row.getByRole('button', { name: '暂停' }).click()
    const dialog = page.locator('.el-dialog', { hasText: '暂停坐席' })
    await expect(dialog).toBeVisible()
    await dialog.getByRole('button', { name: '确认暂停' }).click()
    await expect(page.getByText('坐席 客服小王 已暂停')).toBeVisible()
    const pause = backend.lastRequest('POST', '/users/3/agent/pause')
    expect(pause?.query.get('reason')).toBe('break')

    // 状态由 WS 增量推送更新为暂停，并出现恢复按钮。
    backend.pushDelta('agent', [
      { ...backend.agents[0], acd_state: 'paused', pause_reason: 'break', revision: 2 },
    ])
    await expect(row.getByText('暂停')).toBeVisible()
    await expect(row.getByRole('button', { name: '恢复' })).toBeVisible()
  })

  test('系统状态页展示版本/节点/数据保留，并触发配置重载', async ({ page }) => {
    await page.goto('/console/system/status')
    await expect(page.getByRole('heading', { name: '系统状态' })).toBeVisible()
    await expect(page.getByText('test-version')).toBeVisible()
    await expect(page.getByText('fs1')).toBeVisible()
    await expect(page.getByText('CDR 通话数据')).toBeVisible()

    await page.getByRole('button', { name: '重载配置' }).click()
    const confirm = page.locator('.el-message-box', { hasText: '重载配置' })
    await expect(confirm).toBeVisible()
    await confirm.getByRole('button', { name: '确认重载' }).click()
    await expect(page.getByText('已请求配置协调（reconcile_requested）')).toBeVisible()
    expect(backend.hasRequest('POST', '/system/config/reload')).toBe(true)
  })

  test('审计日志与报表页面可正常加载', async ({ page }) => {
    backend.auditLogs = [
      {
        id: 1,
        request_id: 'req-1',
        user_id: 1,
        username: 'admin',
        domain: 'test.local',
        method: 'POST',
        path: '/api/v1/users',
        status: 200,
        remote_addr: '127.0.0.1',
        created_at: '2026-12-21T09:00:00Z',
      },
    ]
    backend.intercept = (req) => {
      if (req.method === 'GET' && req.path.startsWith('/reports/')) {
        return { status: 200, body: reportFixture(req.path) }
      }
      return undefined
    }
    await page.goto('/console/system/audit-log')
    await expect(page.getByRole('heading', { name: '审计日志' })).toBeVisible()
    await expect(page.getByText('/api/v1/users')).toBeVisible()

    await page.goto('/console/report/operation')
    await expect(page.getByRole('heading', { name: '运营报表' })).toBeVisible()
    await expect(page.getByText('话务报表').first()).toBeVisible()
    await expect(page.getByText('通话总量')).toBeVisible()
    await expect(page.getByText('话务趋势')).toBeVisible()
  })
})

function reportFixture(path: string): unknown {
  const from = '2026-12-21T00:00:00Z'
  const to = '2026-12-21T23:59:59Z'
  const bucket = {
    bucket: '2026-12-21',
    total: 10,
    answered: 8,
    unanswered: 2,
    system_answered: 9,
    total_bill_seconds: 1000,
    total_agent_talk_seconds: 800,
    answered_bill_seconds: 900,
    answered_agent_talk_seconds: 700,
    avg_bill_seconds: 100,
    avg_agent_talk_seconds: 80,
  }
  if (path === '/reports/calls') {
    return {
      from,
      to,
      interval: 'day',
      timezone: 'Asia/Shanghai',
      summary: {
        total: 10,
        answered: 8,
        unanswered: 2,
        system_answered: 9,
        total_bill_seconds: 1000,
        total_agent_talk_seconds: 800,
        answered_bill_seconds: 900,
        answered_agent_talk_seconds: 700,
        avg_bill_seconds: 100,
        avg_agent_talk_seconds: 80,
      },
      series: [bucket],
    }
  }
  if (path === '/reports/queues') {
    const queueStats = {
      offered: 10,
      finished: 10,
      unfinished: 0,
      answered: 8,
      abandoned: 1,
      timeout: 0,
      overflow: 0,
      unavailable: 0,
      canceled: 0,
      node_restart: 0,
      interrupted: 0,
      other: 1,
      answered_within_target: 7,
      service_level_pct: 70,
      answer_rate_pct: 80,
      abandonment_rate_pct: 10,
      avg_wait_seconds: 12,
      avg_answered_wait_seconds: 8,
      max_wait_seconds: 60,
    }
    return {
      from,
      to,
      interval: 'day',
      timezone: 'Asia/Shanghai',
      summary: queueStats,
      queues: [{ queue_name: 'sales', ...queueStats }],
      series: [{ ...bucket, ...queueStats, bucket: '2026-12-21' }],
    }
  }
  if (path === '/reports/agents') {
    const agentRow = {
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
      occupancy_pct: 50,
      offered: 5,
      answered: 4,
      missed: 1,
      answered_calls: 4,
      talk_seconds: 800,
    }
    return {
      from,
      to,
      timezone: 'Asia/Shanghai',
      agents: [agentRow],
      summary: agentRow,
    }
  }
  return {}
}
