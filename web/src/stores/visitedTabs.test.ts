import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it } from 'vitest'

import { nextPathAfterClose, useVisitedTabsStore, type VisitedTab } from './visitedTabs'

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
