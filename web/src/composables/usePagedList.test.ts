import { describe, expect, it, vi } from 'vitest'

import type { PageQuery, PageResult } from '@/apis/types'
import { usePagedList } from './usePagedList'

interface Filters {
  q?: string
}

function pagedOf<T>(items: T[], query: Filters & PageQuery): PageResult<T> {
  const offset = query.offset ?? 0
  const limit = query.limit ?? 20
  const filtered = query.q ? items.filter((item) => String(item).includes(query.q ?? '')) : items
  return {
    items: filtered.slice(offset, offset + limit),
    total: filtered.length,
    limit,
    offset,
  }
}

describe('usePagedList', () => {
  it('loads pages, resets to page 1 on search and clamps empty pages after delete', async () => {
    const source = ['a', 'b', 'c']
    const fetcher = vi.fn(async (query: Filters & PageQuery) => pagedOf(source, query))
    const list = usePagedList<string, Filters>(fetcher, {
      initialFilters: () => ({}),
      errorMessage: 'load failed',
      pageSize: 2,
    })

    await list.load()
    expect(list.items.value).toEqual(['a', 'b'])
    expect(list.total.value).toBe(3)

    await list.setPage(2)
    expect(list.items.value).toEqual(['c'])
    expect(fetcher).toHaveBeenLastCalledWith({ limit: 2, offset: 2 })

    await list.search({ q: 'b' })
    expect(list.page.value).toBe(1)
    expect(list.items.value).toEqual(['b'])

    await list.reset()
    await list.setPage(2)
    source.splice(2, 1)
    await list.afterDelete()
    expect(list.page.value).toBe(1)
    expect(list.items.value).toEqual(['a', 'b'])
  })
})
