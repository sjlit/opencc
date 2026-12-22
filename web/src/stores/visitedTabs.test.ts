import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it } from 'vitest'

import {
  cachedNamesForTabs,
  nextPathAfterClose,
  useVisitedTabsStore,
  type VisitedTab,
} from './visitedTabs'

const tabs: VisitedTab[] = [
  { fullPath: '/realtime', title: '实时总览', affix: true },
  { fullPath: '/config/users', title: '用户管理' },
  { fullPath: '/cdr', title: '通话记录' },
]

describe('visitedTabs helpers', () => {
  it('prefers the right neighbour, then the left', () => {
    expect(nextPathAfterClose(tabs, '/config/users')).toBe('/cdr')
    expect(nextPathAfterClose(tabs, '/cdr')).toBe('/config/users')
    expect(nextPathAfterClose(tabs, '/realtime')).toBe('/config/users')
  })
})

describe('cachedNamesForTabs', () => {
  it('keeps only opened keep-alive route names, deduplicated', () => {
    const named: VisitedTab[] = [
      { fullPath: '/realtime', title: '实时总览', name: 'realtime', affix: true },
      { fullPath: '/cdr', title: '通话记录', name: 'cdr-list' },
      { fullPath: '/cdr?type=a', title: '通话记录', name: 'cdr-list' },
      { fullPath: '/config/flows/1', title: '流程编辑', name: 'flow-edit' },
      { fullPath: '/no-name', title: '无名页' },
    ]
    expect(cachedNamesForTabs(named, new Set(['realtime', 'cdr-list', 'flow-edit']))).toEqual([
      'realtime',
      'cdr-list',
      'flow-edit',
    ])
    // flow-edit 声明不保活时不进入名单；页签关闭后名单随之收窄。
    expect(cachedNamesForTabs(named, new Set(['realtime', 'cdr-list']))).toEqual([
      'realtime',
      'cdr-list',
    ])
    expect(cachedNamesForTabs(named.slice(0, 1), new Set(['realtime', 'cdr-list']))).toEqual([
      'realtime',
    ])
  })
})

describe('visitedTabs store', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  it('deduplicates by fullPath and keeps titles fresh', () => {
    const store = useVisitedTabsStore()
    store.addTab({ fullPath: '/cdr', title: '通话记录' })
    store.addTab({ fullPath: '/cdr', title: '通话记录详情' })
    expect(store.tabs).toHaveLength(1)
    expect(store.tabs[0].title).toBe('通话记录详情')
  })

  it('ensureAffix moves the home tab to the front', () => {
    const store = useVisitedTabsStore()
    store.restore([...tabs])
    store.ensureAffix({ fullPath: '/cdr', title: '通话记录' })
    expect(store.tabs[0]).toMatchObject({ fullPath: '/cdr', affix: true })
  })

  it('closeOthers and closeAll keep affixed tabs', () => {
    const store = useVisitedTabsStore()
    store.restore([...tabs])
    store.closeOthers('/config/users')
    expect(store.tabs.map((tab) => tab.fullPath)).toEqual(['/realtime', '/config/users'])
    expect(store.closeAll()).toBe('/realtime')
    expect(store.tabs.map((tab) => tab.fullPath)).toEqual(['/realtime'])
  })
})
