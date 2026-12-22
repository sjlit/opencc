import { describe, expect, it } from 'vitest'

import { MENU_GROUPS, activeMenuGroupKey, menuEntries, visibleMenuGroups } from './menu'

describe('sidebar menu', () => {
  it('groups the admin menu into five categories', () => {
    expect(MENU_GROUPS.map((group) => group.title)).toEqual([
      '运营监控',
      '记录与报表',
      '资源配置',
      '路由与流程',
      '系统管理',
    ])

    const groups = visibleMenuGroups('admin')
    expect(groups).toHaveLength(5)
    expect(groups.flatMap((group) => group.items)).toHaveLength(19)
    expect(menuEntries(groups).every((entry) => entry.kind === 'group')).toBe(true)
  })

  it('hides configuration and audit entries for supervisors', () => {
    const groups = visibleMenuGroups('supervisor')
    const paths = groups.flatMap((group) => group.items.map((item) => item.path))

    expect(groups.map((group) => group.title)).toEqual(['运营监控', '记录与报表', '系统管理'])
    expect(paths).toContain('/reports')
    expect(paths).toContain('/flow-runs')
    expect(paths).not.toContain('/config/users')
    expect(paths).not.toContain('/config/flows')
    expect(paths).not.toContain('/audit-logs')
  })

  it('flattens a single-item group for agents', () => {
    const groups = visibleMenuGroups('agent')
    expect(groups).toHaveLength(1)
    expect(groups[0].title).toBe('系统管理')
    expect(groups[0].items.map((item) => item.path)).toEqual(['/dashboard'])

    expect(menuEntries(groups)).toEqual([
      {
        kind: 'item',
        item: expect.objectContaining({ path: '/dashboard', title: '系统状态' }),
      },
    ])
  })

  it('resolves the active group from the active menu path', () => {
    const groups = visibleMenuGroups('admin')
    expect(activeMenuGroupKey(groups, '/calls')).toBe('operations')
    expect(activeMenuGroupKey(groups, '/cdr')).toBe('records')
    expect(activeMenuGroupKey(groups, '/config/flows')).toBe('routing')
    expect(activeMenuGroupKey(groups, '/dashboard')).toBe('system')
    expect(activeMenuGroupKey(visibleMenuGroups('agent'), '/dashboard')).toBeUndefined()
  })
})
