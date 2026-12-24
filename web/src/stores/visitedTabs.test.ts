import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it } from 'vitest'

import {
  cachedNamesForTabs,
  nextPathAfterClose,
  useVisitedTabsStore,
  type VisitedTab,
} from './visitedTabs'

const tabs: VisitedTab[] = [
  { fullPath: '/monitor/realtime', title: '实时总览', affix: true },
  { fullPath: '/organize/user', title: '用户管理' },
  { fullPath: '/record/cdr', title: '通话记录' },
]

describe('visitedTabs helpers', () => {
  it('prefers the right neighbour, then the left', () => {
    expect(nextPathAfterClose(tabs, '/organize/user')).toBe('/record/cdr')
    expect(nextPathAfterClose(tabs, '/record/cdr')).toBe('/organize/user')
    expect(nextPathAfterClose(tabs, '/monitor/realtime')).toBe('/organize/user')
  })
})

describe('cachedNamesForTabs', () => {
  it('keeps only opened keep-alive route names, deduplicated', () => {
    const named: VisitedTab[] = [
      { fullPath: '/monitor/realtime', title: '实时总览', name: 'monitor-realtime', affix: true },
      { fullPath: '/record/cdr', title: '通话记录', name: 'record-cdr' },
      { fullPath: '/cdr?type=a', title: '通话记录', name: 'record-cdr' },
      { fullPath: '/route/flow/1', title: '流程编辑', name: 'route-flow-edit' },
      { fullPath: '/no-name', title: '无名页' },
    ]
    expect(
      cachedNamesForTabs(
        named,
        new Set(['monitor-realtime', 'record-cdr', 'route-flow-edit']),
      ),
    ).toEqual(['monitor-realtime', 'record-cdr', 'route-flow-edit'])
    // route-flow-edit 声明不保活时不进入名单；页签关闭后名单随之收窄。
    expect(cachedNamesForTabs(named, new Set(['monitor-realtime', 'record-cdr']))).toEqual([
      'monitor-realtime',
      'record-cdr',
    ])
    expect(
      cachedNamesForTabs(named.slice(0, 1), new Set(['monitor-realtime', 'record-cdr'])),
    ).toEqual(['monitor-realtime'])
  })
})

describe('visitedTabs store', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  it('deduplicates by fullPath and keeps titles fresh', () => {
    const store = useVisitedTabsStore()
    store.addTab({ fullPath: '/record/cdr', title: '通话记录' })
    store.addTab({ fullPath: '/record/cdr', title: '通话记录详情' })
    expect(store.tabs).toHaveLength(1)
    expect(store.tabs[0].title).toBe('通话记录详情')
  })

  it('ensureAffix moves the home tab to the front', () => {
    const store = useVisitedTabsStore()
    store.restore([...tabs])
    store.ensureAffix({ fullPath: '/record/cdr', title: '通话记录' })
    expect(store.tabs[0]).toMatchObject({ fullPath: '/record/cdr', affix: true })
  })

  it('closeOthers and closeAll keep affixed tabs', () => {
    const store = useVisitedTabsStore()
    store.restore([...tabs])
    store.closeOthers('/organize/user')
    expect(store.tabs.map((tab) => tab.fullPath)).toEqual(['/monitor/realtime', '/organize/user'])
    expect(store.closeAll()).toBe('/monitor/realtime')
    expect(store.tabs.map((tab) => tab.fullPath)).toEqual(['/monitor/realtime'])
  })
})
