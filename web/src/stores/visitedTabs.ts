import { defineStore } from 'pinia'

export interface VisitedTab {
  fullPath: string
  title: string
  name?: string
  affix?: boolean
}

/** 关闭某个页签后应跳转到哪个页签：优先右侧，其次左侧，都没有则返回 null。 */
export function nextPathAfterClose(tabs: VisitedTab[], closingPath: string): string | null {
  const index = tabs.findIndex((tab) => tab.fullPath === closingPath)
  if (index < 0) return tabs[0]?.fullPath ?? null
  const next = tabs[index + 1] ?? tabs[index - 1]
  return next?.fullPath ?? null
}

export function tabsAfterCloseOthers(tabs: VisitedTab[], keepPath: string): VisitedTab[] {
  return tabs.filter((tab) => tab.affix || tab.fullPath === keepPath)
}

export function tabsAfterCloseAll(tabs: VisitedTab[]): VisitedTab[] {
  return tabs.filter((tab) => tab.affix)
}

/**
 * 当前应纳入 KeepAlive include 的路由名：页签打开且路由声明了 keepAlive。
 * 页签关闭后名字随之移出 include，Vue 会修剪对应缓存并卸载实例。
 */
export function cachedNamesForTabs(
  tabs: VisitedTab[],
  keepAliveNames: ReadonlySet<string>,
): string[] {
  const names: string[] = []
  for (const tab of tabs) {
    if (tab.name && keepAliveNames.has(tab.name) && !names.includes(tab.name)) {
      names.push(tab.name)
    }
  }
  return names
}

export const useVisitedTabsStore = defineStore('visitedTabs', {
  state: () => ({
    tabs: [] as VisitedTab[],
  }),
  actions: {
    /** 恢复会话后补齐固定页签；已存在则标记 affix 并移到最前。 */
    ensureAffix(tab: VisitedTab): void {
      const existing = this.tabs.find((item) => item.fullPath === tab.fullPath)
      if (existing) {
        existing.title = tab.title
        existing.name = tab.name
        existing.affix = true
        this.tabs = [existing, ...this.tabs.filter((item) => item.fullPath !== tab.fullPath)]
        return
      }
      this.tabs = [{ ...tab, affix: true }, ...this.tabs]
    },
    addTab(tab: VisitedTab): void {
      const existing = this.tabs.find((item) => item.fullPath === tab.fullPath)
      if (existing) {
        existing.title = tab.title
        existing.name = tab.name
        return
      }
      this.tabs = [...this.tabs, { ...tab, affix: tab.affix ?? false }]
    },
    /** 返回关闭后建议跳转的路径（被关闭页签的邻位）。 */
    closeTab(fullPath: string): string | null {
      const next = nextPathAfterClose(this.tabs, fullPath)
      this.tabs = this.tabs.filter((tab) => tab.fullPath !== fullPath)
      return next
    },
    closeOthers(fullPath: string): void {
      this.tabs = tabsAfterCloseOthers(this.tabs, fullPath)
    },
    /** 返回固定页签路径；没有固定页签时由调用方落到默认页。 */
    closeAll(): string | null {
      const affix = this.tabs.find((tab) => tab.affix)
      this.tabs = tabsAfterCloseAll(this.tabs)
      return affix?.fullPath ?? null
    },
    restore(tabs: VisitedTab[]): void {
      this.tabs = tabs.map((tab) => ({ ...tab }))
    },
    reset(): void {
      this.tabs = []
    },
  },
})
