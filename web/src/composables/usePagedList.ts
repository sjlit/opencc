import { ref, type Ref } from 'vue'

import type { PageQuery, PageResult } from '@/apis/types'
import { describeError } from '@/utils/errors'

export interface UsePagedListOptions<F> {
  initialFilters: () => F
  errorMessage: string
  pageSize?: number
}

export function usePagedList<T, F extends object>(
  fetcher: (query: F & PageQuery) => Promise<PageResult<T>>,
  options: UsePagedListOptions<F>,
) {
  const items = ref([]) as Ref<T[]>
  const total = ref(0)
  const page = ref(1)
  const pageSize = ref(options.pageSize ?? 20)
  const loading = ref(false)
  const errorMessage = ref('')
  const applied = ref(options.initialFilters()) as Ref<F>
  let requestSeq = 0

  async function load(): Promise<void> {
    const seq = ++requestSeq
    loading.value = true
    try {
      const response = await fetcher({
        ...applied.value,
        limit: pageSize.value,
        offset: (page.value - 1) * pageSize.value,
      })
      if (seq !== requestSeq) return
      const lastPage = Math.max(1, Math.ceil(response.total / pageSize.value))
      if (page.value > lastPage) {
        page.value = lastPage
        await load()
        return
      }
      items.value = response.items
      total.value = response.total
      errorMessage.value = ''
    } catch (error) {
      if (seq !== requestSeq) return
      errorMessage.value = describeError(error, options.errorMessage)
    } finally {
      if (seq === requestSeq) loading.value = false
    }
  }

  async function search(filters: F): Promise<void> {
    applied.value = filters
    page.value = 1
    await load()
  }

  async function reset(): Promise<void> {
    applied.value = options.initialFilters()
    page.value = 1
    await load()
  }

  async function reload(): Promise<void> {
    await load()
  }

  async function setPage(next: number): Promise<void> {
    page.value = next
    await load()
  }

  async function setPageSize(size: number): Promise<void> {
    pageSize.value = size
    page.value = 1
    await load()
  }

  async function afterDelete(): Promise<void> {
    if (items.value.length <= 1 && page.value > 1) {
      page.value -= 1
    }
    await load()
  }

  function resetToFirstPage(): void {
    page.value = 1
  }

  return {
    items,
    total,
    page,
    pageSize,
    loading,
    errorMessage,
    applied,
    load,
    search,
    reset,
    reload,
    setPage,
    setPageSize,
    afterDelete,
    resetToFirstPage,
  }
}
