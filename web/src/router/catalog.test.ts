import { describe, expect, it } from 'vitest'

import { AUTHZ_PAGES, resolveAuthzPage } from '@/generated/authzCatalog'
import { CONSOLE_GROUPS } from './modules'

describe('console route catalog', () => {
  it('covers every catalog page exactly with route definitions', () => {
    const catalogPages = new Set(AUTHZ_PAGES.map((page) => page.path))
    const routePages = new Set(CONSOLE_GROUPS.flatMap((group) => group.items.map((item) => item.page)))
    expect([...routePages].sort()).toEqual([...catalogPages].sort())
  })

  it('maps each route path to its declared catalog page', () => {
    for (const group of CONSOLE_GROUPS) {
      for (const item of group.items) {
        expect(resolveAuthzPage(item.path)?.path, `${group.key}/${item.name}`).toBe(item.page)
        expect((item.path === item.page || item.path.startsWith(`${item.page}/`)), `${item.path} vs ${item.page}`).toBe(true)
      }
    }
  })
})
