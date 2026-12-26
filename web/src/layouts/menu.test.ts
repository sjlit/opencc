import { describe, expect, it } from 'vitest'

import { AUTHZ_ACTIONS, AUTHZ_PAGES } from '@/generated/authzCatalog'
import { MENU_GROUPS, activeMenuGroupKey, menuEntries, visibleMenuGroups } from './menu'

const allPermissions = new Set([
  ...AUTHZ_PAGES.map((page) => page.view),
  ...AUTHZ_ACTIONS.map((action) => action.code),
])
const all = (code: string) => allPermissions.has(code)

const supervisorPermissions = new Set([
  'monitor.realtime.view',
  'monitor.agent.view',
  'monitor.queue.view',
  'monitor.call.view',
  'monitor.wallboard.view',
  'record.cdr.view',
  'record.queue-attempt.view',
  'record.flow-run.view',
  'report.operation.view',
  'system.status.view',
])
const supervisor = (code: string) => supervisorPermissions.has(code)

// An agent only gets the workspace; it needs no monitoring permission.
const agent = (code: string) => code === 'workspace.view'

describe('sidebar menu', () => {
  it('groups the menu into the eight configured categories', () => {
    expect(MENU_GROUPS.map((group) => group.title)).toEqual([
      '坐席工作台',
      '运营监控',
      '历史记录',
      '报表管理',
      '组织机构',
      '资源配置',
      '路由与流程',
      '系统管理',
    ])

    const groups = visibleMenuGroups(all)
    expect(groups).toHaveLength(8)
    const paths = groups.flatMap((group) => group.items.map((item) => item.path))
    expect(paths).toHaveLength(24)
    expect(paths).toContain('/workspace')
    expect(paths).toContain('/monitor/realtime')
    expect(paths).toContain('/record/cdr')
    expect(paths).toContain('/organize/role')
    expect(paths).toContain('/setting/device')
    expect(paths).toContain('/setting/disposition')
    expect(paths).toContain('/route/calendar')
    expect(paths).toContain('/route/caller-list')
    expect(paths).toContain('/system/audit-log')
    expect(paths).not.toContain('/monitor/call/:node/:callId')
  })

  it('filters menu entries by permission codes', () => {
    const groups = visibleMenuGroups(supervisor)
    const paths = groups.flatMap((group) => group.items.map((item) => item.path))
    expect(groups.map((group) => group.title)).toEqual([
      '运营监控',
      '历史记录',
      '报表管理',
      '系统管理',
    ])
    expect(paths).toContain('/record/cdr')
    expect(paths).not.toContain('/organize/user')
    expect(paths).not.toContain('/route/flow')
    expect(paths).not.toContain('/system/audit-log')
  })

  it('shows only permitted items for an agent', () => {
    const groups = visibleMenuGroups(agent)
    expect(groups).toHaveLength(1)
    expect(groups[0].title).toBe('坐席工作台')
    expect(groups[0].items.map((item) => item.path)).toEqual(['/workspace'])
    expect(menuEntries(groups)).toEqual([
      {
        kind: 'item',
        item: expect.objectContaining({ path: '/workspace', title: '工作台' }),
      },
    ])
  })

  it('resolves the active group from the active menu path', () => {
    const groups = visibleMenuGroups(all)
    // A group with a single entry renders as a flat item, not as a group.
    expect(activeMenuGroupKey(groups, '/workspace')).toBeUndefined()
    expect(activeMenuGroupKey(groups, '/monitor/call')).toBe('monitor')
    expect(activeMenuGroupKey(groups, '/record/cdr')).toBe('record')
    expect(activeMenuGroupKey(groups, '/route/flow')).toBe('route')
    expect(activeMenuGroupKey(groups, '/system/status')).toBe('system')
    expect(activeMenuGroupKey(visibleMenuGroups(agent), '/system/status')).toBeUndefined()
  })
})
